package stages

import (
	"context"
	"errors"
	"os"
	"path"
	"time"

	"github.com/bgpfix/bgpipe/core"
	"github.com/bgpfix/bgpipe/pkg/extio"
)

type Pipe struct {
	*core.StageBase
	eio   *extio.Extio
	fpath string
	flag  int
	fh    *os.File
}

func NewPipe(parent *core.StageBase) core.Stage {
	s := &Pipe{StageBase: parent}

	o := &s.Options
	o.IsProducer = true
	o.FilterIn = true
	o.FilterOut = true
	o.Bidir = true
	o.Descr = "process messages through a named pipe"
	o.Args = []string{"path"}

	s.eio = extio.NewExtio(parent, 0, false)

	return s
}

func (s *Pipe) Attach() error {
	k := s.K

	s.fpath = k.String("path")
	if len(s.fpath) == 0 {
		return errors.New("path must be set")
	}
	s.fpath = path.Clean(s.fpath)
	s.flag = os.O_RDWR

	return s.eio.Attach()
}

func (s *Pipe) Prepare() error {
	s.Info().Msgf("opening %s", s.fpath)
	fh, err := os.OpenFile(s.fpath, s.flag, 0666)
	if err != nil {
		return err
	}
	s.fh = fh // closed in .Stop()
	return nil
}

func (s *Pipe) Run() error {
	defer s.fh.Close()

	// start pipe reader; NB: with --write, it would eat our own output
	reader_done := make(chan error, 1)
	if !s.K.Bool("write") {
		go s.pipeReader(reader_done)
	}

	// start pipe writer
	writer_done := make(chan error, 1)
	go s.pipeWriter(writer_done)

	// wait
	for {
		select {
		case err := <-reader_done:
			s.Debug().Err(err).Msg("pipe reader done")
			return err
		case err := <-writer_done:
			s.Debug().Err(err).Msg("pipe writer done")
			return err
		case <-s.Ctx.Done():
			err := context.Cause(s.Ctx)
			s.Debug().Err(err).Msg("context cancel")

			// NB: the pipe may be done already, but we still have its output to send
			s.eio.OutputClose()
			select {
			case <-writer_done:
			case <-time.After(3 * time.Second):
			}
			return err
		}
	}
}

func (s *Pipe) Stop() error {
	s.eio.InputClose()
	s.eio.OutputClose()
	if !s.K.Bool("write") {
		s.fh.Close() // unblock the reader; with --write, Run closes after sending
	}
	return nil
}

func (s *Pipe) pipeReader(done chan error) {
	done <- s.eio.ReadStream(s.fh, nil)
	close(done)
}

func (s *Pipe) pipeWriter(done chan error) {
	done <- s.eio.WriteStream(s.fh)
	close(done)
}
