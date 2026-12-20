package buildinfo

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
)

// TestGetFromGitDescribe: the version make build passes with -X, the output of
// `git describe --tags --always --dirty`, reads as the tag, the tag and the commits since it, or dev.
func TestGetFromGitDescribe(t *testing.T) {
	oldRead, oldVersion := readBuildInfo, version
	t.Cleanup(func() { readBuildInfo, version = oldRead, oldVersion })
	withRev := func() (*debug.BuildInfo, bool) {
		return build("(devel)", "vcs.revision", rev, "vcs.time", "2026-12-09T09:50:49Z"), true
	}
	none := func() (*debug.BuildInfo, bool) { return nil, false }
	cases := []struct {
		name, describe string
		read           func() (*debug.BuildInfo, bool)
		short, line    string
	}{
		{"on the tag", "v2.6", withRev,
			"v2.6 (a1b2c3d4e5f6)", "wavego v2.6 (a1b2c3d4e5f6, 2026-12-09 09:50 UTC)"},
		{"past the tag", "v2.6-3-ga1b2c3d", withRev,
			"v2.6+3 (a1b2c3d4e5f6)", "wavego v2.6+3 (a1b2c3d4e5f6, 2026-12-09 09:50 UTC)"},
		{"past the tag, dirty", "v2.6-3-ga1b2c3d-dirty", withRev,
			"v2.6+3 (a1b2c3d4e5f6+dirty)", "wavego v2.6+3 (a1b2c3d4e5f6+dirty, 2026-12-09 09:50 UTC)"},
		{"bare hash", "a1b2c3d", withRev,
			"dev (a1b2c3d4e5f6)", "wavego dev (a1b2c3d4e5f6, 2026-12-09 09:50 UTC)"},
		{"bare hash, dirty", "a1b2c3d-dirty", withRev,
			"dev (a1b2c3d4e5f6+dirty)", "wavego dev (a1b2c3d4e5f6+dirty, 2026-12-09 09:50 UTC)"},
		{"empty", "", withRev,
			"dev (a1b2c3d4e5f6)", "wavego dev (a1b2c3d4e5f6, 2026-12-09 09:50 UTC)"},
		{"dev outside git", "dev", withRev,
			"dev (a1b2c3d4e5f6)", "wavego dev (a1b2c3d4e5f6, 2026-12-09 09:50 UTC)"},
		// Without build information the hash of git describe is the revision.
		{"past the tag, no build information", "v2.6-3-ga1b2c3d", none,
			"v2.6+3 (a1b2c3d)", "wavego v2.6+3 (a1b2c3d)"},
		{"bare hash, no build information", "a1b2c3d", none,
			"dev (a1b2c3d)", "wavego dev (a1b2c3d)"},
		{"empty, no build information", "", none,
			"dev", "wavego dev (no revision: built outside version control)"},
		{"a tag with dashes", "v2.6-rc1-12-g0123abcd", none,
			"v2.6-rc1+12 (0123abcd)", "wavego v2.6-rc1+12 (0123abcd)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			readBuildInfo, version = c.read, c.describe
			i := Get()
			if s := i.Short(); s != c.short {
				t.Errorf("Short = %q, want %q", s, c.short)
			}
			if l := i.Line(); l != c.line {
				t.Errorf("Line = %q, want %q", l, c.line)
			}
		})
	}
}

// TestMakePassesDescribe: make build and make install link the output of git describe into this package's
// version variable, under the module path of go.mod.
func TestMakePassesDescribe(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	mf, err := os.ReadFile(filepath.Join(root, "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mf), "$(shell git describe --tags --always --dirty") {
		t.Fatal("the Makefile does not take VERSION from git describe --tags --always --dirty")
	}
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make is not installed")
	}
	gomod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	module := ""
	for _, l := range strings.Split(string(gomod), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "module" {
			module = f[1]
		}
	}
	want := "-X " + module + "/internal/buildinfo.version=v9.9-3-gabcdef0"
	for _, target := range []string{"build", "install"} {
		cmd := exec.Command("make", "-n", target, "VERSION=v9.9-3-gabcdef0", "HOME="+t.TempDir())
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make -n %s: %v\n%s", target, err, out)
		}
		if !strings.Contains(string(out), want) {
			t.Errorf("make -n %s does not pass %q:\n%s", target, want, out)
		}
	}
}
