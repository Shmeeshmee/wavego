package check

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
)

const capLine8G = "wavego check: no memory cap of its own, so the session's cap of 8G holds and would end the session; " +
	"give the command a larger cap of its own with --mem 12G\n"

// TestGroupLimit: the smallest memory.max of the group and the groups above it counts; max, a missing file and
// anything unreadable give no limit.
func TestGroupLimit(t *testing.T) {
	const own = "0::/a/b/c.scope\n"
	denied := errors.New("denied")
	for _, c := range []struct {
		name   string
		cgroup string
		files  map[string]string // memory.max by group; "denied" fails to read, a missing one does not exist
		want   int64
	}{
		{"own group", own, map[string]string{"/a/b/c.scope": "8589934592\n", "/a/b": "max\n", "/a": "max\n"}, 8 << 30},
		{"smaller above", own, map[string]string{"/a/b/c.scope": "8589934592\n", "/a/b": "max\n", "/a": "4294967296\n"}, 4 << 30},
		{"smaller below", own, map[string]string{"/a/b/c.scope": "1073741824\n", "/a": "4294967296\n"}, 1 << 30},
		{"only above", own, map[string]string{"/a/b/c.scope": "max\n", "/a/b": "2147483648\n"}, 2 << 30},
		{"all max", own, map[string]string{"/a/b/c.scope": "max\n", "/a/b": "max\n", "/a": "max\n"}, 0},
		{"no files", own, nil, 0},
		{"root group", "0::/\n", nil, 0},
		{"limit on the namespace root", "0::/\n", map[string]string{"/": "1073741824\n"}, 1 << 30},
		{"hybrid", "4:memory:/x\n0::/a\n", map[string]string{"/a": "1073741824\n", "/x": "1\n"}, 1 << 30},
		{"cgroup v1", "4:memory:/a\n", map[string]string{"/a": "1073741824\n"}, 0},
		{"no cgroup file", "", nil, 0},
		{"unreadable", own, map[string]string{"/a/b/c.scope": "denied"}, 0},
		{"unreadable above", own, map[string]string{"/a/b/c.scope": "8589934592\n", "/a": "denied"}, 0},
		{"bad text", own, map[string]string{"/a/b/c.scope": "lots\n"}, 0},
	} {
		got := groupLimit(func(name string) (string, error) {
			if name == "/proc/self/cgroup" {
				if c.cgroup == "" {
					return "", fs.ErrNotExist
				}
				return c.cgroup, nil
			}
			group := strings.TrimSuffix(strings.TrimPrefix(name, "/sys/fs/cgroup"), "/memory.max")
			if group == "" {
				group = "/"
			}
			text, ok := c.files[group]
			switch {
			case !ok:
				return "", fs.ErrNotExist
			case text == "denied":
				return "", denied
			}
			return text, nil
		})
		if got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// TestSessionCapLine: the second size is one and a half times the first, rounded up to a whole gigabyte.
func TestSessionCapLine(t *testing.T) {
	if got := sessionCapLine(8<<30) + "\n"; got != capLine8G {
		t.Errorf("line %q", got)
	}
	for _, c := range []struct {
		limit        int64
		first, other string
	}{
		{512 << 20, "cap of 512M ", "--mem 1G"},
		{3 << 30, "cap of 3G ", "--mem 5G"},
		{9 << 30, "cap of 9G ", "--mem 14G"},
		{1536 << 20, "cap of 1.5G ", "--mem 3G"},
	} {
		if got := sessionCapLine(c.limit); !strings.Contains(got, c.first) || !strings.HasSuffix(got, c.other) {
			t.Errorf("%d: %q", c.limit, got)
		}
	}
}

// TestSessionCapIsSaid: a check that ends up without a cap of its own in a limited group prints the line first;
// its exit status and its log stay as they are. With a cap of its own, or outside a limited group, nothing is
// printed.
func TestSessionCapIsSaid(t *testing.T) {
	inDir(t)
	const warning = "wavego check: warning: no memory cap (no user manager); the check runs uncapped\n"
	for _, c := range []struct {
		name    string
		mem     int64
		scopes  bool
		limit   int64
		said    bool
		wantLog string
	}{
		{"no cap", 0, true, 8 << 30, true, "ran\n"},
		{"no scope", 4 << 30, false, 8 << 30, true, warning + "ran\n"},
		{"own cap", 4 << 30, true, 8 << 30, false, "ran\n"},
		{"no cap, no limit", 0, true, 0, false, "ran\n"},
		{"no scope, no limit", 4 << 30, false, 0, false, warning + "ran\n"},
	} {
		fakeScopes(t, c.scopes, "no user manager", "")
		exit, out, d, log := runCheck(t, Options{Name: "t", Argv: []string{"sh", "-c", "echo ran; exit 3"}, Mem: c.mem, Tail: -1,
			SessionCap: func() int64 { return c.limit }})
		if exit != 3 || d.Exit != 3 || log != c.wantLog {
			t.Errorf("%s: exit %d event %+v log %q, want log %q", c.name, exit, d, log, c.wantLog)
		}
		rest, said := strings.CutPrefix(out, capLine8G)
		if said != c.said || !strings.HasPrefix(rest, "FAIL t (exit 3, ") {
			t.Errorf("%s: output %q, want the line %v", c.name, out, c.said)
		}
	}
}
