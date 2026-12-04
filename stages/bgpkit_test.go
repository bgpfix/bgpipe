package stages

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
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

func TestBgpkitRange(t *testing.T) {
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
		t0, t1, err := bgpkitRange(tc.start, tc.end, tc.dur, now)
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
		{"bad", "", "1h"},
	} {
		_, _, err := bgpkitRange(tc[0], tc[1], tc[2], now)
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
			fmt.Fprintf(w, `{"collector_id":"rrc00","data_type":"updates","url":"http://x/%d.gz","rough_size":1}`, i)
		}
		fmt.Fprint(w, `],"error":null}`)
	}))
	defer srv.Close()

	s := &Bgpkit{
		Read:   &Read{StageBase: &core.StageBase{Ctx: t.Context(), B: &core.Bgpipe{}}},
		broker: srv.URL + "/v3/broker",
		query:  url.Values{"collector_id": {"rrc00"}},
	}
	items, err := s.search()
	require.NoError(t, err)
	require.Len(t, items, total)
	require.Equal(t, "http://x/2499.gz", items[total-1].URL)
	require.Len(t, queries, 3)
	require.Equal(t, "rrc00", queries[2].Get("collector_id"))
	require.Equal(t, "3", queries[2].Get("page"))

	// broker errors are reported
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"success":false,"error":{"message":"page_size too big"}}`)
	})
	_, err = s.search()
	require.ErrorContains(t, err, "page_size too big")
}
