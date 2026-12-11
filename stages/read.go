package stages

import (
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/bgpfix/bgpfix/msg"
	"github.com/bgpfix/bgpipe/core"
	"github.com/bgpfix/bgpipe/pkg/extio"
	"github.com/dsnet/compress/bzip2"
	"github.com/klauspost/compress/zstd"
)

type Read struct {
	*core.StageBase
	eio *extio.Extio

	paths []string // all path arguments, read one after another

	fpath string   // current path
	url   *url.URL // if reading from URL

	decompress string

	// optional hooks for stages built on read, called from Run
	onPath  func(i int)         // before reading s.paths[i]
	onMsg   func(*msg.Msg) bool // for each message, false drops it
	skipBad bool                // warn and skip files that fail, instead of stopping

	mu     sync.Mutex         // guards fh and close (Stop runs concurrently with Run)
	client *http.Client       // shared HTTP client, reuses connections across URLs
	vet    func(string) error // iff set, must accept the URL of each redirect
	fh     io.ReadCloser      // can be *os.File or http.Response.Body
	rd     io.Reader
	close  func() // function to close decompressor, if needed
}

func NewRead(parent *core.StageBase) core.Stage {
	s := &Read{StageBase: parent}

	o := &s.Options
	o.IsProducer = true
	o.FilterOut = true
	o.Bidir = true
	o.Descr = "read messages from file(s), URL(s), or stdin (-)"
	o.Args = []string{"path"}

	f := o.Flags
	f.String("decompress", "auto", "decompress the input (bzip2/gz/zstd/none/auto)")

	s.eio = extio.NewExtio(parent, extio.MODE_READ, true)
	return s
}

func (s *Read) Attach() error {
	// NB: more paths with -A, read in the order given, all in the same data format
	s.paths = append([]string{s.K.String("path")}, s.K.Strings("args")...)
	if len(s.paths[0]) == 0 {
		return errors.New("path must be set")
	}

	// check all paths early, then leave the first one set up
	for i := len(s.paths) - 1; i >= 0; i-- {
		if err := s.setup(s.paths[i]); err != nil {
			return err
		}
		// NB: a typo in the 100th path should not surface hours into the run
		if i > 0 && s.url == nil && s.fpath != "-" {
			if _, err := os.Stat(s.fpath); err != nil {
				return err
			}
		}
	}
	return s.attach()
}

// attach is the common part of Attach, after s.paths are set up
func (s *Read) attach() error {
	return s.eio.Attach()
}

// setup parses the path argument p, making it the current path
func (s *Read) setup(p string) error {
	k := s.K

	s.fpath, s.url, s.decompress = p, nil, ""
	if len(s.fpath) == 0 {
		return errors.New("path must be set")
	}

	// looks like a URL?
	if strings.Contains(s.fpath, "://") {
		v, err := url.Parse(s.fpath)
		if err != nil {
			return fmt.Errorf("invalid URL '%s': %w", s.fpath, err)
		} else if v.Scheme != "http" && v.Scheme != "https" {
			return fmt.Errorf("invalid URL scheme '%s', must be http or https", v.Scheme)
		}
		s.url = v
		s.fpath = v.Path
	} else {
		s.fpath = path.Clean(s.fpath)
	}

	// need to decompress?
	switch strings.ToLower(k.String("decompress")) {
	case "none", "", "false":
		break // no decompression
	case "gz", "gzip":
		s.decompress = ".gz"
	case "zstd", "zst", "zstandard":
		s.decompress = ".zstd"
	case "bzip2", "bzip", "bz2", "bz":
		s.decompress = ".bz2"
	case "auto":
		switch path.Ext(s.fpath) {
		case ".bz2":
			s.decompress = ".bz2"
		case ".gz":
			s.decompress = ".gz"
		case ".zstd", ".zst":
			s.decompress = ".zstd"
		}
	default:
		return fmt.Errorf("--decompress '%s': invalid value", k.String("decompress"))
	}

	return nil
}

func (s *Read) Prepare() error {
	return s.open()
}

// open opens the current path, ready to be read from s.rd
func (s *Read) open() error {
	var fh io.ReadCloser // NB: Stop may clear s.fh any time, use the local copy
	if s.url != nil {
		s.Info().Msgf("streaming %s", s.url.String())
		req, err := http.NewRequestWithContext(s.Ctx, "GET", s.url.String(), nil)
		if err != nil {
			return err
		}
		// NB: the body is a stream (no total timeout), but don't hang on a dead server;
		// reuse one client across URLs so consecutive archive files keep TLS connections alive
		if s.client == nil {
			tr := http.DefaultTransport.(*http.Transport).Clone()
			tr.ResponseHeaderTimeout = 30 * time.Second
			s.client = &http.Client{Transport: tr}
			if s.vet != nil {
				s.client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
					if len(via) >= 10 {
						return errors.New("stopped after 10 redirects")
					}
					return s.vet(req.URL.String())
				}
			}
		}
		resp, err := s.client.Do(req)
		if err != nil {
			return err
		} else if resp.StatusCode != 200 {
			resp.Body.Close()
			return fmt.Errorf("%s: %s", s.url.String(), resp.Status)
		}
		fh = resp.Body
	} else if s.fpath == "-" {
		s.Info().Msg("reading stdin")
		fh = io.NopCloser(os.Stdin)
	} else {
		s.Info().Msgf("opening file %s", s.fpath)
		f, err := os.Open(s.fpath)
		if err != nil {
			return err
		}
		fh = f
	}
	if err := s.setFile(fh); err != nil {
		return err
	}

	// need to uncompress on the fly?
	switch s.decompress {
	case ".bz2":
		r, err := bzip2.NewReader(fh, nil)
		if err != nil {
			fh.Close()
			return err
		}
		s.rd = r
		s.setClose(func() { r.Close() })
	case ".gz":
		r, err := gzip.NewReader(fh)
		if err != nil {
			fh.Close()
			return err
		}
		s.rd = r
		s.setClose(func() { r.Close() })
	case ".zstd":
		r, err := zstd.NewReader(fh)
		if err != nil {
			fh.Close()
			return err
		}
		s.rd = r
		s.setClose(r.Close)
	default:
		s.rd = fh // no decompression, just use the file handle
	}

	// decompress in background, in parallel to parsing
	if s.rd != fh {
		ra := newReadAhead(s.rd)
		s.rd = ra
		s.mu.Lock()
		dclose := s.close
		s.close = func() { ra.Close(); dclose() }
		s.mu.Unlock()
	}

	// need to detect data format?
	if s.eio.DetectNeeded() {
		// try from path, then from sample iff needed
		if !s.eio.DetectPath(s.fpath) {
			br := bufio.NewReader(s.rd)
			if !s.eio.DetectSample(br) {
				return fmt.Errorf("could not detect data format")
			}
			s.rd = br // NB: use buffered data
		}
	}

	return nil
}

func (s *Read) Run() error {
	defer func() {
		if s.client != nil {
			s.client.CloseIdleConnections()
		}
	}()

	for i, p := range s.paths {
		if s.onPath != nil {
			s.onPath(i)
		}
		if i > 0 || s.rd == nil { // NB: Prepare opens the first path, unless skipped
			if s.Ctx.Err() != nil {
				return nil // stopped
			}
			if err := s.setup(p); err != nil {
				return err
			}
			if err := s.open(); err != nil {
				if s.Ctx.Err() != nil {
					return context.Cause(s.Ctx)
				} else if s.skip(p, err) {
					continue
				}
				return err
			}
		}

		err := s.eio.ReadStream(s.rd, s.parse)
		s.closeFile()
		if err != nil && !s.skip(p, err) {
			return err
		}
		if err == nil && i+1 < len(s.paths) {
			s.eio.ResetInput()
		}
	}
	return nil
}

// skip returns true iff a failed path p should be skipped
func (s *Read) skip(p string, err error) bool {
	if !s.skipBad || s.Ctx.Err() != nil || errors.Is(err, core.ErrStageStopped) {
		return false
	}
	s.Warn().Err(err).Msgf("skipping %s", p)
	s.eio.ResetInput()
	return true
}

func (s *Read) Stop() error {
	s.Cancel(core.ErrStageStopped) // no more paths, and abort a pending HTTP request
	s.eio.InputClose()
	s.closeFile()
	return nil
}

// parse parses UPDATEs here, in parallel to the pipe, which then skips them.
// NB: on error, m is left as-is: the pipe parses it again, and reports the error
func (s *Read) parse(m *msg.Msg) bool {
	if s.onMsg != nil && !s.onMsg(m) {
		return false
	}
	if m.Type == msg.UPDATE {
		m.CopyData().Parse(s.P.Caps)
	}
	return true
}

// setFile makes fh the current file, unless the stage is already stopping
func (s *Read) setFile(fh io.ReadCloser) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// NB: Stop cancels before closeFile takes the lock, so fh is either closed by it or rejected here
	if s.Ctx.Err() != nil {
		fh.Close()
		return context.Cause(s.Ctx)
	}
	s.fh = fh
	return nil
}

func (s *Read) setClose(f func()) {
	s.mu.Lock()
	s.close = f
	s.mu.Unlock()
}

// closeFile closes the current decompressor and file, if any
func (s *Read) closeFile() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.close != nil {
		s.close()
		s.close = nil
	}
	if s.fh != nil {
		s.fh.Close()
		s.fh = nil
	}
}

// readAhead reads from rd in background, up to a few chunks ahead
type readAhead struct {
	ch   chan []byte   // chunks read from rd
	free chan []byte   // chunks to re-use
	stop chan struct{} // closed on Close
	buf  []byte        // the current chunk
	cur  []byte        // unread part of buf
	err  error         // read error, valid after ch is closed
}

func newReadAhead(rd io.Reader) *readAhead {
	ra := &readAhead{ch: make(chan []byte, 32), free: make(chan []byte, 32), stop: make(chan struct{})}
	go func() {
		defer close(ra.ch)
		for {
			var buf []byte
			select {
			case buf = <-ra.free:
			default:
				buf = make([]byte, 64*1024)
			}
			n, err := rd.Read(buf[:cap(buf)])
			if n > 0 {
				select {
				case ra.ch <- buf[:n]:
				case <-ra.stop:
					return
				}
			}
			if err != nil {
				ra.err = err
				return
			}
		}
	}()
	return ra
}

func (ra *readAhead) Read(p []byte) (int, error) {
	for len(ra.cur) == 0 {
		select {
		case ra.free <- ra.buf:
		default:
		}
		buf, ok := <-ra.ch
		if !ok {
			return 0, ra.err
		}
		ra.buf, ra.cur = buf, buf
	}
	n := copy(p, ra.cur)
	ra.cur = ra.cur[n:]
	return n, nil
}

func (ra *readAhead) Close() {
	close(ra.stop)
}
