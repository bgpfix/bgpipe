package core

import (
	"errors"
	"fmt"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/bgpfix/bgpfix/filter"
	"github.com/knadh/koanf/providers/posflag"
	"github.com/rs/zerolog"
)

// Configure configures bgpipe
func (b *Bgpipe) Configure() error {
	// parse CLI args, possibly read from a --config file
	args, err := b.spliceConfig(os.Args[1:])
	if err == nil {
		err = b.parseArgs(args)
	}
	if err != nil {
		return fmt.Errorf("could not parse CLI flags: %w", err)
	}
	k := b.K

	// debugging level
	if ll := k.String("log"); len(ll) > 0 {
		lvl, err := zerolog.ParseLevel(ll)
		if err != nil {
			return err
		}
		zerolog.SetGlobalLevel(lvl)
	}

	if err := b.configureHTTP(); err != nil {
		return err
	}

	// capabilities?
	switch v := k.String("caps"); {
	case len(v) == 0: // none
		break
	case v[0] == '@': // read from file
		jsv, err := os.ReadFile(v[1:])
		if err != nil {
			return fmt.Errorf("could not read --caps file: %w", err)
		}
		if err := b.Pipe.Caps.FromJSON(jsv); err != nil {
			return fmt.Errorf("could not parse --caps file: %w", err)
		}
	default: // parse JSON
		if err := b.Pipe.Caps.FromJSON([]byte(v)); err != nil {
			return fmt.Errorf("could not parse --caps: %w", err)
		}
	}

	return nil
}

func (b *Bgpipe) addFlags() {
	f := b.F
	f.SortFlags = false
	f.Usage = b.printUsage
	f.SetInterspersed(false)
	f.BoolP("version", "v", false, "print detailed version info and quit")
	f.BoolP("explain", "n", false, "print the pipeline as configured and quit")
	f.StringP("config", "f", "", "read options and stages from given file (in place of -f)")
	f.StringP("log", "l", "info", "log level (debug/info/warn/error/disabled)")
	f.String("http", "", "bind HTTP API + Prometheus /metrics to given address")
	f.String("http-auth", "", "HTTP Basic Auth: user:pass, $ENV_VAR, or a file path")
	f.Bool("http-open", false, "disable HTTP authentication (dangerous)")
	f.String("pprof", "", "enable pprof: 'http' to add to --http, or addr for separate server")
	f.StringSliceP("events", "e", []string{"PARSE", "NOTIFY", "ESTABLISHED", "EOR"}, "log given events (\"all\" means all events)")
	f.StringSliceP("kill", "k", nil, "kill session on any of these events")
	f.BoolP("stdin", "i", false, "read JSON from stdin")
	f.BoolP("stdout", "o", false, "write JSON to stdout")
	f.BoolP("stdin-wait", "I", false, "like --stdin but wait for EVENT_ESTABLISHED")
	f.BoolP("stdout-wait", "O", false, "like --stdout but wait for EVENT_EOR")
	f.String("as4", "auto", "4-byte ASNs if not known from session or data: auto (4-byte, fall back to 2-byte), on, off")
	f.String("addpath", "auto", "ADD-PATH if not known from session or data: auto (detect in NLRI), off")
	f.String("caps", "", "use given BGP capabilities (JSON format)")
	f.String("rpki", "https://rpki.cloudflare.com/rpki.json", "RPKI cache source: URL, RTR host:port, tls://host:port, or a local file path (JSON, CSV, CCR, or an RPKIviews .tgz)")
	f.Duration("rpki-refresh", time.Hour, "RPKI RTR/URL refresh interval")
	f.Duration("rpki-retry", 10*time.Minute, "RPKI RTR reconnect interval")
	f.Bool("rpki-insecure", false, "do not validate the RPKI RTR server TLS certificate")
}

func (b *Bgpipe) printUsage() {
	fmt.Fprintf(os.Stderr, `Usage: bgpipe [OPTIONS] [--] STAGE1 [OPTIONS] [ARGUMENTS] [--] STAGE2...

Options:
`)
	b.F.PrintDefaults()
	fmt.Fprintf(os.Stderr, `
Supported stages (run <stage> -h to get its help)
`)

	// iterate over cmds
	var cmds []string
	for cmd := range b.repo {
		cmds = append(cmds, cmd)
	}
	slices.Sort(cmds)
	for _, cmd := range cmds {
		var descr string

		s := b.NewStage(cmd)
		if s != nil {
			descr = s.Options.Descr
		}

		fmt.Fprintf(os.Stderr, "  %-22s %s\n", cmd, descr)
	}
	fmt.Fprintf(os.Stderr, "\n")
}

func (b *Bgpipe) printVersion() {
	fmt.Fprintf(os.Stderr, "bgpipe version %s\n", b.Version)
	if bi, ok := debug.ReadBuildInfo(); ok && bi != nil {
		fmt.Fprintf(os.Stderr, "bgpipe build info:\n%s", bi)
	}
}

// Usage prints printUsage screen to stderr
func (s *StageBase) printUsage() {
	var (
		o = &s.Options
		f = o.Flags
		e = os.Stderr
	)

	if len(o.Usage) > 0 {
		fmt.Fprintf(e, "Stage usage: %s", o.Usage)
	} else {
		fmt.Fprintf(e, "Stage usage: %s [OPTIONS] %s",
			s.Cmd, strings.ToUpper(strings.Join(o.Args, " ")))
	}
	fmt.Fprintf(e, "\n\nDescription: %s\n", o.Descr)

	for i, l := range strings.Split(f.FlagUsages(), "\n") {
		if strings.HasPrefix(l, "  -L, --left") {
			fmt.Fprint(e, "\nCommon Options:\n")
		} else if i == 0 {
			fmt.Fprint(e, "\nOptions:\n")
		}
		fmt.Fprintf(e, "%s\n", l)
	}

	// iterate over events?
	if len(o.Events) > 0 {
		fmt.Fprint(e, "Events:\n")
		var events []string
		for e := range o.Events {
			events = append(events, e)
		}
		slices.Sort(events)
		for _, ev := range events {
			fmt.Fprintf(e, "  %-24s %s\n", s.Name+"/"+ev, o.Events[ev])
		}
		fmt.Fprint(e, "\n")
	}
}

// parseArgs adds and configures stages from CLI args
func (b *Bgpipe) parseArgs(args []string) error {
	// parse and export flags into koanf
	if err := b.F.Parse(args); err != nil {
		return err
	} else {
		b.K.Load(posflag.Provider(b.F, ".", b.K), nil)
	}

	// print version and quit?
	if b.K.Bool("version") {
		b.printVersion()
		os.Exit(0)
	}

	// parse stages and their args
	args = b.F.Args()
	var extra *StageBase // previous stage, iff it left unused args
	for idx := 1; len(args) > 0; idx++ {
		// skip empty stages
		if args[0] == "--" {
			args = args[1:]
			continue
		}
		if len(args[0]) == 0 {
			return fmt.Errorf("[%d] %w: empty argument", idx, ErrStageCmd)
		}

		// has a name prefix?
		name := ""
		if args[0][0] == '@' {
			name = args[0]
			args = args[1:]
		}

		// is args[0] a special value, or generic stage command name?
		cmd := args[0]
		switch {
		case cmd == "help":
			b.printUsage()
			os.Exit(0)
		case cmd == "version":
			b.printVersion()
			os.Exit(0)
		case IsAddr(cmd):
			cmd = "connect"
		case IsBind(cmd):
			cmd = "listen"
		case IsPath(cmd, b):
			cmd = "read"
		default:
			args = args[1:]
		}

		// get s for cmd
		s, err := b.AddStage(idx, cmd)
		if errors.Is(err, ErrStageCmd) && extra != nil {
			return fmt.Errorf("%w (an extra argument to %s?)", err, extra)
		} else if err != nil {
			return err
		}

		// override the stage name?
		if name != "" {
			s.Name = name
		}

		// find an explicit end of its args
		var nextargs []string
		for i, arg := range args {
			if arg == "--" {
				nextargs = args[i+1:]
				args = args[:i]
				break
			}
		}

		// parse stage args, move on
		if remargs, err := s.parseArgs(args); err != nil {
			return err
		} else {
			extra = nil
			if len(remargs) > 0 {
				extra = s
			}
			args = append(remargs, nextargs...)
		}
	}

	return nil
}

// parseArgs parses CLI flags and arguments and exports to s.K.
// May return unused args.
func (s *StageBase) parseArgs(args []string) ([]string, error) {
	o := &s.Options
	f := o.Flags

	// override f.Usage?
	if f.Usage == nil {
		f.Usage = s.printUsage
	}

	// parse stage flags
	if err := f.Parse(args); err != nil {
		return nil, s.Errorf("%w", err)
	}

	// export flags to koanf, collect remaining args
	s.K.Load(posflag.Provider(f, ".", s.K), nil)
	rem := f.Args()

	// parse the stage input filter?
	for _, v := range s.K.Strings("if") {
		if f, err := filter.NewFilter(v); err != nil {
			return nil, s.Errorf("could not parse --if: %w", err)
		} else {
			s.FilterIn = append(s.FilterIn, f)
		}
	}

	// parse the stage output filter?
	for _, v := range s.K.Strings("of") {
		if f, err := filter.NewFilter(v); err != nil {
			return nil, s.Errorf("could not parse --of: %w", err)
		} else {
			s.FilterOut = append(s.FilterOut, f)
		}
	}

	// compare original args vs remaining -> consumed flags
	consumed := max(0, len(args)-len(rem))
	s.Flags = args[:consumed]

	// rewrite required arguments?
	for _, name := range o.Args {
		if len(rem) == 0 {
			return nil, s.Errorf("needs an argument: %s", name)
		}
		s.K.Set(name, rem[0])
		s.Args = append(s.Args, rem[0])
		rem = rem[1:]
	}

	// consume the rest of arguments?
	if v, _ := f.GetBool("args"); v {
		s.K.Set("args", rem)
		s.Args = append(s.Args, rem...)
		return nil, nil
	}

	return rem, nil
}
