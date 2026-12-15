package stages

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bgpfix/bgpfix/msg"
	"github.com/bgpfix/bgpipe/core"
)

// Bgpkit streams public MRT archives (RIPE RIS, RouteViews) for a time range,
// found with the BGPKIT Broker (as bgpkit) or the BGPStream Broker (as bgpstream)
type Bgpkit struct {
	*Read

	name   string                       // broker name, for messages
	search func() ([]brokerFile, error) // queries the broker API at s.api

	api        string       // broker API URL
	allowHTTP  bool         // keep plain http URLs as they are, instead of upgrading to https
	start      time.Time    // time range start
	end        time.Time    // time range end, excluded
	collectors []string     // broker collector ids, or all
	project    string       // ris, rv, or both
	dumpType   string       // updates, rib, or rib-updates
	files      []brokerFile // files to read, in order
	file       *brokerFile  // current file
	notime     bool         // --no-time, applied in check()
	notags     bool         // --no-tags, applied in check()
}

// brokerFile is one MRT archive file found with a broker
type brokerFile struct {
	URL       string
	Collector string    // eg. rrc00 or route-views.linx
	Rib       bool      // RIB dump? (else update dump)
	Start     time.Time // RIB dump time, or update dump period start
	End       time.Time // update dump period end
	Size      int64     // rough size, or 0 if not known
}

func NewBgpkit(parent *core.StageBase) core.Stage {
	s := &Bgpkit{Read: NewRead(parent).(*Read)}

	o := &s.Options
	o.Args = nil
	api := "https://api.bgpkit.com/v3/broker"
	if s.Cmd == "bgpstream" {
		s.name, s.search = "BGPStream Broker", s.searchBgpstream
		o.Descr = "stream RIPE RIS and RouteViews archives for a time range, via BGPStream"
		api = "https://broker.bgpstream.caida.org/v2"
	} else {
		s.name, s.search = "BGPKIT Broker", s.searchBgpkit
		o.Descr = "stream RIPE RIS and RouteViews archives for a time range, via BGPKIT"
	}

	// NB: names follow monocle search, where they mean the same
	f := o.Flags
	f.StringP("start-ts", "t", "", "start time: RFC3339, YYYY-MM-DD, or UNIX timestamp")
	f.StringP("end-ts", "T", "", "end time, excluded (default: start + duration, or now)")
	f.StringP("duration", "d", "", "time range duration, eg. 30m, 2h, or 1d")
	f.StringSliceP("collector", "c", nil, "collector(s), eg. rrc00,linx,route-views2 (default: all)")
	f.StringP("project", "P", "", "ris (RIPE RIS) or rv (RouteViews) (default: both)")
	f.StringP("dump-type", "D", "updates", "updates (changes), rib (table snapshots), or rib-updates (both)")
	f.String("broker", api, s.name+" API URL")
	f.Bool("allow-http", false, "allow plain HTTP, instead of upgrading all http URLs to https")
	f.Bool("dry-run", false, "print the files to stream, and quit")

	// NB: all archive files are compressed MRT, named after their compression
	f.MarkHidden("format")
	f.MarkHidden("decompress")

	// NB: only UPDATEs by default, see Attach()
	ft := f.Lookup("type")
	ft.Usage = "read only messages of given type(s), or all"
	ft.DefValue = "[UPDATE]"

	s.onPath = s.nextFile
	s.onMsg = s.check
	s.skipBad = true // NB: one missing archive file should not stop a long stream
	return s
}

func (s *Bgpkit) Attach() error {
	k := s.K

	// time range
	var err error
	s.start, s.end, err = brokerRange(k.String("start-ts"), k.String("end-ts"), k.String("duration"), time.Now())
	if err != nil {
		return err
	}

	// NB: tags use rv-live names (eg. linx), the brokers have route-views.linx; they ignore unknown ids
	s.collectors = nil
	for _, c := range k.Strings("collector") {
		s.collectors = append(s.collectors, c)
		if !strings.HasPrefix(c, "rrc") && !strings.HasPrefix(c, "route-views") {
			s.collectors = append(s.collectors, "route-views."+c)
		}
	}

	switch s.project = strings.ToLower(k.String("project")); s.project {
	case "", "ris", "rv":
	default:
		return fmt.Errorf("--project: invalid value '%s', must be ris or rv", s.project)
	}

	switch s.dumpType = strings.ToLower(k.String("dump-type")); s.dumpType {
	case "updates", "rib", "rib-updates":
	default:
		return fmt.Errorf("--dump-type: invalid value '%s', must be updates, rib, or rib-updates", s.dumpType)
	}

	s.allowHTTP = k.Bool("allow-http")
	s.api = strings.TrimSuffix(k.String("broker"), "/")
	if _, err := url.Parse(s.api); err != nil {
		return fmt.Errorf("--broker: %w", err)
	}
	s.api = s.upgrade(s.api)
	if s.allowHTTP && strings.HasPrefix(s.api, "http://") {
		s.Warn().Str("broker", s.api).Msg("--allow-http: talking to the broker over plain HTTP")
	}

	k.Set("format", "mrt")
	k.Set("decompress", "auto")

	// NB: the OPEN/KEEPALIVE/NOTIFY in archives belong to collector sessions, and would break a live one
	switch types := k.Strings("type"); {
	case len(types) == 0:
		k.Set("type", []string{"UPDATE"})
	case slices.ContainsFunc(types, func(t string) bool { return strings.EqualFold(t, "all") }):
		k.Set("type", []string{})
	}

	// NB: apply --no-time in check() after trimming to the time range;
	// keep --no-tags enabled in extio so the MRT parser skips tag construction
	s.notime, s.notags = k.Bool("no-time"), k.Bool("no-tags")
	k.Set("no-time", false)

	// NB: quit before the pipe starts, so nothing else happens; --explain wins, without the broker
	if k.Bool("dry-run") && !s.B.K.Bool("explain") {
		if err := s.find(); err != nil {
			return err
		}
		for _, f := range s.files {
			size, typ := "-", "updates"
			if f.Size > 0 {
				size = fmt.Sprintf("%.1fMB", float64(f.Size)/1e6)
			}
			if f.Rib {
				typ = "rib"
			}
			fmt.Printf("%s %-7s %-12s %8s %s\n", f.Start.Format(time.RFC3339), typ, f.Collector, size, f.URL)
		}
		return core.ErrQuit
	}

	return s.attach()
}

func (s *Bgpkit) Prepare() error {
	s.vet = s.checkBrokerURL // NB: redirects too
	return s.find()          // NB: Run opens the files
}

// find queries the broker, and sets s.files and s.paths to the files to read, in order
func (s *Bgpkit) find() error {
	found, err := s.search()
	if err != nil {
		return fmt.Errorf("%s: %w", s.name, err)
	}

	// NB: the same rules for all brokers: a RIB dump at the end, or an update dump that ends at the start, are out
	files := slices.DeleteFunc(found, func(f brokerFile) bool {
		return !f.Start.Before(s.end) || f.Rib && f.Start.Before(s.start) || !f.Rib && !f.End.After(s.start)
	})
	if len(files) == 0 {
		return fmt.Errorf("%s: no files found (check --collector and --project)", s.name)
	}

	// time order, RIB dumps first
	slices.SortStableFunc(files, func(a, b brokerFile) int {
		switch c := a.Start.Compare(b.Start); {
		case c != 0 || a.Rib == b.Rib:
			return c
		case a.Rib:
			return -1
		default:
			return 1
		}
	})

	var size int64
	var ribs, plain int
	s.files, s.paths = files, nil
	for i := range files {
		files[i].Collector = strings.TrimPrefix(files[i].Collector, "route-views.") // NB: as in rv-live
		f := &files[i]
		f.URL = s.upgrade(f.URL)
		if err := s.checkBrokerURL(f.URL); err != nil {
			return fmt.Errorf("%s: %w", s.name, err)
		}
		if strings.HasPrefix(f.URL, "http://") {
			plain++ // NB: only possible with --allow-http
		}
		s.paths = append(s.paths, f.URL)
		size += f.Size
		if f.Rib {
			ribs++
		}
	}
	if plain > 0 {
		s.Warn().Int("files", plain).Msg("--allow-http: downloading archive files over plain HTTP")
	}
	ev := s.Info().Int("files", len(files)).Int("ribs", ribs)
	if size > 0 {
		ev = ev.Str("size", fmt.Sprintf("%.1fMB", float64(size)/1e6))
	}
	ev.Msgf("found files for %s .. %s", s.start.Format(time.RFC3339), s.end.Format(time.RFC3339))
	if ribs == 0 && s.dumpType == "rib-updates" {
		s.Warn().Msg("no RIB dumps in the time range: RIPE RIS makes them every 8h (00:00, 08:00, 16:00 UTC), RouteViews every 2h")
	}
	return nil
}

const (
	defaultBgpkitAPI    = "https://api.bgpkit.com/v3/broker"
	defaultBgpstreamAPI = "https://broker.bgpstream.caida.org/v2"
)

// upgrade rewrites a plain http URL to https, unless --allow-http; other URLs are returned as they are.
// NB: the default port 80 is dropped, any other explicit port is kept as it is.
func (s *Bgpkit) upgrade(raw string) string {
	if s.allowHTTP {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "http") || u.Host == "" {
		return raw
	}
	u.Scheme = "https"
	if u.Port() == "80" {
		u.Host = u.Hostname()
		if strings.Contains(u.Host, ":") {
			u.Host = "[" + u.Host + "]" // NB: IPv6 literal
		}
	}
	return u.String()
}

// checkBrokerURL validates that a broker-returned file URL uses https (or http with --allow-http) with a host,
// preventing untrusted brokers from pointing Read at local files or stdin ("-").
// When using the official public brokers, it also restricts downloads to official
// RIPE RIS (*.ris.ripe.net) and RouteViews (*.routeviews.org) archive hostnames.
// NB: it is also used for redirects, which can not be upgraded: a redirect to plain HTTP is refused.
func (s *Bgpkit) checkBrokerURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && (u.Scheme != "http" || !s.allowHTTP)) || u.Host == "" {
		if err == nil && u.Scheme == "http" && u.Host != "" {
			return fmt.Errorf("plain HTTP URL %q refused, see --allow-http", raw)
		}
		return fmt.Errorf("invalid broker file URL %q", raw)
	}
	if s.api == defaultBgpkitAPI || s.api == defaultBgpstreamAPI {
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		if host != "ris.ripe.net" && !strings.HasSuffix(host, ".ris.ripe.net") &&
			host != "routeviews.org" && !strings.HasSuffix(host, ".routeviews.org") {
			return fmt.Errorf("disallowed archive host %q in broker URL %q", u.Hostname(), raw)
		}
	}
	return nil
}

// get fetches JSON from the broker API into v
func (s *Bgpkit) get(path string, v any) error {
	req, err := http.NewRequestWithContext(s.Ctx, "GET", s.api+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "bgpipe/"+s.B.Version)

	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// NB: both brokers report errors in the "error" field
	var res struct {
		Error any `json:"error"`
	}
	buf, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	switch {
	case err != nil:
		return err
	case json.Unmarshal(buf, &res) == nil && res.Error != nil:
		return fmt.Errorf("%s: %v", resp.Status, res.Error)
	case resp.StatusCode != 200:
		return errors.New(resp.Status)
	}
	return json.Unmarshal(buf, v)
}

// searchBgpkit queries the BGPKIT Broker search API
func (s *Bgpkit) searchBgpkit() ([]brokerFile, error) {
	q := url.Values{}
	q.Set("ts_start", s.start.Format(time.RFC3339Nano))
	q.Set("ts_end", s.end.Format(time.RFC3339Nano))
	if len(s.collectors) > 0 {
		q.Set("collector_id", strings.Join(s.collectors, ","))
	}
	switch s.project {
	case "ris":
		q.Set("project", "riperis")
	case "rv":
		q.Set("project", "routeviews")
	}
	if s.dumpType != "rib-updates" {
		q.Set("data_type", s.dumpType)
	}
	const pageSize = 1000 // NB: the max
	q.Set("page_size", strconv.Itoa(pageSize))

	var files []brokerFile
	for page := 1; ; page++ {
		q.Set("page", strconv.Itoa(page))
		var res struct {
			Data []struct {
				TsStart   string `json:"ts_start"`
				TsEnd     string `json:"ts_end"`
				Collector string `json:"collector_id"`
				DataType  string `json:"data_type"`
				URL       string `json:"url"`
				Size      int64  `json:"rough_size"`
			} `json:"data"`
		}
		if err := s.get("/search?"+q.Encode(), &res); err != nil {
			return nil, err
		}

		for _, d := range res.Data {
			t0, err0 := parseTime(d.TsStart)
			t1, err1 := parseTime(d.TsEnd)
			if err := errors.Join(err0, err1); err != nil {
				return nil, err
			}
			files = append(files, brokerFile{URL: d.URL, Collector: d.Collector, Rib: d.DataType == "rib", Start: t0, End: t1, Size: d.Size})
		}
		if len(res.Data) < pageSize {
			return files, nil // NB: the last page
		}
	}
}

// searchBgpstream queries the BGPStream Broker data API
func (s *Bgpkit) searchBgpstream() ([]brokerFile, error) {
	end := s.end.Add(time.Second - 1).Unix() // NB: round up
	q := url.Values{}
	q.Set("intervals[]", fmt.Sprintf("%d,%d", s.start.Unix(), end))
	q["collectors[]"] = s.collectors
	switch s.project {
	case "ris":
		q.Set("projects[]", "ris")
	case "rv":
		q.Set("projects[]", "routeviews")
	default:
		q["projects[]"] = []string{"ris", "routeviews"} // NB: not caida-bmp, which is Kafka
	}
	switch s.dumpType {
	case "updates":
		q.Set("types[]", "updates")
	case "rib":
		q.Set("types[]", "ribs")
	}

	// NB: the broker answers in time windows: ask for the next one until empty, as bgpreader does
	var files []brokerFile
	for last := int64(0); ; {
		var res struct {
			Data struct {
				Resources []struct {
					URL         string `json:"url"`
					Format      string `json:"format"`
					Transport   string `json:"transport"`
					Collector   string `json:"collector"`
					Type        string `json:"type"`
					InitialTime int64  `json:"initialTime"`
					Duration    int64  `json:"duration"`
				} `json:"resources"`
			} `json:"data"`
		}
		if err := s.get("/data?"+q.Encode(), &res); err != nil {
			return nil, err
		}

		next := last // the max end time of the files in this window
		for _, r := range res.Data.Resources {
			next = max(next, r.InitialTime+r.Duration)
			if r.Format != "mrt" || r.Transport != "file" {
				continue
			}
			t0 := time.Unix(r.InitialTime, 0).UTC()
			t1 := t0.Add(time.Duration(r.Duration) * time.Second)
			files = append(files, brokerFile{URL: r.URL, Collector: r.Collector, Rib: r.Type == "ribs", Start: t0, End: t1})
		}
		if next <= last || next >= end {
			return files, nil // NB: no more windows, or the next starts after the end
		}
		last = next
		q.Set("minInitialTime", strconv.FormatInt(next, 10))
	}
}

// nextFile is called before reading file i
func (s *Bgpkit) nextFile(i int) {
	s.file = &s.files[i]
}

// check trims update dumps to the time range, and tags the collector
func (s *Bgpkit) check(m *msg.Msg) bool {
	f := s.file
	if !f.Rib && (m.Time.Before(s.start) || !m.Time.Before(s.end)) {
		return false // NB: the end is excluded, so consecutive ranges don't overlap
	}
	if s.notime {
		m.Time = time.Now().UTC()
	}
	if !s.notags {
		m.Tags.Collector = f.Collector
	}
	return true
}

// brokerRange returns the time range for given start, end, and duration
func brokerRange(start, end, dur string, now time.Time) (t0, t1 time.Time, err error) {
	var d time.Duration
	if len(dur) > 0 {
		if days, ok := strings.CutSuffix(dur, "d"); ok {
			var n int
			n, err = strconv.Atoi(days)
			if n <= 0 || n > 100000 {
				d = 0
			} else {
				d = time.Duration(n) * 24 * time.Hour
			}
		} else {
			d, err = time.ParseDuration(dur)
		}
		if err != nil || d <= 0 {
			return t0, t1, fmt.Errorf("--duration: invalid value '%s'", dur)
		}
	}
	if len(start) > 0 {
		if t0, err = parseTime(start); err != nil {
			return t0, t1, fmt.Errorf("--start-ts: %w", err)
		}
	}
	if len(end) > 0 {
		if t1, err = parseTime(end); err != nil {
			return t0, t1, fmt.Errorf("--end-ts: %w", err)
		}
	}

	switch {
	case !t0.IsZero() && !t1.IsZero():
		if d > 0 {
			return t0, t1, errors.New("--duration: can't be used with both --start-ts and --end-ts")
		}
	case !t0.IsZero():
		if d > 0 {
			t1 = t0.Add(d)
		} else {
			t1 = now.UTC()
		}
	case !t1.IsZero():
		if d == 0 {
			return t0, t1, errors.New("--end-ts needs --start-ts or --duration")
		}
		t0 = t1.Add(-d)
	case d > 0:
		t1 = now.UTC()
		t0 = t1.Add(-d)
	default:
		return t0, t1, errors.New("need --start-ts or --duration")
	}

	if !t1.After(t0) {
		return t0, t1, fmt.Errorf("empty time range: %s .. %s", t0.Format(time.RFC3339), t1.Format(time.RFC3339))
	}
	return t0, t1, nil
}

// parseTime parses v as a UNIX timestamp, RFC3339, or a similar UTC date and time
func parseTime(v string) (time.Time, error) {
	if ts, err := strconv.ParseInt(v, 10, 64); err == nil && len(v) != 8 { // NB: not YYYYMMDD
		return time.Unix(ts, 0).UTC(), nil
	}
	for _, layout := range []string{
		time.RFC3339,
		"2006-01-02T15:04Z07:00",
		"2006-01-02T15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04:05",
		"2006-01-02 15:04",
		"2006-01-02",
		"20060102",
	} {
		if t, err := time.ParseInLocation(layout, v, time.UTC); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid time '%s'", v)
}
