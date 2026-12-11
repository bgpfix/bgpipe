package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bgpfix/bgpfix/meta"
	"github.com/bgpfix/bgpfix/msg"
	"github.com/bgpfix/bgpfix/pipe"
	"github.com/go-chi/chi/v5"
	"github.com/knadh/koanf/v2"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/spf13/pflag"
)

// Bgpipe represents a BGP pipeline consisting of several stages, built on top of bgpfix.Pipe
type Bgpipe struct {
	zerolog.Logger
	Version string

	Ctx    context.Context
	Cancel context.CancelCauseFunc

	F         *pflag.FlagSet // global flags
	K         *koanf.Koanf   // global config
	Pipe      *pipe.Pipe     // bgpfix pipe
	Stages    []*StageBase   // pipe stages
	Autos     []*StageBase   // auto-added stages (--stdin/--stdout), not in Stages
	Rpki      *Rpki          // optional shared RPKI cache (see UseRpki)
	HTTP      *http.Server   // optional shared HTTP server
	StartTime time.Time      // when the pipeline started

	repo      map[string]NewStage // maps cmd to new stage func
	httpmux   *chi.Mux            // shared HTTP routes
	httppprof bool                // true if pprof mounted on --http
	pprofsrv  *http.Server        // standalone --pprof <addr> server
	pprofln   net.Listener        // its listener

	wg_lwrite sync.WaitGroup // stages that write to pipe L
	wg_lread  sync.WaitGroup // stages that read from pipe L
	wg_rwrite sync.WaitGroup // stages that write to pipe R
	wg_rread  sync.WaitGroup // stages that read from pipe R
	has_lread bool           // any stage reads from pipe L?
	has_rread bool           // any stage reads from pipe R?
}

// NewBgpipe creates a new bgpipe instance using given
// repositories of stage commands
func NewBgpipe(version string, repo ...map[string]NewStage) *Bgpipe {
	b := &Bgpipe{Version: version}
	b.Ctx, b.Cancel = context.WithCancelCause(context.Background())

	// default logger
	b.Logger = log.Output(zerolog.ConsoleWriter{
		Out:        os.Stderr,
		NoColor:    !IsColor(os.Stderr),
		TimeFormat: time.DateTime,
	})

	// pipe
	b.Pipe = pipe.NewPipe(b.Ctx)
	po := &b.Pipe.Options
	po.Logger = &b.Logger

	// global config
	b.K = koanf.New(".")

	// global CLI flags
	b.F = pflag.NewFlagSet("bgpipe", pflag.ExitOnError)
	b.addFlags()

	// command repository
	b.repo = make(map[string]NewStage)
	for i := range repo {
		b.AddRepo(repo[i])
	}

	return b
}

// Run configures and runs the bgpipe
func (b *Bgpipe) Run() error {
	// NB: closed last, so the hard timeout after a signal covers all cleanup below
	done := make(chan struct{})
	defer close(done)

	// NB: covers the standalone --pprof server, started already in Configure
	defer b.stopHTTP()

	// configure bgpipe and its stages
	if err := b.Configure(); err != nil {
		b.Error().Err(err).Msg("configuration error")
		return errors.Join(ErrConfig, err)
	}

	// attach stages to pipe
	if err := b.AttachStages(); errors.Is(err, ErrQuit) {
		return nil
	} else if err != nil {
		b.Error().Err(err).Msg("could not attach stages to the pipe")
		return errors.Join(ErrConfig, err)
	}

	// print the pipeline and quit?
	if b.K.Bool("explain") {
		fmt.Printf("--> MESSAGES FLOWING RIGHT -->\n")
		b.StageDump(meta.DIR_R, os.Stdout)
		fmt.Printf("\n<-- MESSAGES FLOWING LEFT <--\n")
		b.StageDump(meta.DIR_L, os.Stdout)
		return nil
	}

	// start the shared RPKI cache, if in use by any stage
	if err := b.Rpki.Start(); err != nil {
		b.Error().Err(err).Msg("could not start the RPKI cache")
		return errors.Join(ErrConfig, err)
	}

	// attach our b.Start
	b.Pipe.Options.OnStart(b.onStart)

	// record start time and start optional HTTP API
	b.StartTime = time.Now()
	if err := b.startHTTP(); err != nil {
		b.Error().Err(err).Msg("could not start HTTP API")
		return errors.Join(ErrConfig, err)
	}

	// handle signals, until Run returns
	go b.handleSignals(done)

	// NB: close the outputs nobody reads now, as later it would race with the pipe
	if !b.has_lread {
		b.Pipe.L.CloseOutput()
	}
	if !b.has_rread {
		b.Pipe.R.CloseOutput()
	}

	// start the pipeline and block
	b.Pipe.Start() // will call b.Start
	b.Pipe.Wait()  // until error or all processing is done

	// wait for all stages to finish
	b.Cancel(ErrPipeFinished)
	b.stopStages()

	// any errors on the global context?
	err := context.Cause(b.Ctx)
	switch {
	case err == nil || err == ErrPipeFinished: // OK
		return nil // full success
	case errors.Is(err, ErrStageStopped):
		b.Info().Msg(err.Error())
	default:
		b.Error().Err(err).Msg("pipe error")
	}

	return err
}

// stopStages stops all stages, waiting for each to finish cleanly
// (see StageOptions.StopTimeout). Auto-added stages go last, so that
// eg. the --stdout output buffer is fully drained before process exit.
func (b *Bgpipe) stopStages() {
	for _, s := range b.Stages { // R flow: left to right
		if s != nil && s.sends()&meta.DIR_R != 0 {
			s.runStop(nil)
		}
	}
	for _, s := range slices.Backward(b.Stages) { // L flow: right to left
		s.runStop(nil)
	}
	for _, s := range b.Autos {
		s.runStop(nil)
	}
}

// StopHardTimeout is the max time to stop after a signal, before exiting anyway
var StopHardTimeout = 30 * time.Second

// handleSignals listens for OS signals, until done is closed
func (b *Bgpipe) handleSignals(done <-chan struct{}) {
	// setup signal channel
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM, syscall.SIGPIPE)
	defer signal.Stop(ch)

	// wait for signals
	for {
		select {
		case <-b.Ctx.Done():
			return
		case sig := <-ch:
			signal.Stop(ch) // NB: restore default behavior after first signal

			// NB: a stage blocked in a syscall (eg. writing to a stuck pipe) can't be stopped;
			// arm before logging, as stderr may be stuck too
			hard := time.AfterFunc(StopHardTimeout, func() {
				go b.Error().Msgf("could not stop in %s, exiting", StopHardTimeout)
				time.Sleep(100 * time.Millisecond) // NB: best effort
				os.Exit(1)
			})
			ev := b.Warn()
			if sig == syscall.SIGPIPE {
				ev = b.Debug() // NB: expected, eg. "| head"
			}
			ev.Stringer("signal", sig).Msg("signal received, stopping...")

			b.stopStages() // NB: in order, so each stage drains into the next
			<-done         // NB: until Run returns, then the hard timeout no longer applies
			hard.Stop()
			return
		}
	}
}

// onStart is called after the bgpfix pipe starts
func (b *Bgpipe) onStart(ev *pipe.Event) bool {
	// wait for writers
	go func() {
		b.wg_lwrite.Wait()
		b.Debug().Msg("closing L inputs")
		b.Pipe.L.Close()
	}()
	go func() {
		b.wg_rwrite.Wait()
		b.Debug().Msg("closing R inputs")
		b.Pipe.R.Close()
	}()

	// wait for readers
	// NB: drain the outputs instead of closing them, for the same reason
	go func() {
		b.wg_lread.Wait()
		b.Debug().Msg("draining L output")
		for m := range b.Pipe.L.Out {
			b.Pipe.PutMsg(m)
		}
	}()
	go func() {
		b.wg_rread.Wait()
		b.Debug().Msg("draining R output")
		for m := range b.Pipe.R.Out {
			b.Pipe.PutMsg(m)
		}
	}()

	return false
}

// LogEvent logs given event
func (b *Bgpipe) LogEvent(ev *pipe.Event) bool {
	// will b.Info() if ev.Error is nil
	l := b.Err(ev.Error)

	if ev.Msg != "" {
		l = l.Str("msg", ev.Msg)
	}

	if ev.Dir != 0 {
		l = l.Stringer("evdir", ev.Dir)
	}

	if ev.Seq != 0 {
		l = l.Uint64("evseq", ev.Seq)
	}

	if vals, ok := ev.Value.([]any); ok && len(vals) > 0 {
		is := len(vals) - 1
		if s, _ := vals[is].(*StageBase); s != nil {
			l = l.Stringer("stage", s)
			vals = vals[:is]
		}
		l = l.Interface("vals", vals)
	}

	l.Msgf("event %s", ev.Type)
	return true
}

// KillEvent brutally kills the session because of given event ev
func (b *Bgpipe) KillEvent(ev *pipe.Event) bool {
	b.LogEvent(ev)
	b.Warn().Stringer("ev", ev).Msg("session killed by event")
	os.Exit(3)
	return false
}

// AddRepo adds mapping between stage commands and their NewStageFunc
func (b *Bgpipe) AddRepo(cmds map[string]NewStage) {
	for cmd, newfunc := range cmds {
		b.repo[cmd] = newfunc
	}
}

// AddStage adds and returns a new stage at idx for cmd,
// or returns an existing instance if it's for the same cmd.
func (b *Bgpipe) AddStage(idx int, cmd string) (*StageBase, error) {
	// append?
	if idx <= 0 {
		idx = max(1, len(b.Stages))
	}

	// already there? check cmd
	if idx < len(b.Stages) {
		if s := b.Stages[idx]; s != nil {
			if s.Cmd == cmd {
				return s, nil
			} else {
				return nil, fmt.Errorf("[%d] %s: %w: %s", idx, cmd, ErrStageDiff, s.Cmd)
			}
		}
	}

	// create
	s := b.NewStage(cmd)
	if s == nil {
		return nil, fmt.Errorf("[%d] %s: %w", idx, cmd, ErrStageCmd)
	}

	// store
	for idx >= len(b.Stages) {
		b.Stages = append(b.Stages, nil)
	}
	b.Stages[idx] = s
	s.Index = idx

	return s, nil
}

// StageCount returns the number of stages added to the pipe
func (b *Bgpipe) StageCount() int {
	return max(0, len(b.Stages)-1)
}

// StageDump prints all stages in dir direction in textual form to w (by default stdout)
func (b *Bgpipe) StageDump(d meta.Dir, w io.Writer) (total int) {
	// use default w?
	if w == nil {
		w = os.Stdout
	}
	colors := w == os.Stdout && IsColor(os.Stdout)

	// print function shortcut
	pr := func(style string, format string, a ...any) {
		if colors && style != StyleNone {
			fmt.Fprintf(w, style+format+StyleReset, a...)
		} else {
			fmt.Fprintf(w, format, a...)
		}
	}

	// if only Go had a (simple) reverse iterator...
	indices := make([]int, 0, len(b.Stages))
	for i, s := range b.Stages {
		if s != nil {
			indices = append(indices, i)
		}
	}
	if d == meta.DIR_L {
		slices.Reverse(indices)
	}

	// iterate through stages in good direction
	for i, idx := range indices {
		s := b.Stages[idx]

		// analyze callbacks
		var cb_count, cb_parse int
		var cb_all bool
		var cb_types []msg.Type
		for _, cb := range s.callbacks {
			if cb.Dir != 0 && cb.Dir&d == 0 {
				continue
			}
			cb_count++
			if !cb.Raw || len(cb.Filter) > 0 {
				cb_parse++
			}
			if len(cb.Types) == 0 {
				cb_all = true
			} else {
				cb_types = append(cb_types, cb.Types...)
			}
		}

		// is the last stage and a consumer? treat as a callback
		if s.Options.IsConsumer && i == len(indices)-1 {
			cb_count++
			cb_all = true
		}

		// analyze inputs
		var in_count int
		for _, in := range s.inputs {
			if in.Dir&d == 0 {
				continue
			}
			in_count++
		}

		// analyze event handlers
		var eh_count int
		var eh_all bool
		var eh_types []string
		for _, eh := range s.handlers {
			if eh.Dir != 0 && eh.Dir&d == 0 {
				continue
			}
			eh_count++
			if len(eh.Types) == 0 {
				eh_all = true
			} else {
				eh_types = append(eh_types, eh.Types...)
			}
		}

		// should skip?
		switch {
		case cb_count > 0:
			total++ // has callbacks in this direction
		case in_count > 0:
			total++ // has inputs in this direction
		case len(s.callbacks)+len(s.inputs) == 0 && eh_count > 0:
			total++ // no inputs or callbacks at all, but reacts to events
		default:
			continue // skip
		}

		pr(StyleNone, "  [%d] ", s.Index)
		pr(StyleBold, "%s", s.Name)
		// pr(StyleGreen, " -%s", s.Dir)
		if len(s.Flags) > 0 {
			pr(StyleGreen, " %s", strings.Join(redactFlags(s.Flags), " "))
		}
		for _, arg := range s.Args {
			pr(StyleNone, " ")
			pr(StyleRed+StyleUnderline, "%s", redactArg(arg))
		}
		pr(StyleNone, "\n")

		if cb_count > 0 {
			pr(StyleNone, "      reads messages from pipeline")
			pr(StyleMagenta, " callbacks=%d", cb_count)
			if !cb_all {
				slices.Sort(cb_types)
				pr(StyleMagenta, " types=%v", slices.Compact(cb_types))
			} else {
				pr(StyleMagenta, " types=[ALL]")
			}
			// NB: parsing needs the session caps, negotiated only at runtime
			if cb_parse > 0 {
				pr(StyleMagenta, " parse=%d", cb_parse)
			}
			if s.K.Bool("copy") {
				pr(StyleMagenta, " copy")
			}
			pr(StyleNone, "\n")
		}

		if in_count > 0 {
			pr(StyleNone, "      writes messages to pipeline")
			pr(StyleMagenta, " inputs=%d\n", in_count)
		}

		if eh_count > 0 {
			pr(StyleNone, "      handles events")
			pr(StyleMagenta, " handlers=%d", eh_count)
			if !eh_all {
				slices.Sort(eh_types)
				pr(StyleMagenta, " types=%v", slices.Compact(eh_types))
			} else {
				pr(StyleMagenta, " types=[ALL]")
			}
			pr(StyleNone, "\n")
		}
	}

	if total == 0 {
		pr(StyleNone, "  (none)\n")
	}

	return total
}

func isSecretFlag(name string) bool {
	switch name {
	case "--md5", "--auth", "--header", "--http-auth":
		return true
	}
	return false
}

// redactFlags returns a copy of flags with values of secret-bearing flags replaced by "REDACTED".
func redactFlags(flags []string) []string {
	out := make([]string, len(flags))
	redactNext := false
	for i, f := range flags {
		k, v, eq := strings.Cut(f, "=")
		switch {
		case redactNext:
			out[i], redactNext = "REDACTED", false
		case eq && isSecretFlag(k):
			out[i] = k + "=REDACTED"
		case eq && strings.HasPrefix(k, "-"):
			out[i] = k + "=" + redactArg(v)
		default:
			out[i], redactNext = redactArg(f), isSecretFlag(f)
		}
	}
	return out
}

// redactArg masks userinfo credentials in URL arguments while leaving other arguments unchanged.
func redactArg(arg string) string {
	if strings.Contains(arg, "://") {
		if u, err := url.Parse(arg); err == nil && u.User != nil {
			return u.Redacted()
		}
	}
	return arg
}
