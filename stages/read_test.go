package stages

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// read passes only UPDATEs by default, everything with --type all
func TestReadTypes(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "in.json")
	data := `["R",1,"2026-01-01T00:00:00.000","KEEPALIVE",null,{}]
["R",2,"2026-01-01T00:00:01.000","UPDATE",{"reach":["192.0.2.0/24"],"attrs":{"ORIGIN":{"flags":"T","value":"IGP"},"ASPATH":{"flags":"T","value":[65001]},"NEXTHOP":{"flags":"T","value":"192.0.2.1"}}},{}]
`
	if err := os.WriteFile(in, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "UPDATE"},
		{[]string{"--type", "all"}, "KEEPALIVE,UPDATE"},
		{[]string{"--type", "ALL", "--skip", "UPDATE"}, "KEEPALIVE"},
		{[]string{"--type", "KEEPALIVE"}, "KEEPALIVE"},
	} {
		out := filepath.Join(dir, "out.json")
		os.Remove(out)
		args := append(append([]string{"--", "read"}, tc.args...), in, "--", "write", out)
		runBgpipe(t, args...)

		buf, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		var types []string
		for l := range strings.SplitSeq(strings.TrimSpace(string(buf)), "\n") {
			if f := strings.Split(l, `"`); len(f) > 5 {
				types = append(types, f[5])
			}
		}
		if got := strings.Join(types, ","); got != tc.want {
			t.Errorf("%v: got %s, want %s", tc.args, got, tc.want)
		}
	}
}

// mrtKeepalive returns a BGP4MP record with a KEEPALIVE, and given AF (1 = valid)
func mrtKeepalive(af byte) []byte {
	body := []byte{0xfd, 0xe9, 0xfd, 0xea, 0, 0, 0, af, 192, 0, 2, 1, 192, 0, 2, 2}
	body = append(body, bytes.Repeat([]byte{0xff}, 16)...)
	body = append(body, 0, 19, 4) // KEEPALIVE
	return append([]byte{0x69, 0, 0, 0, 0, 16, 0, 1, 0, 0, 0, byte(len(body))}, body...)
}

// read --pardon skips a bad MRT record, and reads the rest of the file
func TestReadMrtPardon(t *testing.T) {
	rec := mrtKeepalive
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in.mrt"), filepath.Join(dir, "out.json")
	if err := os.WriteFile(in, slices.Concat(rec(1), rec(7), rec(1)), 0644); err != nil {
		t.Fatal(err)
	}

	if err := tryBgpipe("--", "read", "--type", "all", in, "--", "write", out); err == nil {
		t.Error("want an error without --pardon")
	}
	runBgpipe(t, "--", "read", "--type", "all", "--pardon", in, "--", "write", out)
	buf, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(buf), "KEEPALIVE"); n != 2 {
		t.Errorf("got %d messages, want 2:\n%s", n, buf)
	}
}

// a truncated MRT record at the end of a file is an error, and never garbles the next file
func TestReadMrtTruncated(t *testing.T) {
	dir := t.TempDir()
	bad, good, out := filepath.Join(dir, "bad.mrt"), filepath.Join(dir, "good.mrt"), filepath.Join(dir, "out.json")
	rec := mrtKeepalive(1)
	if err := os.WriteFile(bad, slices.Concat(rec, rec[:20]), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(good, slices.Concat(rec, rec), 0644); err != nil {
		t.Fatal(err)
	}

	if err := tryBgpipe("--", "read", "--type", "all", bad, "--", "write", out); err == nil {
		t.Error("want an error without --pardon")
	}
	runBgpipe(t, "--", "read", "--type", "all", "--pardon", "-A", bad, good, "--", "write", out)
	buf, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(buf), "KEEPALIVE"); n != 3 {
		t.Errorf("got %d messages, want 3:\n%s", n, buf)
	}
}
