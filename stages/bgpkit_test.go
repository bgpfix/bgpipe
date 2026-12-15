package stages

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bgpfix/bgpipe/core"
	"github.com/stretchr/testify/require"
)

func TestParseTime(t *testing.T) {
	want := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	for _, v := range []string{
		"2026-11-20T10:00:00Z",
		"2026-11-20T11:00:00+01:00",
		"2026-11-20T10:00Z",
		"2026-11-20T11:00+01:00",
		"2026-11-20T10:00:00",
		"2026-11-20T10:00",
		"2026-11-20 10:00:00",
		"2026-11-20 10:00",
		strconv.FormatInt(want.Unix(), 10),
	} {
		got, err := parseTime(v)
		require.NoError(t, err, v)
		require.Equal(t, want, got, v)
	}

	day := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	for _, v := range []string{"2026-11-20", "20261120"} {
		got, err := parseTime(v)
		require.NoError(t, err, v)
		require.Equal(t, day, got, v)
	}

	for _, v := range []string{"", "yesterday", "2026-13-01", "10:00"} {
		_, err := parseTime(v)
		require.Error(t, err, v)
	}
}

func TestBrokerRange(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	ts := func(h, m int) time.Time { return time.Date(2026, 11, 20, h, m, 0, 0, time.UTC) }

	for _, tc := range []struct {
		start, end, dur string
		t0, t1          time.Time
	}{
		{"2026-11-20T10:00", "2026-11-20T10:30", "", ts(10, 0), ts(10, 30)},
		{"2026-11-20T10:00", "", "15m", ts(10, 0), ts(10, 15)},
		{"2026-11-20T10:00", "", "", ts(10, 0), now},
		{"", "2026-11-20T10:00", "2h", ts(8, 0), ts(10, 0)},
		{"", "", "1h", ts(11, 0), now},
		{"", "", "1d", now.Add(-24 * time.Hour), now},
	} {
		t0, t1, err := brokerRange(tc.start, tc.end, tc.dur, now)
		require.NoError(t, err, tc)
		require.Equal(t, tc.t0, t0, tc)
		require.Equal(t, tc.t1, t1, tc)
	}

	for _, tc := range [][3]string{
		{"", "", ""},                       // nothing
		{"", "2026-11-20", ""},             // end only
		{"2026-11-20", "2026-11-21", "1h"}, // too much
		{"2026-11-21", "2026-11-20", ""},   // backwards
		{"2026-11-20", "2026-11-20", ""},   // empty
		{"2026-11-20", "", "-1h"},
		{"2026-11-20", "", "xd"},
		{"", "", "999999999d"},
		{"bad", "", "1h"},
	} {
		_, _, err := brokerRange(tc[0], tc[1], tc[2], now)
		require.Error(t, err, tc)
	}
}

func TestBgpkitSearch(t *testing.T) {
	const total = 2500
	var queries []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v3/broker/search", r.URL.Path)
		q := r.URL.Query()
		queries = append(queries, q)
		page, _ := strconv.Atoi(q.Get("page"))
		size, _ := strconv.Atoi(q.Get("page_size"))
		fmt.Fprintf(w, `{"total":%d,"data":[`, total)
		for i := (page - 1) * size; i < min(page*size, total); i++ {
			if i > (page-1)*size {
				fmt.Fprint(w, ",")
			}
			fmt.Fprintf(w, `{"ts_start":"2026-12-06T00:00:00","ts_end":"2026-12-06T00:05:00","collector_id":"rrc00","data_type":"updates","url":"http://x/%d.gz","rough_size":1}`, i)
		}
		fmt.Fprint(w, `],"error":null}`)
	}))
	defer srv.Close()

	s := testBgpkit(t, "bgpkit", srv.URL+"/v3/broker")
	s.collectors, s.project, s.dumpType = []string{"rrc00", "route-views.linx"}, "rv", "rib"
	files, err := s.search()
	require.NoError(t, err)
	require.Len(t, files, total)
	require.Equal(t, brokerFile{URL: "http://x/2499.gz", Collector: "rrc00", Start: time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC),
		End: time.Date(2026, 12, 6, 0, 5, 0, 0, time.UTC), Size: 1}, files[total-1])
	require.Len(t, queries, 3)
	q := queries[2]
	require.Equal(t, "rrc00,route-views.linx", q.Get("collector_id"))
	require.Equal(t, "routeviews", q.Get("project"))
	require.Equal(t, "rib", q.Get("data_type"))
	require.Equal(t, "3", q.Get("page"))

	// broker errors are reported
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"success":false,"error":{"message":"page_size too big"}}`)
	})
	_, err = s.search()
	require.ErrorContains(t, err, "page_size too big")
}

// the BGPStream broker answers in time windows
func TestBgpstreamSearch(t *testing.T) {
	var queries []url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v2/data", r.URL.Path)
		q := r.URL.Query()
		queries = append(queries, q)
		fmt.Fprint(w, `{"error":null,"data":{"resources":[`)
		switch q.Get("minInitialTime") {
		case "":
			fmt.Fprint(w, `{"url":"http://x/1.gz","format":"mrt","transport":"file","collector":"rrc00","type":"ribs","initialTime":1000,"duration":120},`+
				`{"url":"http://x/2.gz","format":"mrt","transport":"file","collector":"rrc00","type":"updates","initialTime":1000,"duration":300}`)
		case "1300":
			fmt.Fprint(w, `{"url":"kafka://x","format":"bmp","transport":"kafka","collector":"x","type":"updates","initialTime":1300,"duration":300},`+
				`{"url":"http://x/3.gz","format":"mrt","transport":"file","collector":"rrc00","type":"updates","initialTime":1300,"duration":300}`)
		}
		fmt.Fprint(w, `]}}`)
	}))
	defer srv.Close()

	s := testBgpkit(t, "bgpstream", srv.URL+"/v2")
	s.start, s.end = time.Unix(1000, 0), time.Unix(5000, 500)
	s.collectors, s.dumpType = []string{"rrc00", "linx", "route-views.linx"}, "updates"
	files, err := s.search()
	require.NoError(t, err)
	require.Len(t, files, 3)
	require.True(t, files[0].Rib)
	require.Equal(t, time.Unix(1600, 0).UTC(), files[2].End)
	require.Len(t, queries, 3)
	q := queries[0]
	require.Equal(t, "1000,5001", q.Get("intervals[]"))
	require.Equal(t, []string{"rrc00", "linx", "route-views.linx"}, q["collectors[]"])
	require.Equal(t, []string{"ris", "routeviews"}, q["projects[]"])
	require.Equal(t, "updates", q.Get("types[]"))
	require.Equal(t, "1600", queries[2].Get("minInitialTime"))

	// broker errors are reported
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"error":"Invalid Interval String: x","data":null}`)
	})
	_, err = s.search()
	require.ErrorContains(t, err, "Invalid Interval String")
}

// the time range includes its start, but not its end; RIB dumps come first
func TestBrokerFiles(t *testing.T) {
	s := testBgpkit(t, "bgpstream", "")
	ts := func(h, m int) time.Time { return time.Date(2026, 12, 6, h, m, 0, 0, time.UTC) }
	s.start, s.end = ts(8, 0), ts(10, 0)
	s.search = func() ([]brokerFile, error) {
		return []brokerFile{
			{URL: "http://x/upd-0745", Start: ts(7, 45), End: ts(8, 0)},             // ends at the start: out
			{URL: "http://x/upd-0755", Start: ts(7, 55), End: ts(8, 0)},             // ends at the start: out
			{URL: "http://x/upd-0750", Start: ts(7, 50), End: ts(8, 5)},             // overlaps the start: in
			{URL: "http://x/upd-0800", Start: ts(8, 0), End: ts(8, 15)},             // in
			{URL: "http://x/rib-0800", Start: ts(8, 0), End: ts(8, 2), Rib: true},   // in, first at 08:00
			{URL: "http://x/rib-0600", Start: ts(6, 0), End: ts(6, 2), Rib: true},   // before the start: out
			{URL: "http://x/upd-0955", Start: ts(9, 55), End: ts(10, 0)},            // in
			{URL: "http://x/upd-1000", Start: ts(10, 0), End: ts(10, 5)},            // at the end: out
			{URL: "http://x/rib-1000", Start: ts(10, 0), End: ts(10, 2), Rib: true}, // at the end: out
		}, nil
	}
	require.NoError(t, s.Prepare())
	require.Equal(t, []string{"http://x/upd-0750", "http://x/rib-0800", "http://x/upd-0800", "http://x/upd-0955"}, s.paths)

	s.search = func() ([]brokerFile, error) { return nil, nil }
	require.ErrorContains(t, s.Prepare(), "no files found")
}

// testBgpkit returns a new bgpkit or bgpstream stage for testing search()
func testBgpkit(t *testing.T, cmd, api string) *Bgpkit {
	s := core.NewBgpipe("test", Repo).NewStage(cmd).Stage.(*Bgpkit)
	s.api = api
	s.allowHTTP = true // NB: test servers are plain HTTP; see TestBgpkitHTTPS
	s.start, s.end = time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	return s
}

// a broken download mid-RIB keeps the routes read so far, and the stream goes on
func TestBgpkitBrokenRib(t *testing.T) {
	mrt := func(sub byte, body []byte) []byte {
		return append([]byte{0x69, 0, 0, 0, 0, 13, 0, sub, 0, 0, 0, byte(len(body))}, body...)
	}
	peers := []byte{10, 0, 0, 1, 0, 0, 0, 1, 2, 10, 0, 0, 2, 192, 0, 2, 2, 0, 0, 0xfd, 0xe9}
	attrs := []byte{0x40, 1, 1, 0, 0x40, 2, 6, 2, 1, 0, 0, 0xfd, 0xe9, 0x40, 3, 4, 192, 0, 2, 2}
	rib := func(seq, pfx byte) []byte {
		b := []byte{0, 0, 0, seq, 8, pfx, 0, 1, 0, 0, 0x69, 0, 0, 0, 0, byte(len(attrs))}
		return mrt(2, append(b, attrs...)) // RIB_IPV4_UNICAST
	}
	gz := func(data []byte) []byte {
		var b bytes.Buffer
		zw := gzip.NewWriter(&b)
		zw.Write(data)
		zw.Close()
		return b.Bytes()
	}
	broken := gz(slices.Concat(mrt(1, peers), rib(0, 10), rib(1, 11)))
	broken = broken[:len(broken)-4] // NB: cut the gzip trailer: all data, then an error
	good := gz(slices.Concat(mrt(1, peers), rib(0, 12)))

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v3/broker/search":
			fmt.Fprintf(w, `{"total":2,"data":[{"ts_start":"2025-10-27T08:00:00","ts_end":"2025-10-27T08:00:00","collector_id":"rrc00","data_type":"rib","url":"%s/1.gz"},`+
				`{"ts_start":"2025-10-27T16:00:00","ts_end":"2025-10-27T16:00:00","collector_id":"rrc00","data_type":"rib","url":"%s/2.gz"}]}`, srv.URL, srv.URL)
		case "/1.gz":
			w.Write(broken)
		case "/2.gz":
			w.Write(good)
		}
	}))
	defer srv.Close()

	out := filepath.Join(t.TempDir(), "out.json")
	runBgpipe(t, "--", "bgpkit", "--allow-http", "--broker", srv.URL+"/v3/broker", "-D", "rib", "-t", "2025-10-27", "-d", "1d", "--", "write", out)
	buf, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"reach":["10.0.0.0/8","11.0.0.0/8"]`, `"reach":["12.0.0.0/8"]`} {
		if !strings.Contains(string(buf), want) {
			t.Errorf("no %s in %s", want, buf)
		}
	}
}

// bgpkit passes only UPDATEs by default, everything with --type all
func TestBgpkitTypes(t *testing.T) {
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	zw.Write(slices.Concat(mrtKeepalive(1), mrtKeepalive(1))) // NB: at 2025-10-27T23:28Z
	zw.Close()

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v3/broker/search":
			fmt.Fprintf(w, `{"total":1,"data":[{"ts_start":"2025-10-27T23:25:00","ts_end":"2025-10-27T23:30:00","collector_id":"rrc00","data_type":"updates","url":"%s/1.gz"}]}`, srv.URL)
		case "/1.gz":
			w.Write(b.Bytes())
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	for _, tc := range []struct {
		args []string
		want int
	}{
		{nil, 0},
		{[]string{"--type", "all"}, 2},
		{[]string{"--type", "KEEPALIVE"}, 2},
	} {
		out := filepath.Join(dir, "out.json")
		os.Remove(out)
		args := append([]string{"--", "bgpkit", "--allow-http", "--broker", srv.URL + "/v3/broker", "-t", "2025-10-27", "-d", "1d"}, tc.args...)
		runBgpipe(t, append(args, "--", "write", "--format", "json", out)...)
		buf, _ := os.ReadFile(out)
		if n := strings.Count(string(buf), "KEEPALIVE"); n != tc.want {
			t.Errorf("%v: got %d KEEPALIVEs, want %d", tc.args, n, tc.want)
		}
	}
}

// --dry-run prints the files, and quits before reading any
func TestBgpkitDryRun(t *testing.T) {
	var fetched, searched bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		searched = true
		if r.URL.Path != "/v3/broker/search" {
			fetched = true
			return
		}
		fmt.Fprintf(w, `{"total":2,"data":[`+
			`{"ts_start":"2025-10-27T08:05:00","ts_end":"2025-10-27T08:20:00","collector_id":"route-views.linx","data_type":"updates","url":"%s/2.bz2"},`+
			`{"ts_start":"2025-10-27T08:00:00","ts_end":"2025-10-27T08:00:00","collector_id":"rrc00","data_type":"rib","url":"%s/1.gz","rough_size":1500000}]}`, srv.URL, srv.URL)
	}))
	defer srv.Close()

	out, err := os.CreateTemp(t.TempDir(), "stdout")
	require.NoError(t, err)
	stdout := os.Stdout
	os.Stdout = out
	err = tryBgpipe("--", "bgpkit", "--allow-http", "--broker", srv.URL+"/v3/broker", "-t", "2025-10-27", "-d", "1d", "--dry-run", "--", "write", filepath.Join(t.TempDir(), "x.json"))
	os.Stdout = stdout
	require.NoError(t, err)
	require.False(t, fetched)

	buf, err := os.ReadFile(out.Name())
	require.NoError(t, err)
	require.Equal(t, "2025-10-27T08:00:00Z rib     rrc00           1.5MB "+srv.URL+"/1.gz\n"+
		"2025-10-27T08:05:00Z updates linx                - "+srv.URL+"/2.bz2\n", string(buf))

	// --explain wins, with no broker query
	searched = false
	os.Stdout = out
	err = tryBgpipe("-n", "--", "bgpkit", "--allow-http", "--broker", srv.URL+"/v3/broker", "-d", "1d", "--dry-run")
	os.Stdout = stdout
	require.NoError(t, err)
	require.False(t, searched)
}

func TestBgpkitRejectsNonHTTPURL(t *testing.T) {
	for _, bad := range []string{"/etc/passwd", "-", "file:///etc/passwd", "http://"} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"total":1,"data":[{"ts_start":"2026-12-06T00:00:00","ts_end":"2026-12-06T00:05:00","collector_id":"rrc00","data_type":"updates","url":%q}],"error":null}`, bad)
		}))
		s := testBgpkit(t, "bgpkit", srv.URL+"/v3/broker")
		err := s.find()
		srv.Close()
		require.Error(t, err, "bad URL %q should be rejected", bad)
	}

	// official public brokers restrict downloads to official RIPE RIS / RouteViews hosts
	pub := testBgpkit(t, "bgpkit", defaultBgpkitAPI)
	pub.allowHTTP = false
	require.NoError(t, pub.checkBrokerURL("https://data.ris.ripe.net/rrc00/2026.12/updates.gz"))
	require.Error(t, pub.checkBrokerURL("http://archive.routeviews.org/bgpdata/2026.12/UPDATES/updates.bz2"))
	pub.allowHTTP = true
	require.NoError(t, pub.checkBrokerURL("http://archive.routeviews.org/bgpdata/2026.12/UPDATES/updates.bz2"))
	require.Error(t, pub.checkBrokerURL("http://169.254.169.254/latest/meta-data/"))
	require.Error(t, pub.checkBrokerURL("https://evil.example.com/updates.gz"))
}

// --no-tags drops both MRT peer tags and COLLECTOR
func TestBgpkitNoTags(t *testing.T) {
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	zw.Write(mrtKeepalive(1)) // NB: at 2025-10-27T23:28Z, PeerAS=65001
	zw.Close()

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v3/broker/search":
			fmt.Fprintf(w, `{"total":1,"data":[{"ts_start":"2025-10-27T23:25:00","ts_end":"2025-10-27T23:30:00","collector_id":"rrc00","data_type":"updates","url":"%s/1.gz"}]}`, srv.URL)
		case "/1.gz":
			w.Write(b.Bytes())
		}
	}))
	defer srv.Close()

	out := filepath.Join(t.TempDir(), "out.json")
	runBgpipe(t, "--", "bgpkit", "--allow-http", "--broker", srv.URL+"/v3/broker", "-t", "2025-10-27", "-d", "1d", "--type", "all", "--no-tags", "--", "write", out)
	buf, err := os.ReadFile(out)
	require.NoError(t, err)
	line := strings.TrimSpace(string(buf))
	require.Contains(t, line, "KEEPALIVE")
	require.True(t, strings.HasSuffix(line, ",{}]"), "got %s", line)
}

// plain http is upgraded to https, unless --allow-http
func TestBgpkitHTTPS(t *testing.T) {
	s := testBgpkit(t, "bgpkit", "")
	s.allowHTTP = false
	for in, want := range map[string]string{
		"http://archive.routeviews.org/a/b.bz2": "https://archive.routeviews.org/a/b.bz2",
		"HTTP://data.ris.ripe.net:80/a.gz?x=1":  "https://data.ris.ripe.net/a.gz?x=1",
		"http://[2001:db8::1]:80/a.gz":          "https://[2001:db8::1]/a.gz",
		"http://broker.local:8080/v3/broker":    "https://broker.local:8080/v3/broker",
		"https://data.ris.ripe.net/a.gz":        "https://data.ris.ripe.net/a.gz",
		"/etc/passwd":                           "/etc/passwd", // NB: not touched, but rejected by checkBrokerURL
		"-":                                     "-",
	} {
		require.Equal(t, want, s.upgrade(in), in)
	}

	// no plain http without the flag, in particular on a redirect
	require.NoError(t, s.checkBrokerURL("https://example.com/a.gz"))
	require.Error(t, s.checkBrokerURL("http://example.com/a.gz"))
	s.allowHTTP = true
	require.Equal(t, "http://archive.routeviews.org/a.bz2", s.upgrade("http://archive.routeviews.org/a.bz2"))
	require.NoError(t, s.checkBrokerURL("http://example.com/a.gz"))

	// file URLs from the broker are upgraded: the plain http test server is not reached over https
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"total":1,"data":[{"ts_start":"2026-12-06T00:00:00","ts_end":"2026-12-06T00:05:00","collector_id":"rrc00","data_type":"updates","url":"http://archive.routeviews.org/x/updates.gz"}]}`)
	}))
	defer srv.Close()
	s = testBgpkit(t, "bgpkit", srv.URL+"/v3/broker")
	require.NoError(t, s.find())
	require.Equal(t, "http://archive.routeviews.org/x/updates.gz", s.paths[0]) // --allow-http

	s = testBgpkit(t, "bgpkit", srv.URL+"/v3/broker")
	s.allowHTTP = false
	require.NoError(t, s.find())
	require.Equal(t, "https://archive.routeviews.org/x/updates.gz", s.paths[0])
}

// an http --broker is upgraded to https, and never silently falls back to plain http
func TestBgpkitBrokerUpgrade(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		fmt.Fprint(w, `{"total":0,"data":[]}`)
	}))
	defer srv.Close()

	err := tryBgpipe("--", "bgpkit", "--broker", srv.URL+"/v3/broker", "-t", "2025-10-27", "-d", "1d", "--dry-run")
	require.Error(t, err) // NB: the plain http test server can not talk https
	require.Equal(t, 0, hits)
}
