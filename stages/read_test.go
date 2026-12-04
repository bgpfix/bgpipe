package stages

import (
	"os"
	"path/filepath"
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
