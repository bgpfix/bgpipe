package util

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/bgpfix/bgpfix/pipe"
	"github.com/bgpfix/bgpipe/core"
)

// ConnPublish publishes connection information to stage s's pipe KV store, for the benefit of other stages.
// It sets L_LOCAL_ADDR, L_LOCAL_PORT, L_REMOTE_ADDR, L_REMOTE_PORT for the first stage,
// and R_LOCAL_ADDR, R_LOCAL_PORT, R_REMOTE_ADDR, R_REMOTE_PORT for the last stage.
func ConnPublish(s *core.StageBase, conn net.Conn) {
	var todo map[string]string
	if s.IsFirst {
		todo = map[string]string{
			"L_LOCAL":  conn.LocalAddr().String(),
			"L_REMOTE": conn.RemoteAddr().String(),
		}
	} else if s.IsLast {
		todo = map[string]string{
			"R_LOCAL":  conn.LocalAddr().String(),
			"R_REMOTE": conn.RemoteAddr().String(),
		}
	} else {
		s.Error().Msg("ConnPublish: not first or last stage")
		return
	}

	kv := s.P.KV
	for name, val := range todo {
		addrport, err := netip.ParseAddrPort(val)
		if err != nil {
			s.Err(err).Msgf("ConnPublish %s: could not parse %s", name, val)
			continue
		}
		s.Info().Msgf("connection %s = %s", name, addrport.String())
		kv.Store(name, addrport)
		kv.Store(name+"_ADDR", addrport.Addr())
		kv.Store(name+"_PORT", addrport.Port())
	}
}

// countWriter counts the bytes written to W
type countWriter struct {
	W io.Writer
	N atomic.Int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.W.Write(p)
	c.N.Add(int64(n))
	return n, err
}

// ConnBGP handles an opened BGP connection conn for stage s
func ConnBGP(s *core.StageBase, conn net.Conn, in *pipe.Input) error {
	closed_timeout := s.K.Duration("closed-timeout")

	s.Info().Msgf("connected %s -> %s", conn.LocalAddr(), conn.RemoteAddr())

	// get tcp conn (the one under TLS, if any)
	tcp, _ := conn.(*net.TCPConn)
	if tc, ok := conn.(*tls.Conn); ok {
		tcp, _ = tc.NetConn().(*net.TCPConn)
	}
	if tcp == nil {
		conn.Close()
		return fmt.Errorf("could not get TCPConn")
	}

	// discard data after conn.Close()?
	if err := tcp.SetLinger(0); err != nil {
		s.Info().Err(err).Msg("SetLinger failed")
	}

	// NB: if we wrote everything, let the kernel deliver it (no RST on close)
	wrote_all := false
	defer func() {
		if wrote_all {
			tcp.SetLinger(-1)
		}
		conn.Close()
	}()

	// variables for reader / writer
	// NB: count as we go, as one side may still be running when we return
	rcnt := countWriter{W: in}
	wcnt := countWriter{W: conn} // NB: writes through TLS, if any
	rch := make(chan error, 1)
	wch := make(chan error, 1)

	// read from conn
	go func() {
		_, err := io.Copy(&rcnt, conn)
		s.Trace().Err(err).Msg("connection reader returned")
		tcp.CloseRead()
		rch <- err

		if closed_timeout > 0 {
			time.Sleep(closed_timeout)
			s.Cancel(io.EOF)
		}
	}()

	// write to conn
	go func() {
		pipeline := s.P.LineFor(s.Send.Flip()) // NB: what reaches our end
		_, err := io.Copy(&wcnt, pipeline)
		s.Trace().Err(err).Msg("connection writer returned")
		conn.(interface{ CloseWrite() error }).CloseWrite()
		wch <- err

		// NB: we're done writing: give the peer time to read it all and close its
		// side (closing first would make its next packet RST away unread data)
		if closed_timeout > 0 {
			time.Sleep(max(closed_timeout, 30*time.Second))
			s.Cancel(core.ErrStageStopped)
		}
	}()

	// wait for error on any side, or both sides EOF
	var err error
	running := 2
	for err == nil && running > 0 {
		select {
		case <-s.Ctx.Done():
			err = context.Cause(s.Ctx)
			running = 0
		case err = <-rch:
			running--
			if err == io.EOF {
				err = nil
			}
		case err = <-wch:
			running--
			if err == io.EOF {
				err = nil
			}
			wrote_all = err == nil
		}
	}

	s.Info().Err(err).Int64("read", rcnt.N.Load()).Int64("wrote", wcnt.N.Load()).Msg("connection closed")
	return err
}

// DialRetry is a dialer.DialContext wrapper that adds connection timeout and retry with
// exponential backoff and jitter. Stage s can have many konfig options to tune the dialing.
func DialRetry(s *core.StageBase, dialer *net.Dialer, network, address string) (net.Conn, error) {
	k := s.K
	timeout := k.Duration("timeout")
	retry := k.Bool("retry")
	retry_max := k.Int("retry-max")
	do_tls := k.Bool("tls")
	insecure := k.Bool("insecure")

	// make a copy of the dialer (in case we need to modify it)
	var dial net.Dialer
	if dialer != nil {
		dial = *dialer
	}

	// tune keepalive?
	if v := k.Duration("keepalive"); v != 0 {
		dial.KeepAlive = v
	}

	// bind to given local address?
	if v := k.String("bind"); v != "" {
		// bind needs a port number?
		if _, _, err := net.SplitHostPort(v); err != nil {
			if a, err := netip.ParseAddr(v); err == nil {
				v = netip.AddrPortFrom(a, 0).String()
			} else {
				v += ":0" // no idea, best-effort try
			}
		}

		// resolve and set local address
		la, err := net.ResolveTCPAddr(network, v)
		if err != nil {
			return nil, fmt.Errorf("could not resolve local address %s: %w", v, err)
		}
		dial.LocalAddr = la
	}

	// disable IPv6?
	if k.Bool("no-ipv6") {
		dial.FallbackDelay = -1
	}

	// dial timeout
	var ctx context.Context
	var cancel context.CancelFunc
	if timeout == 0 {
		timeout = 15 * time.Second // default timeout
	}

	for try := 0; ; try++ {
		// need to wait before retrying?
		if try > 0 {
			sec := min(60, try*try) + rand.Intn(try)
			s.Info().Msgf("dialing %s %s (retry %d/%d in %ds)", network, address, try, retry_max, sec)

			select {
			case <-time.After(time.Second * time.Duration(sec)):
				break
			case <-s.Ctx.Done():
				return nil, context.Cause(s.Ctx)
			}
		} else { // first attempt
			s.Info().Msgf("dialing %s %s", network, address)
		}

		// add timeout?
		if timeout > 0 {
			ctx, cancel = context.WithTimeout(s.Ctx, timeout)
		} else {
			ctx, cancel = s.Ctx, nil
		}

		// attempt the dial
		var conn net.Conn
		var err error
		if do_tls {
			tls_dialer := &tls.Dialer{
				NetDialer: &dial,
				Config: &tls.Config{
					InsecureSkipVerify: insecure,
				},
			}
			conn, err = tls_dialer.DialContext(ctx, network, address)
		} else {
			conn, err = dial.DialContext(ctx, network, address)
		}
		if cancel != nil {
			cancel()
		}

		// check the result
		if err == nil {
			return conn, nil // success
		} else if s.Ctx.Err() != nil {
			return nil, context.Cause(s.Ctx) // stopping
		} else if !retry || (retry_max > 0 && try >= retry_max) {
			return nil, err // no (more) retries
		} else {
			// NB: retry also "connection refused" etc., eg. while the other side restarts
			s.Warn().Err(err).Msg("dial failed, retrying")
			continue
		}
	}
}
