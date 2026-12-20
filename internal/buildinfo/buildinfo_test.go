package buildinfo

import (
	"runtime/debug"
	"testing"
	"time"
)

func build(version string, settings ...string) *debug.BuildInfo {
	bi := &debug.BuildInfo{Main: debug.Module{Path: "wavego", Version: version}}
	for i := 0; i+1 < len(settings); i += 2 {
		bi.Settings = append(bi.Settings, debug.BuildSetting{Key: settings[i], Value: settings[i+1]})
	}
	return bi
}

const rev = "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678"

func TestGetOnTestBinary(t *testing.T) {
	i := Get()
	if i.Version == "" {
		t.Fatal("empty version")
	}
	if i.Revision == "" && i.Version != Dev {
		t.Fatalf("no revision and version %q, want %q", i.Version, Dev)
	}
	if i.Short() == "" || i.Line() == "" {
		t.Fatalf("empty Short %q or Line %q", i.Short(), i.Line())
	}
}

func TestGetWithoutBuildInfo(t *testing.T) {
	old := readBuildInfo
	t.Cleanup(func() { readBuildInfo = old })
	readBuildInfo = func() (*debug.BuildInfo, bool) { return nil, false }
	if got := Get(); got != (Info{Version: Dev}) {
		t.Fatalf("got %+v", got)
	}
}

func TestFromBuild(t *testing.T) {
	when := time.Date(2026, 12, 9, 9, 50, 49, 0, time.UTC)
	cases := []struct {
		name        string
		bi          *debug.BuildInfo
		want        Info
		short, line string
	}{
		{"clean release", build("v2.1.0", "vcs", "git", "vcs.revision", rev, "vcs.time", "2026-12-09T09:50:49Z", "vcs.modified", "false"),
			Info{Version: "v2.1.0", Revision: rev, Time: when},
			"v2.1.0 (a1b2c3d4e5f6)", "wavego v2.1.0 (a1b2c3d4e5f6, 2026-12-09 09:50 UTC)"},
		{"dirty development", build("v0.0.0-20261209095049-a1b2c3d4e5f6+dirty", "vcs.revision", rev, "vcs.time", "2026-12-09T09:50:49Z", "vcs.modified", "true"),
			Info{Version: Dev, Revision: rev, Time: when, Dirty: true},
			"dev (a1b2c3d4e5f6+dirty)", "wavego dev (a1b2c3d4e5f6+dirty, 2026-12-09 09:50 UTC)"},
		{"devel without time", build("(devel)", "vcs.revision", rev),
			Info{Version: Dev, Revision: rev},
			"dev (a1b2c3d4e5f6)", "wavego dev (a1b2c3d4e5f6)"},
		{"unknown", build(""),
			Info{Version: Dev},
			"dev", "wavego dev (no revision: built outside version control)"},
		{"nil", nil, Info{Version: Dev}, "dev", "wavego dev (no revision: built outside version control)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := FromBuild(c.bi)
			if got != c.want {
				t.Fatalf("FromBuild = %+v, want %+v", got, c.want)
			}
			if s := got.Short(); s != c.short {
				t.Errorf("Short = %q, want %q", s, c.short)
			}
			if l := got.Line(); l != c.line {
				t.Errorf("Line = %q, want %q", l, c.line)
			}
		})
	}
	if s := (Info{}).Short(); s != Dev {
		t.Errorf("zero Info Short = %q, want %q", s, Dev)
	}
}

// TestGetPrefersLinkerVersion: the version set with -ldflags -X comes before the module version and before
// dev; the revision still comes from the build information.
func TestGetPrefersLinkerVersion(t *testing.T) {
	oldRead, oldVersion := readBuildInfo, version
	t.Cleanup(func() { readBuildInfo, version = oldRead, oldVersion })
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return build("v2.1.0", "vcs.revision", rev, "vcs.modified", "true"), true
	}
	version = ""
	if got := Get().Version; got != "v2.1.0" {
		t.Fatalf("without -X: version %q, want the module's v2.1.0", got)
	}
	version = "v2.6.0"
	if got := Get(); got.Version != "v2.6.0" || got.Revision != rev || !got.Dirty {
		t.Fatalf("with -X: got %+v", got)
	}
	readBuildInfo = func() (*debug.BuildInfo, bool) { return build("(devel)", "vcs.revision", rev), true }
	if got := Get().Short(); got != "v2.6.0 (a1b2c3d4e5f6)" {
		t.Fatalf("over (devel): short %q", got)
	}
	readBuildInfo = func() (*debug.BuildInfo, bool) { return nil, false }
	if got := Get(); got != (Info{Version: "v2.6.0"}) {
		t.Fatalf("without build information: got %+v", got)
	}
	version = "  "
	if got := Get(); got != (Info{Version: Dev}) {
		t.Fatalf("a blank -X value: got %+v", got)
	}
}

// TestGetFallback: without a version from -ldflags, Get shows the module version of a `go install ...@v1.0.0`
// build, with the revision when the build information has one, and dev for a (devel) build.
func TestGetFallback(t *testing.T) {
	oldRead, oldVersion := readBuildInfo, version
	t.Cleanup(func() { readBuildInfo, version = oldRead, oldVersion })
	cases := []struct {
		name, ldflags string
		bi            *debug.BuildInfo
		short         string
	}{
		{"module version", "", build("v1.0.0"), "v1.0.0"},
		{"module version with revision", "", build("v1.0.0", "vcs.revision", rev), "v1.0.0 (a1b2c3d4e5f6)"},
		{"devel", "", build("(devel)", "vcs.revision", rev), "dev (a1b2c3d4e5f6)"},
		{"devel without revision", "", build("(devel)"), "dev"},
		{"pseudo-version", "", build("v0.0.0-20261209095049-a1b2c3d4e5f6", "vcs.revision", rev), "dev (a1b2c3d4e5f6)"},
		{"ldflags wins", "v1.0.1", build("v1.0.0", "vcs.revision", rev), "v1.0.1 (a1b2c3d4e5f6)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bi := c.bi
			readBuildInfo = func() (*debug.BuildInfo, bool) { return bi, true }
			version = c.ldflags
			if got := Get().Short(); got != c.short {
				t.Fatalf("Get().Short() = %q, want %q", got, c.short)
			}
		})
	}
}
