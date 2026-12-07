package stages

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bgpfix/bgpfix/msg"
	"github.com/bgpfix/bgpipe/core"
)

// Bgpkit streams public MRT archives (RIPE RIS, RouteViews) found with the BGPKIT Broker
type Bgpkit struct {
	*Read

	broker string       // broker API URL
	start  time.Time    // time range start
	end    time.Time    // time range end
	query  url.Values   // broker search query
	files  []brokerItem // files to read, in order
	file   *brokerItem  // current file
	notime bool         // --no-time, applied in check()
	notags bool         // --no-tags, applied in check()
}

// brokerItem is one MRT file in the BGPKIT Broker search results
type brokerItem struct {
	TsStart   string `json:"ts_start"`
	TsEnd     string `json:"ts_end"`
	Collector string `json:"collector_id"`
	DataType  string `json:"data_type"`
	URL       string `json:"url"`
	Size      int64  `json:"rough_size"`
}

func NewBgpkit(parent *core.StageBase) core.Stage {
	s := &Bgpkit{Read: NewRead(parent).(*Read)}

	o := &s.Options
	o.Descr = "stream historical RIPE RIS and RouteViews data for a time range"
	o.Args = nil

	// NB: names follow monocle search, where they mean the same
	f := o.Flags
	f.StringP("start-ts", "t", "", "start time: RFC3339, YYYY-MM-DD, or UNIX timestamp")
	f.StringP("end-ts", "T", "", "end time, excluded (default: start + duration, or now)")
	f.StringP("duration", "d", "", "time range duration, eg. 30m, 2h, or 1d")
	f.StringSliceP("collector", "c", nil, "collector(s), eg. rrc00,linx,route-views2 (default: all)")
	f.StringP("project", "P", "", "ris (RIPE RIS) or rv (RouteViews) (default: both)")
	f.StringP("dump-type", "D", "updates", "updates (changes), rib (table snapshots), or rib-updates (both)")
	f.String("broker", "https://api.bgpkit.com/v3/broker", "BGPKIT Broker API URL")

	// NB: all broker files are compressed MRT, named after their compression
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
	s.start, s.end, err = bgpkitRange(k.String("start-ts"), k.String("end-ts"), k.String("duration"), time.Now())
	if err != nil {
		return err
	}

	// broker query
	q := url.Values{}
	q.Set("ts_start", s.start.Format(time.RFC3339Nano))
	q.Set("ts_end", s.end.Format(time.RFC3339Nano))
	if v := k.Strings("collector"); len(v) > 0 {
		var ids []string
		for _, c := range v {
			ids = append(ids, c)
			// NB: tags use rv-live names (eg. linx), the broker has route-views.linx; it ignores unknown ids
			if !strings.HasPrefix(c, "rrc") && !strings.HasPrefix(c, "route-views") {
				ids = append(ids, "route-views."+c)
			}
		}
		q.Set("collector_id", strings.Join(ids, ","))
	}
	switch v := strings.ToLower(k.String("project")); v {
	case "":
	case "ris":
		q.Set("project", "riperis")
	case "rv":
		q.Set("project", "routeviews")
	default:
		return fmt.Errorf("--project: invalid value '%s', must be ris or rv", v)
	}
	switch v := strings.ToLower(k.String("dump-type")); v {
	case "updates", "rib":
		q.Set("data_type", v)
	case "rib-updates":
		// both, the broker puts RIBs first
	default:
		return fmt.Errorf("--dump-type: invalid value '%s', must be updates, rib, or rib-updates", v)
	}
	s.query = q

	s.broker = strings.TrimSuffix(k.String("broker"), "/")
	if _, err := url.Parse(s.broker); err != nil {
		return fmt.Errorf("--broker: %w", err)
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

	// NB: apply --no-time and --no-tags in check(), after trimming to the time range
	s.notime, s.notags = k.Bool("no-time"), k.Bool("no-tags")
	k.Set("no-time", false)
	k.Set("no-tags", false)

	return s.attach()
}

func (s *Bgpkit) Prepare() error {
	files, err := s.search()
	if err != nil {
		return fmt.Errorf("BGPKIT Broker: %w", err)
	} else if len(files) == 0 {
		q, _ := url.QueryUnescape(s.query.Encode())
		return fmt.Errorf("BGPKIT Broker: no files found for %s", q)
	}

	var size int64
	var ribs int
	s.files, s.paths = files, nil
	for _, f := range files {
		s.paths = append(s.paths, f.URL)
		size += f.Size
		if f.DataType == "rib" {
			ribs++
		}
	}
	s.Info().Int("files", len(files)).Int("ribs", ribs).Str("size", fmt.Sprintf("%.1fMB", float64(size)/1e6)).
		Msgf("streaming %s .. %s", s.start.Format(time.RFC3339), s.end.Format(time.RFC3339))
	if ribs == 0 && s.query.Get("data_type") == "" {
		s.Warn().Msg("no RIB dumps in the time range: RIPE RIS makes them every 8h (00:00, 08:00, 16:00 UTC), RouteViews every 2h")
	}

	return nil // NB: Run opens the files
}

// search queries the broker for all files matching s.query
func (s *Bgpkit) search() ([]brokerItem, error) {
	client := &http.Client{Timeout: 60 * time.Second}
	q := maps.Clone(s.query)
	q.Set("page_size", "1000") // NB: the max

	var items []brokerItem
	for page := 1; ; page++ {
		q.Set("page", strconv.Itoa(page))
		req, err := http.NewRequestWithContext(s.Ctx, "GET", s.broker+"/search?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "bgpipe/"+s.B.Version)

		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}

		var res struct {
			Total int          `json:"total"`
			Data  []brokerItem `json:"data"`
			Error any          `json:"error"`
		}
		err = json.NewDecoder(resp.Body).Decode(&res)
		resp.Body.Close()
		switch {
		case resp.StatusCode != 200:
			return nil, fmt.Errorf("%s: %v", resp.Status, res.Error)
		case err != nil:
			return nil, err
		case res.Error != nil:
			return nil, fmt.Errorf("%v", res.Error)
		}

		items = append(items, res.Data...)
		if len(res.Data) == 0 || len(items) >= res.Total {
			return items, nil
		}
	}
}

// nextFile is called before reading file i
func (s *Bgpkit) nextFile(i int) {
	s.file = &s.files[i]
}

// check trims update dumps to the time range, and tags the collector
func (s *Bgpkit) check(m *msg.Msg) bool {
	f := s.file
	if f.DataType == "updates" && (m.Time.Before(s.start) || !m.Time.Before(s.end)) {
		return false // NB: the end is excluded, so consecutive ranges don't overlap
	}
	if s.notime {
		m.Time = time.Now().UTC()
	}
	if s.notags {
		m.Tags.Reset()
	} else {
		m.Tags.Collector = strings.TrimPrefix(f.Collector, "route-views.") // NB: as in rv-live
	}
	return true
}

// bgpkitRange returns the time range for given start, end, and duration
func bgpkitRange(start, end, dur string, now time.Time) (t0, t1 time.Time, err error) {
	var d time.Duration
	if len(dur) > 0 {
		if days, ok := strings.CutSuffix(dur, "d"); ok {
			var n int
			n, err = strconv.Atoi(days)
			d = time.Duration(n) * 24 * time.Hour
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
		return t0, t1, errors.New("--end-ts must be after --start-ts")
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
