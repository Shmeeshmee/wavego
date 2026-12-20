package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/buildinfo"
)

func fakeBuild(t *testing.T, i buildinfo.Info) {
	t.Helper()
	old := buildInfo
	buildInfo = func() buildinfo.Info { return i }
	t.Cleanup(func() { buildInfo = old })
}

var cliBuild = buildinfo.Info{Version: "v2.1.0", Revision: "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
	Time: time.Date(2026, 12, 9, 9, 50, 0, 0, time.UTC), Dirty: true}

func TestVersionLine(t *testing.T) {
	fakeBuild(t, cliBuild)
	out, errOut, code := run(t, "version")
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if out != "wavego v2.1.0 (a1b2c3d4e5f6+dirty, 2026-12-09 09:50 UTC)\n" {
		t.Fatalf("version printed %q", out)
	}
	if _, _, code := run(t, "version", "extra"); code == 0 {
		t.Fatal("version took an argument")
	}
}

func TestVersionJSON(t *testing.T) {
	fakeBuild(t, cliBuild)
	out, _, code := run(t, "version", "--json")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := map[string]any{"version": "v2.1.0", "revision": cliBuild.Revision, "time": "2026-12-09T09:50:00Z",
		"dirty": true, "short": "v2.1.0 (a1b2c3d4e5f6+dirty)", "line": "wavego v2.1.0 (a1b2c3d4e5f6+dirty, 2026-12-09 09:50 UTC)"}
	if len(m) != len(want) {
		t.Errorf("fields %v, want %v", m, want)
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %v, want %v", k, m[k], v)
		}
	}
}

func TestVersionOfRealBinary(t *testing.T) {
	out, _, code := run(t, "version")
	if code != 0 || strings.TrimSpace(out) != buildinfo.Get().Line() {
		t.Fatalf("exit %d: %q", code, out)
	}
}
