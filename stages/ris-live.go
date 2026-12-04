package stages

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"math"
	"math/rand"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bgpfix/bgpfix/json"
	"github.com/bgpfix/bgpfix/pipe"
	"github.com/bgpfix/bgpipe/core"
)

// RisLive reads BGP updates from RIPE RIS Live streaming endpoint
type RisLive struct {
	*core.StageBase
	in *pipe.Input

	url          string
	sub          string
	timeout      time.Duration
	timeout_read time.Duration
	retry        bool
	retry_max    int
	delay_err    time.Duration

	raw []byte // reusable buffer for hex decoding
}

func NewRisLive(parent *core.StageBase) core.Stage {
	var (
		s = &RisLive{StageBase: parent}
		o = &s.Options
		f = o.Flags
	)

	o.Descr = "read BGP updates from RIPE RIS Live"
	o.IsProducer = true
	o.FilterOut = true

	f.String("url", "https://ris-live.ripe.net/v1/stream/?format=json&client=bgpipe",
		"RIS Live streaming endpoint URL")
	f.String("sub", "", "X-RIS-Subscribe header, see https://ris-live.ripe.net/manual/#ris_subscribe")
	f.Duration("timeout", 10*time.Second, "connect timeout (0 means none)")
	f.Duration("read-timeout", 0, "max time between messages (0 means 10s, or none with --sub)")
	f.Bool("retry", true, "retry connection on errors")
	f.Int("retry-max", 0, "maximum number of connection retries (0 means unlimited)")
	f.Duration("delay-err", 3*time.Minute, "treat too old messages as connection errors (0 to disable)")

	return s
}

func (s *RisLive) Attach() error {
	k := s.K
	s.url = k.String("url")
	s.sub = k.String("sub")
	s.timeout = k.Duration("timeout")
	s.timeout_read = k.Duration("read-timeout")
	s.retry = k.Bool("retry")
	s.retry_max = k.Int("retry-max")
	s.delay_err = k.Duration("delay-err")

	// NB: a filtered stream can be quiet for a long time; TCP keepalive still detects dead peers
	if s.timeout_read == 0 {
		if s.sub == "" {
			s.timeout_read = 10 * time.Second
		} else {
			s.timeout_read = math.MaxInt64
		}
	}

	// ensure --sub includes includeRaw=true
	if sl := len(s.sub); sl > 0 {
		if json.Get(json.B(s.sub), "includeRaw") == nil && s.sub[0] == '{' && s.sub[sl-1] == '}' {
			s.sub = s.sub[:sl-1] + `, "includeRaw": true }` // best-effort add includeRaw
		}
		if !json.GetBool(json.B(s.sub), "includeRaw") {
			return fmt.Errorf("invalid --sub: must be JSON object with includeRaw=true")
		}
	}

	s.in = s.P.AddInput(s.Send)
	return nil
}

func (s *RisLive) Run() error {
	defer s.in.Close()

	// HTTP client with connect timeout
	client := &http.Client{
		Transport: &http.Transport{
			DisableKeepAlives: true,      // use 1 dedicated TCP connection per 1 stream session
			ReadBufferSize:    64 * 1024, // 64KiB read buffer

			DialContext: (&net.Dialer{
				Timeout: s.timeout,
			}).DialContext,
			TLSHandshakeTimeout:   s.timeout,
			ResponseHeaderTimeout: s.timeout,
		},
	}

	for try := 1; s.Ctx.Err() == nil; try++ {
		// check retry limit
		if s.retry_max > 0 && try > s.retry_max {
			return fmt.Errorf("max retries (%d) exceeded", s.retry_max)
		}

		// backoff before retry (skip on first try)
		if try > 1 {
			sec := min(60, (try-1)*(try-1)) + rand.Intn(min(try, 10))
			s.Info().Int("try", try).Int("wait_sec", sec).Msg("waiting before reconnect")
			select {
			case <-time.After(time.Duration(sec) * time.Second):
			case <-s.Ctx.Done():
				return context.Cause(s.Ctx)
			}
		}

		// create HTTP request
		req, err := http.NewRequestWithContext(s.Ctx, "GET", s.url, nil)
		if err != nil {
			return fmt.Errorf("failed to create request: %w", err)
		}
		if len(s.sub) > 0 {
			req.Header.Set("X-RIS-Subscribe", s.sub)
		}

		// make request
		s.Debug().Str("url", s.url).Msg("connecting")
		resp, err := client.Do(req)
		if err != nil {
			if !s.retry {
				return fmt.Errorf("connection failed: %w", err)
			}
			s.Warn().Err(err).Msg("connection failed")
			continue
		}

		// check status code
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			if !s.retry {
				return fmt.Errorf("HTTP %s", resp.Status)
			} else {
				s.Warn().Msgf("bad HTTP status: %s", resp.Status)
				continue
			}
		}

		// stream messages
		s.Info().Str("url", s.url).Msg("connected")
		start := time.Now()
		err = s.stream(resp)
		if s.Ctx.Err() != nil {
			return context.Cause(s.Ctx) // stopping
		} else if err == core.ErrStageStopped {
			return err // eg. pipe input closed by head
		} else if !s.retry {
			return fmt.Errorf("stream error: %w", err)
		} else {
			s.Warn().Err(err).Msg("stream ended")
		}

		// reset try count after a session that worked
		// NB: RIS Live closes a quiet stream after 60s, which must not grow the backoff
		if time.Since(start) > 30*time.Second {
			try = 0
		}
	}

	return context.Cause(s.Ctx)
}

func (s *RisLive) stream(resp *http.Response) error {
	defer resp.Body.Close()

	// read timeout
	rt := time.AfterFunc(s.timeout_read, func() {
		s.Error().Msg("read timeout")
		resp.Body.Close()
	})
	defer rt.Stop()

	// prepare scanner, use 1MiB buffer
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(nil, 1024*1024)

	// read lines
	// NB: measure the delay using the newest timestamp seen so far (so one lagging peer does not matter),
	// but only after --delay-err from the start (so a backlog can flush first)
	var (
		grace   = time.Now().Add(s.delay_err)
		last_ts time.Time
	)
	for (rt.Reset(s.timeout_read) || true) && scanner.Scan() {
		// skip empty lines
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}

		// stop the timer to avoid closing while processing
		rt.Stop()

		// parse and process message
		ts, err := s.process(line)
		if s.Ctx.Err() != nil || err == pipe.ErrInClosed {
			return core.ErrStageStopped // stopping
		} else if err != nil {
			s.Warn().Err(err).Msgf("input error: %s", line)
			continue
		} else if ts.IsZero() {
			continue // skipped
		}

		// need to check the delay?
		if s.delay_err > 0 {
			if ts.After(last_ts) {
				last_ts = ts
			}
			if now := time.Now(); now.After(grace) {
				if delay := now.Sub(last_ts); delay > s.delay_err {
					return fmt.Errorf("message delay too high: %s", delay)
				}
			}
		}
	}
	return scanner.Err()
}

// RIS Live JSON paths to extract
var risPaths = [][]string{
	{"type"},
	{"data", "timestamp"},
	{"data", "peer"},
	{"data", "peer_asn"},
	{"data", "id"},
	{"data", "host"},
	{"data", "type"},
	{"data", "raw"},
}

// process parses buf and writes the resulting BGP message to the pipe,
// returning the message timestamp.
func (s *RisLive) process(buf []byte) (ts time.Time, _ error) {
	// sanity check
	if l := len(buf); l < 10 || buf[0] != '{' || buf[l-1] != '}' {
		return ts, fmt.Errorf("invalid JSON")
	}

	// parse JSON
	var (
		ris_type string
		msg_type string
		peer_ip  string
		peer_asn string
		id       string
		host     string
		raw_hex  []byte
	)
	if err := json.ObjectPaths(buf, func(pid int, val []byte, typ json.Type) error {
		switch pid {
		case 0: // type
			ris_type = json.S(val) // NB: do not store
		case 1: // data.timestamp
			v, err := strconv.ParseFloat(json.S(val), 64)
			if err != nil {
				return fmt.Errorf("invalid timestamp: %w", err)
			}
			sec, nsec := math.Modf(v)
			ts = time.Unix(int64(sec), int64(nsec*1e9)).UTC()
		case 2: // data.peer
			peer_ip = string(val)
		case 3: // data.peer_asn
			peer_asn = string(val)
		case 4: // data.id
			id = string(val)
		case 5: // data.host
			host = string(val)
		case 6: // data.type
			msg_type = json.S(val) // NB: do not store
		case 7: // data.raw
			raw_hex = val
		}
		return nil
	}, risPaths...); err != nil {
		return ts, err
	}

	// sanity checks
	switch {
	case ris_type == "ris_error":
		s.Warn().Msgf("RIS Live error: %s", buf)
		return ts, nil
	case ris_type != "ris_message":
		return ts, nil // NB: silently skip
	case msg_type == "STATE":
		return ts, nil // NB: silently skip
	case ts.IsZero():
		return ts, fmt.Errorf("missing timestamp")
	case len(peer_ip) == 0:
		return ts, fmt.Errorf("missing peer")
	case len(peer_asn) == 0:
		return ts, fmt.Errorf("missing peer_asn")
	case len(host) == 0:
		return ts, fmt.Errorf("missing host")
	case len(raw_hex) == 0:
		return ts, fmt.Errorf("missing raw hex data")
	}

	// decode hex to bytes
	if rl := hex.DecodedLen(len(raw_hex)); cap(s.raw) < rl {
		s.raw = make([]byte, rl)
	} else {
		s.raw = s.raw[:rl]
	}
	if n, err := hex.Decode(s.raw, raw_hex); err != nil {
		return ts, fmt.Errorf("invalid raw hex: %w", err)
	} else {
		s.raw = s.raw[:n]
	}

	// parse s.raw as a new msg
	P := s.P
	msg := P.GetMsg()
	switch n, err := msg.FromBytes(s.raw); {
	case err != nil:
		P.PutMsg(msg)
		return ts, fmt.Errorf("BGP parse error: %w", err)
	case n != len(s.raw):
		P.PutMsg(msg)
		return ts, fmt.Errorf("dangling bytes after BGP message: %d/%d", n, len(s.raw))
	}

	// add metadata
	msg.Time = ts
	tags := &msg.Tags
	tags.Set("PEER_IP", peer_ip)
	tags.Set("PEER_AS", peer_asn)
	tags.Set("ris-live/id", id)
	tags.Set("ris-live/host", host)
	if col, _, _ := strings.Cut(host, "."); len(col) > 0 {
		tags.Set("COLLECTOR", col)
	}

	// write to pipe
	msg.CopyData()
	return ts, s.in.WriteMsg(msg)
}
