package extio

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/bgpfix/bgpfix/bmp"
	"github.com/bgpfix/bgpfix/exa"
	"github.com/bgpfix/bgpfix/meta"
	"github.com/bgpfix/bgpfix/mrt"
	"github.com/bgpfix/bgpfix/msg"
	"github.com/bgpfix/bgpfix/pipe"
	"github.com/bgpfix/bgpipe/core"
	"github.com/bgpfix/bgpipe/pkg/util"
	"github.com/valyala/bytebufferpool"
)

// MAX_LINE bounds a text line (same as the websocket message limit)
const MAX_LINE = 4 * 1024 * 1024

var (
	bbpool   bytebufferpool.Pool
	mrtPool  = sync.Pool{New: func() any { return mrt.NewMrt() }}
	bmpPool  = sync.Pool{New: func() any { return bmp.NewBmp() }}
	obmpPool = sync.Pool{New: func() any { return bmp.NewOpenBmp() }}
	exaPool  = sync.Pool{New: func() any { return exa.NewExa() }}
)

// Extio helps in I/O with external processes eg. a background JSON filter,
// or a remote websocket processor.
// You must read Output and return disposed buffers using Put().
type Extio struct {
	*core.StageBase

	mode     Mode // extio mode of operation
	Detected bool // auto-detected the data format?
	ExaAck   bool // --format exa --read: answer each command with "done" or "error" in Output, like ExaBGP

	opt_type   map[msg.Type]bool // --type
	opt_skip   map[msg.Type]bool // --skip
	opt_raw    bool              // --format=raw
	opt_mrt    bool              // --format=mrt
	opt_exa    bool              // --format=exa
	opt_bmp    bool              // --format=bmp
	opt_obmp   bool              // --format=obmp
	opt_copy   bool              // --copy
	opt_noseq  bool              // --no-seq
	opt_notime bool              // --no-time
	opt_notags bool              // --no-tags
	opt_pardon bool              // --pardon

	mrt *mrt.Reader  // MRT reader
	bmp *bmp.Reader  // BMP reader
	buf bytes.Buffer // for ReadBuf()

	bmpw    bmp.Writer // BMP output: adds Initiation and Peer Up
	bmpw_mu sync.Mutex // guards bmpw, and keeps its output in order

	Callback   *pipe.Callback // our callback for capturing bgpipe output
	InputL     *pipe.Input    // our L input to bgpipe
	InputR     *pipe.Input    // our R input to bgpipe
	InputD     *pipe.Input    // default input if data doesn't specify the direction
	drop_input atomic.Bool    // if true, drop all input from the process
	discard    bool           // text input: skipping the rest of an oversized line

	Output chan *bytebufferpool.ByteBuffer // output ready to be sent to the process
	Pool   *bytebufferpool.Pool            // pool of byte buffers
}

type Mode = int

const (
	MODE_DEFAULT      = 0    // accept both input and output to/from bgpipe
	MODE_READ    Mode = 0x01 // no output from bgpipe
	MODE_WRITE   Mode = 0x02 // no input to bgpipe
	MODE_COPY    Mode = 0x10 // copy from pipe (mirror), don't consume the messages
)

// NewExtio creates a new object for given stage.
func NewExtio(parent *core.StageBase, mode Mode, autodetect bool) *Extio {
	eio := &Extio{
		StageBase: parent,
		Output:    make(chan *bytebufferpool.ByteBuffer, 100),
		Pool:      &bbpool,
		mode:      mode,
	}
	eio.bmpw.SysName = "bgpipe"

	// add CLI options iff needed
	f := eio.Options.Flags
	if f.Lookup("format") == nil {
		if autodetect {
			f.String("format", "auto", "data format (json/raw/mrt/exa/bmp/obmp/auto)")
		} else {
			f.String("format", "json", "data format (json/raw/mrt/exa/bmp/obmp)")
		}
		f.StringSlice("type", []string{}, "skip messages NOT of specified type(s)")
		f.StringSlice("skip", []string{}, "skip messages of specified type(s)")

		if mode&(MODE_READ|MODE_WRITE) == 0 {
			f.Bool("read", false, "read-only mode (no output from bgpipe)")
			f.Bool("write", false, "write-only mode (no input to bgpipe)")
		}

		if mode&MODE_READ == 0 && mode&MODE_COPY == 0 {
			f.Bool("copy", false, "copy messages instead of filtering (mirror)")
		}

		if mode&MODE_WRITE == 0 {
			f.Bool("pardon", false, "ignore input errors")
			f.Bool("no-seq", false, "overwrite input message sequence number")
			f.Bool("no-time", false, "overwrite input message time")
			f.Bool("no-tags", false, "drop input message tags")
		}
	}

	return eio
}

// DetectNeeded returns true iff data format detection is (still) needed
// Must be called after Attach().
func (eio *Extio) DetectNeeded() bool {
	return !eio.Detected && eio.K.String("format") == "auto"
}

// DetectPath tries to detect data format from given path.
// Returns true if format was successfully detected.
// Must be called after Attach().
func (eio *Extio) DetectPath(path string) (success bool) {
	defer func() {
		if success {
			eio.Detected = true
		}
	}()

	base := strings.ToLower(filepath.Base(path))

	// drop compression suffixes
	fname := base
	switch ext := filepath.Ext(fname); ext {
	case ".gz", ".zstd", ".zst", ".bz2":
		fname = strings.TrimSuffix(fname, ext)
	}

	// detect by extension
	switch filepath.Ext(fname) {
	case ".mrt":
		eio.opt_mrt = true
		return true
	case ".exa":
		eio.opt_exa = true
		return true
	case ".bmp":
		eio.opt_bmp = true
		return true
	case ".obmp":
		eio.opt_obmp = true
		return true
	case ".json", ".jsonl", ".txt":
		// default JSON
		return true
	case ".raw", ".bin", ".bgp":
		eio.opt_raw = true
		return true
	}

	// looks like RouteViews / RIPE RIS MRT dumps? NB: after extensions, eg. for updates.20260101.0000.json
	switch {
	case strings.HasPrefix(base, "updates.2") || base == "latest-update.gz":
		eio.opt_mrt = true
		return true
	case strings.HasPrefix(base, "rib.2") || strings.HasPrefix(base, "bview.2") || base == "latest-bview.gz":
		eio.opt_mrt = true
		return true
	}

	return false
}

// DetectSample tries to detect data format by peeking at the buffered reader.
// Returns true if format was successfully detected.
// Must be called after Attach().
func (eio *Extio) DetectSample(br *bufio.Reader) (success bool) {
	buf, err := br.Peek(1)
	if err != nil {
		return false
	}
	defer func() {
		if success {
			eio.Detected = true
		}
	}()

	// looks like JSON? NB: MRT can start with '[' too (2018 timestamps), but text never has NUL
	buf, _ = br.Peek(mrt.HEADLEN) // NB: may be shorter, eg. a tiny JSON file
	if (buf[0] == '[' || buf[0] == '{') && bytes.IndexByte(buf, 0) < 0 {
		// default JSON
		return true
	}

	// looks like exabgp?
	buf, err = br.Peek(8)
	if err != nil {
		return false
	} else if exa.IsExaBytes(buf) {
		eio.opt_exa = true
		return true
	}

	// looks like raw BGP?
	buf, err = br.Peek(16)
	if err != nil {
		return false
	} else if bytes.HasPrefix(buf, msg.BgpMarker) {
		eio.opt_raw = true
		return true
	}

	// looks like OpenBMP? (starts with "OBMP")
	buf, err = br.Peek(4)
	if err != nil {
		return false
	} else if string(buf) == bmp.OPENBMP_MAGIC {
		eio.opt_obmp = true
		return true
	}

	// looks like raw BMP? (version 3, check common header pattern)
	buf, err = br.Peek(6)
	if err != nil {
		return false
	} else if buf[0] == bmp.VERSION && buf[5] <= 6 { // version 3, valid msg type
		ml := int(binary.BigEndian.Uint32(buf[1:5]))
		if ml >= msg.HEADLEN && ml <= 64*1024 { // sane length <= 64KiB
			eio.opt_bmp = true
			return true
		}
	}

	// looks like an MRT RIB dump? (starts with TABLE_DUMP_V2 PEER_INDEX_TABLE)
	buf, err = br.Peek(mrt.HEADLEN)
	if err != nil {
		return false
	} else if mrt.Type(binary.BigEndian.Uint16(buf[4:6])) == mrt.TABLE_DUMP2 &&
		mrt.Sub(binary.BigEndian.Uint16(buf[6:8])) == mrt.PEER_INDEX_TABLE {
		eio.opt_mrt = true
		return true
	}

	// wild shot: looks like MRT BGP4MP_MESSAGE?
	// peek max. size for MRT ET + BGP4MP AS4 IPv6 + BGP marker
	buf, err = br.Peek(mrt.HEADLEN + 4 + 3*4 + 16*2 + msg.MARKLEN)
	if err != nil {
		return false
	} else if bytes.Contains(buf, msg.BgpMarker) {
		eio.opt_mrt = true
		return true
	}

	return false
}

// Attach must be called from the parent stage attach
func (eio *Extio) Attach() error {
	p := eio.P
	k := eio.K

	// options
	opt_read := k.Bool("read")
	opt_write := k.Bool("write")
	eio.opt_copy = k.Bool("copy")
	eio.opt_noseq = k.Bool("no-seq")
	eio.opt_notime = k.Bool("no-time")
	eio.opt_notags = k.Bool("no-tags")
	eio.opt_pardon = k.Bool("pardon")

	// data format
	switch strings.ToLower(k.String("format")) {
	case "json":
		// default
	case "raw":
		eio.opt_raw = true
	case "mrt":
		eio.opt_mrt = true
	case "exa":
		eio.opt_exa = true
	case "bmp":
		eio.opt_bmp = true
	case "obmp":
		eio.opt_obmp = true
	case "auto":
		// handled elsewhere
	default:
		return fmt.Errorf("invalid --format '%s'", k.String("format"))
	}

	// overrides
	if eio.mode&MODE_READ != 0 {
		opt_read = true
	}
	if eio.mode&MODE_WRITE != 0 {
		opt_write = true
	}
	if eio.mode&MODE_COPY != 0 {
		eio.opt_copy = true
	}

	// parse --type and --skip
	if types, err := core.ParseTypes(k.Strings("type"), nil); err != nil {
		return fmt.Errorf("--type: %w", err)
	} else if len(types) > 0 {
		eio.opt_type = make(map[msg.Type]bool, len(types))
		for _, t := range types {
			eio.opt_type[t] = true
		}
	}
	if types, err := core.ParseTypes(k.Strings("skip"), nil); err != nil {
		return fmt.Errorf("--skip: %w", err)
	} else if len(types) > 0 {
		eio.opt_skip = make(map[msg.Type]bool, len(types))
		for _, t := range types {
			eio.opt_skip[t] = true
		}
	}
	for t := range eio.opt_skip {
		delete(eio.opt_type, t)
	}

	// check options
	if opt_read || opt_write {
		if opt_read && opt_write {
			return fmt.Errorf("--read and --write: must not use both at the same time")
		} else {
			eio.opt_copy = true // read/write-only doesn't make sense without --copy
		}
	}
	if eio.opt_copy {
		k.Set("copy", true) // NB: for --explain
	}

	// NB: only API scripts want the replies; a filter would echo them back
	eio.ExaAck = eio.ExaAck && opt_read

	// not write-only? produce input to bgpipe
	if !opt_write {
		if eio.Send == meta.DIR_LR {
			eio.InputL = p.AddInput(meta.DIR_L)
			eio.InputR = p.AddInput(meta.DIR_R)
			if eio.IsLast {
				eio.InputD = eio.InputL
			} else {
				eio.InputD = eio.InputR
			}
		} else if eio.Send == meta.DIR_L {
			eio.InputL = p.AddInput(meta.DIR_L)
			eio.InputR = eio.InputL // redirect R messages to L
			eio.InputD = eio.InputL
		} else {
			eio.InputR = p.AddInput(meta.DIR_R)
			eio.InputL = eio.InputR // redirect L messages to R
			eio.InputD = eio.InputR
		}

		eio.newReaders()
	} else {
		eio.Options.IsProducer = false
		eio.Options.FilterOut = false // NB: no inputs to filter
		eio.drop_input.Store(true)    // NB: ignore anything the other side sends
	}

	// not read-only? capture bgpipe output to eio.Output
	if !opt_read {
		eio.Callback = p.OnMsg(eio.OnMsg, eio.Dir)
		cb := eio.Callback

		// override message types?
		for t := range eio.opt_type {
			cb.Types = append(cb.Types, t)
		}
	} else {
		eio.Options.FilterIn = false // NB: no callbacks to filter
	}

	return nil
}

// ReadSingle reads single message from the process, as bytes in buf.
// Does not keep a reference to buf (copies buf if needed).
// Can be used concurrently. cb may be nil.
func (eio *Extio) ReadSingle(buf []byte, cb pipe.CallbackFunc) (read_err error) {
	// drop on the floor?
	if eio.drop_input.Load() {
		return nil
	}

	// use callback?
	check := eio.checkMsg
	if cb != nil {
		check = func(m *msg.Msg) bool {
			return eio.checkMsg(m) && cb(m)
		}
	}

	// parse
	m := eio.P.GetMsg()
	if eio.opt_raw { // raw message
		switch n, err := m.FromBytes(buf); {
		case err != nil:
			read_err = err // parse error
		case n != len(buf):
			read_err = ErrLength // dangling bytes after msg?
		}

	} else if eio.opt_mrt { // MRT message
		mr := mrtPool.Get().(*mrt.Mrt) // NB: m.CopyData() called eventually
		defer mrtPool.Put(mr)

		switch n, err := eio.mrt.FromBytes(buf, m, mr); {
		case err == mrt.ErrSub:
			eio.P.PutMsg(m)
			return nil // silent skip, BGP4MP but not a message
		case err != nil:
			read_err = err // parse error
		case n != len(buf):
			read_err = ErrLength // dangling bytes after msg?
		}

	} else if eio.opt_bmp || eio.opt_obmp { // BMP/OBMP message
		bm := bmpPool.Get().(*bmp.Bmp) // NB: m.CopyData() called eventually
		defer bmpPool.Put(bm)

		var om *bmp.OpenBmp
		if eio.opt_obmp {
			om = obmpPool.Get().(*bmp.OpenBmp)
			defer obmpPool.Put(om)
		}
		eio.bmp.OpenBMP = eio.opt_obmp

		switch n, err := eio.bmp.FromBytes(buf, m, bm, om); {
		case err == bmp.ErrNotRouteMonitoring:
			eio.P.PutMsg(m)
			return nil // silent skip, not a Route Monitoring message
		case err != nil:
			read_err = err // parse error
		case n != len(buf):
			read_err = ErrLength // dangling bytes after msg?
		}

	} else { // parse text in buf into m
		buf = bytes.TrimSpace(buf)
		switch {
		case len(buf) == 0 || buf[0] == '#': // comment
			eio.P.PutMsg(m)
			return nil
		case buf[0] == '[': // a BGP message
			// TODO: optimize unmarshal (lookup cache of recently marshaled msgs)
			read_err = m.FromJSON(buf)

			// convenience: treat empty messages as KEEPALIVE
			if read_err == nil && m.Type == msg.INVALID {
				m.Switch(msg.KEEPALIVE)
			}
		case buf[0] == '{': // an UPDATE
			read_err = m.Switch(msg.UPDATE).Update.FromJSON(buf)
		case eio.opt_exa && exa.IsExaBytes(buf): // exabgp
			x, err := exa.NewExaLine(string(buf))
			if err == nil {
				eio.exaSelf(x)
				err = x.ToMsg(m)
			}
			if err != nil {
				read_err = fmt.Errorf("exa: %w", err)
			}

			// NB: ExaBGP scripts may wait for this after each command (eg. exabgp healthcheck)
			if eio.ExaAck {
				bb := eio.Pool.Get()
				if err == nil {
					bb.WriteString("done\n")
				} else {
					bb.WriteString("error\n")
				}
				if !util.Send(eio.Output, bb) {
					eio.Pool.Put(bb)
				}
			}

		default:
			read_err = ErrFormat
		}
	}

	// parse error?
	if read_err != nil {
		if eio.opt_pardon {
			read_err = nil
		} else if eio.opt_raw || !utf8.Valid(buf) { // NB: eg. binary data read as text
			eio.Err(read_err).Hex("input", buf[:min(len(buf), 100)]).Msg("input read single error")
		} else {
			eio.Err(read_err).Bytes("input", buf[:min(len(buf), 1000)]).Msg("input read single error")
		}
		eio.P.PutMsg(m)
		return read_err
	}

	// pre-process
	if !check(m) {
		eio.P.PutMsg(m)
		return nil
	}

	// sail!
	m.CopyData()
	switch m.Dir {
	case meta.DIR_L:
		return eio.InputL.WriteMsg(m)
	case meta.DIR_R:
		return eio.InputR.WriteMsg(m)
	default:
		return eio.InputD.WriteMsg(m)
	}
}

// exaSelf fills in what ExaBGP takes from its BGP session, if we have one:
// the address for next-hop self, and our ASN for a route with no as-path (eBGP only)
func (eio *Extio) exaSelf(x *exa.Exa) {
	if x.Action != "announce" {
		return
	}

	p := eio.P
	addr, us, peer := "R_LOCAL_ADDR", p.R.Open.Load(), p.L.Open.Load()
	if eio.InputD.Dir == meta.DIR_L {
		addr, us, peer = "L_LOCAL_ADDR", peer, us
	}

	if x.NextHop == "self" {
		if v, ok := p.KV.Load(addr); ok {
			x.NextHop = fmt.Sprint(v)
		}
	}
	if len(x.ASPath) == 0 && us != nil && peer != nil && us.GetASN() != peer.GetASN() {
		x.ASPath = append(x.ASPath, us.GetASN())
	}
}

// newReaders creates new MRT and BMP readers
func (eio *Extio) newReaders() {
	eio.mrt = mrt.NewReader(eio.P, eio.InputD)
	eio.mrt.NoTags = eio.opt_notags

	eio.bmp = bmp.NewReader(eio.P, eio.InputD)
	eio.bmp.NoTags = eio.opt_notags
	eio.bmp.OpenBMP = eio.opt_obmp
}

// ResetInput drops partial input left by a failed stream (eg. a truncated file),
// so the next stream starts clean. NB: not for raw input, buffered in the pipe.
func (eio *Extio) ResetInput() {
	eio.buf.Reset()
	eio.discard = false
	if eio.mrt != nil {
		eio.newReaders()
	}
}

// ReadBuf reads all messages from the process, as bytes in buf, buffering if needed.
// Must not be used concurrently. cb may be nil.
func (eio *Extio) ReadBuf(buf []byte, cb pipe.CallbackFunc) (read_err error) {
	// drop on the floor?
	if eio.drop_input.Load() {
		return nil
	}

	check := eio.checkMsg
	if cb != nil {
		check = func(m *msg.Msg) bool {
			return eio.checkMsg(m) && cb(m)
		}
	}

	// raw message?
	if eio.opt_raw { // raw message(s)
		_, err := eio.InputD.WriteFunc(buf, check)
		switch err {
		case nil:
			break // success
		case io.ErrUnexpectedEOF:
			return nil // wait for more
		default:
			read_err = err
		}
	} else if eio.opt_mrt { // MRT message(s)
		_, err := eio.mrt.WriteFunc(buf, check)
		for eio.opt_pardon && err != nil && err != io.ErrUnexpectedEOF && !errors.Is(err, pipe.ErrInClosed) {
			_, err = eio.mrt.WriteFunc(nil, check) // NB: the rest of buf, buffered after the error
		}
		switch err {
		case nil:
			break // success
		case io.ErrUnexpectedEOF:
			return nil // wait for more
		default:
			read_err = err
		}
	} else if eio.opt_bmp || eio.opt_obmp { // BMP/OBMP message(s)
		eio.bmp.OpenBMP = eio.opt_obmp
		_, err := eio.bmp.WriteFunc(buf, check)
		switch err {
		case nil:
			break // success
		case bmp.ErrShort:
			return nil // wait for more
		default:
			read_err = err
		}
	} else { // buffer and parse all lines in buf so far
		// after an oversized line, skip what is left of it
		if eio.discard {
			i := bytes.IndexByte(buf, '\n')
			if i < 0 {
				return nil
			}
			buf, eio.discard = buf[i+1:], false
		}

		eio.buf.Write(buf)
		for {
			i := bytes.IndexByte(eio.buf.Bytes(), '\n')
			if i < 0 {
				break
			}
			line := eio.buf.Next(i + 1)
			if len(line) > MAX_LINE {
				if !eio.opt_pardon {
					eio.Err(ErrLength).Msg("input read stream error")
					return ErrLength // NB: stop now, before the lines that follow
				}
				continue
			}
			if err := eio.ReadSingle(line, cb); err != nil {
				return err
			}
		}

		// an endless line would grow the buffer without bound
		if eio.buf.Len() > MAX_LINE {
			eio.buf.Reset()
			eio.discard = true
			read_err = ErrLength
		}
	}

	// parse error?
	if errors.Is(read_err, pipe.ErrInClosed) {
		return read_err // not a parse error
	} else if read_err != nil && !eio.opt_pardon {
		eio.Err(read_err).Msg("input read stream error")
		return read_err
	}

	return nil
}

// ReadStream is a ReadBuf wrapper that reads from an io.Reader.
// Must not be used concurrently. cb may be nil.
func (eio *Extio) ReadStream(rd io.Reader, cb pipe.CallbackFunc) (read_err error) {
	// NB: pipe input closed (eg. by head) is a clean stop, also during MRT flush
	defer func() {
		if errors.Is(read_err, pipe.ErrInClosed) {
			read_err = core.ErrStageStopped
		}
	}()

	// flush emits pending aggregated messages (MRT table dumps)
	flush := func() error {
		if !eio.opt_mrt || eio.mrt == nil {
			return nil
		}
		check := eio.checkMsg
		if cb != nil {
			check = func(m *msg.Msg) bool {
				return eio.checkMsg(m) && cb(m)
			}
		}
		return eio.mrt.Flush(check)
	}

	buf := make([]byte, 64*1024)
	for {
		// block on read, try parsing
		n, err := rd.Read(buf)
		if n > 0 {
			read_err = eio.ReadBuf(buf[:n], cb)
		}

		// should stop here?
		switch {
		case read_err != nil:
			if !errors.Is(read_err, pipe.ErrInClosed) {
				flush() // NB: keep the complete routes read so far
			}
			return read_err
		case err == io.EOF:
			// NB: the last line may lack the newline; don't lose it, nor glue it to the next input
			if eio.buf.Len() > 0 || eio.discard {
				if err := eio.ReadBuf([]byte{'\n'}, cb); err != nil {
					return err
				}
			}
			if err := flush(); err != nil {
				return err
			}

			// NB: a truncated MRT record must not glue onto the next input
			if eio.opt_mrt && eio.mrt != nil {
				if n := eio.mrt.Buffered(); n > 0 {
					eio.ResetInput()
					if !eio.opt_pardon {
						return fmt.Errorf("MRT: truncated record at the end (%d bytes)", n)
					}
				}
			}
			return nil
		case err != nil:
			flush() // NB: keep the complete routes read so far, eg. on a broken download
			return err
		}

		// grow buffer?
		if l := len(buf); n > l/2 && l <= 4*1024*1024 {
			buf = make([]byte, l*2)
		}
	}
}

func (eio *Extio) checkMsg(m *msg.Msg) bool {
	// filter message type?
	if eio.opt_type != nil && !eio.opt_type[m.Type] {
		return false
	}
	if eio.opt_skip != nil && eio.opt_skip[m.Type] {
		return false
	}

	// overwrite message metadata?
	if eio.opt_noseq {
		m.Seq = 0
	}
	if eio.opt_notime {
		m.Time = time.Now().UTC()
	}
	if eio.opt_notags {
		m.Tags.Reset()
	}

	// take it
	return true
}

// IsBMP returns true iff writing --format bmp
func (eio *Extio) IsBMP() bool {
	return eio.opt_bmp
}

// OnMsg queues BGP message to the process. Can be used concurrently.
func (eio *Extio) OnMsg(m *msg.Msg) (keep bool) {
	// should skip message type? (NB: --type already handled by the callback manager)
	if eio.opt_skip != nil && eio.opt_skip[m.Type] {
		return true
	}

	// filter the message?
	// NB: avoid modifying mx.Action before serialization
	keep = eio.opt_copy

	// copy to a bytes buffer
	var err error
	bb := eio.Pool.Get()
	switch {
	case eio.opt_raw:
		err = m.Marshal(eio.P.Caps)
		if err != nil {
			break
		}
		_, err = m.WriteTo(bb)

	case eio.opt_mrt:
		// marshal BGP message first
		err = m.Marshal(eio.P.Caps)
		if err != nil {
			break
		}

		// get MRT from pool
		mr := mrtPool.Get().(*mrt.Mrt)
		defer mrtPool.Put(mr)
		mr.Reset().Switch(mrt.BGP4MP_ET)

		// marshal BGP into BGP4MP
		err = mr.Bgp4.FromMsg(m, eio.P.Caps)
		if err != nil {
			break
		}

		// marshal BGP4MP into MRT
		err = mr.Marshal()
		if err != nil {
			break
		}

		_, err = mr.WriteTo(bb)

	case eio.opt_exa:
		x := exaPool.Get().(*exa.Exa)
		defer exaPool.Put(x)
		x.Reset()

		for range x.IterMsg(m) {
			bb.WriteString(x.String() + "\n") // NB: no error possible
		}

	case eio.opt_bmp, eio.opt_obmp:
		// NB: Route Monitoring carries UPDATEs only (RFC 7854/4.6)
		if m.Type != msg.UPDATE {
			eio.Pool.Put(bb)
			return keep
		}

		// marshal BGP message first
		err = m.Marshal(eio.P.Caps)
		if err != nil {
			break
		}

		// get BMP from pool
		bm := bmpPool.Get().(*bmp.Bmp)
		defer bmpPool.Put(bm)
		bm.Reset()

		// marshal BGP into BMP
		err = bm.FromMsg(m, eio.P.Caps)
		if err != nil {
			break
		}

		// marshal BMP
		err = bm.Marshal()
		if err != nil {
			break
		}

		// wrap in OpenBMP if needed
		if eio.opt_obmp {
			// get OpenBMP from pool
			om := obmpPool.Get().(*bmp.OpenBmp)
			defer obmpPool.Put(om)
			om.Reset()

			// populate OpenBMP from BMP (references bm.Bytes() in om.Data)
			err = om.FromBmp(bm, m)
			if err != nil {
				break
			}

			// marshal OpenBMP
			err = om.Marshal()
			if err != nil {
				break
			}
			_, err = om.WriteTo(bb)
		} else {
			// NB: a BMP session starts with Initiation, and needs a Peer Up per peer (RFC 7854);
			// in separate buffers, as message-based transports read one BMP message per buffer
			eio.bmpw_mu.Lock()
			defer eio.bmpw_mu.Unlock() // NB: until bb is sent below
			hdr := eio.bmpw.Prepend(nil, bm, m, eio.P.Caps)
			for len(hdr) >= bmp.HEADLEN { // NB: one BMP message per buffer
				l := int(binary.BigEndian.Uint32(hdr[1:5]))
				hb := eio.Pool.Get()
				hb.Write(hdr[:l])
				if !util.Send(eio.Output, hb) {
					eio.Pool.Put(hb)
				}
				hdr = hdr[l:]
			}
			_, err = bm.WriteTo(bb)
		}

	default:
		bb.Write(m.GetJSON()) // NB: no error possible
	}
	if err != nil {
		eio.Warn().Err(err).Msg("extio write error")
		eio.Pool.Put(bb)
		return keep
	}

	// try writing, don't panic on channel closed [1]
	if !util.Send(eio.Output, bb) {
		eio.Pool.Put(bb)
		pipe.UseContext(m).Callback.Blackhole()
		return keep
	}

	return keep
}

// WriteStream rewrites eio.Output to w.
// NB: writes are buffered and flushed when eio.Output is empty, saving a syscall per message
func (eio *Extio) WriteStream(w io.Writer) error {
	bw := bufio.NewWriterSize(w, 64*1024)
	for bb := range eio.Output {
		_, err := bw.Write(bb.B)
		eio.Pool.Put(bb)
		if err == nil && len(eio.Output) == 0 {
			err = bw.Flush()
		}
		if err != nil {
			eio.OutputClose()
			return err
		}
	}
	return bw.Flush()
}

// Put puts a byte buffer back to pool
func (eio *Extio) Put(bb *bytebufferpool.ByteBuffer) {
	if bb != nil {
		eio.Pool.Put(bb)
	}
}

// OutputClose closes eio.Output, stopping the flow from bgpipe to the process
func (eio *Extio) OutputClose() error {
	if eio.Callback != nil {
		eio.Callback.Blackhole()
	}
	util.Close(eio.Output)
	return nil
}

// InputClose closes all stage inputs, stopping the flow from the process to bgpipe
func (eio *Extio) InputClose() error {
	eio.drop_input.Store(true)
	eio.InputL.Close()
	eio.InputR.Close()
	return nil
}
