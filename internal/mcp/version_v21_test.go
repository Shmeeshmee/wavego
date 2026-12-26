package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/buildinfo"
)

var mcpBuild = buildinfo.Info{Version: "v2.1.0", Revision: "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
	Time: time.Date(2026, 12, 9, 9, 50, 0, 0, time.UTC)}

// TestProjectsAnswersVersion: wave_projects gives wavego_version on every repository, and in the answer
// that no repository is allowed.
func TestProjectsAnswersVersion(t *testing.T) {
	e := setupWith(t, 0, func(d *Deps) { d.Build = mcpBuild })
	out, isErr := e.call(ToolProjects, nil)
	if isErr {
		t.Fatal(out)
	}
	var ps []map[string]any
	if err := json.Unmarshal([]byte(out), &ps); err != nil || len(ps) == 0 {
		t.Fatalf("%v: %s", err, out)
	}
	for _, p := range ps {
		if p["wavego_version"] != "v2.1.0 (a1b2c3d4e5f6, 2026-12-09 09:50 UTC)" {
			t.Fatalf("wavego_version of %v: %v", p["repo"], p["wavego_version"])
		}
	}
	empty := newServer(Deps{Store: e.st, Build: mcpBuild})
	got, _, err := empty.callText(context.Background(), ToolProjects, []byte(`{}`))
	if err != nil || !strings.Contains(got, "no repository is allowed") ||
		!strings.HasSuffix(got, "wavego_version: v2.1.0 (a1b2c3d4e5f6, 2026-12-09 09:50 UTC)") {
		t.Fatalf("empty: %q %v", got, err)
	}
}

// TestProjectsVersionDefaultsToRunningBinary: without a build given, the running binary's.
func TestProjectsVersionDefaultsToRunningBinary(t *testing.T) {
	e := setup(t, 0)
	out, _ := e.call(ToolProjects, nil)
	want, _ := json.Marshal(strings.TrimPrefix(buildinfo.Get().Line(), "wavego "))
	if !strings.Contains(out, `"wavego_version":`+string(want)) {
		t.Fatalf("projects: %s", out)
	}
}
