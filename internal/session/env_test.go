package session

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestEnvPutsRunPathFirstInOrderOnce(t *testing.T) {
	base := []string{"HOME=/home/user", "PATH=/usr/bin:/opt/tools/bin:/bin", "LANG=C"}
	got := Env(base, config.Run{Path: []string{"/opt/tools/bin", "/home/user/go/bin/", "/opt/tools/bin"}})
	want := []string{"HOME=/home/user", "LANG=C", "PATH=/opt/tools/bin:/home/user/go/bin:/usr/bin:/bin"}
	if !slices.Equal(got, want) {
		t.Fatalf("Env = %v, want %v", got, want)
	}
	if got := Env([]string{"HOME=/home/user"}, config.Run{Path: []string{"/opt/go/bin"}}); !slices.Equal(got, []string{"HOME=/home/user", "PATH=/opt/go/bin"}) {
		t.Fatalf("Env without PATH = %v", got)
	}
}

func TestEnvEmptyListLeavesEnvAlone(t *testing.T) {
	base := []string{"PATH=/usr/bin:/usr/bin", "PATH=/bin", "HOME=/home/user"}
	for _, p := range [][]string{nil, {}, {" "}} {
		if got := Env(base, config.Run{Path: p}); !slices.Equal(got, base) {
			t.Fatalf("Env with %q = %v, want base unchanged", p, got)
		}
	}
}

func TestSessionSeesRunPathFirst(t *testing.T) {
	exeDir := t.TempDir()
	f := newFixture(t, `/usr/bin/env > env.txt`)
	f.l.exe = func() (string, error) { return exeDir + "/wavego", nil }
	f.l.cfg.Run.Path = []string{"/opt/go/bin", "/usr/bin", "/opt/go/bin"}
	f.wait(f.start(core.SessionSpec{Env: []string{"PATH=/usr/bin:/bin"}}))
	got := readChildPath(t, f)
	if want := "/opt/go/bin:/usr/bin:" + exeDir + ":/bin"; got != want {
		t.Fatalf("child PATH = %q, want %q", got, want)
	}

	g := newFixture(t, `/usr/bin/env > env.txt`)
	g.l.exe = func() (string, error) { return exeDir + "/wavego", nil }
	g.wait(g.start(core.SessionSpec{Env: []string{"PATH=/usr/bin:/bin"}}))
	if got, want := readChildPath(t, g), exeDir+":/usr/bin:/bin"; got != want {
		t.Fatalf("child PATH without run.path = %q, want %q", got, want)
	}
}

// readChildPath returns the one PATH the stub of f wrote to env.txt.
func readChildPath(t *testing.T, f *fixture) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, "env.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, kv := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			got = append(got, v)
		}
	}
	if len(got) != 1 {
		t.Fatalf("child has %d PATH entries", len(got))
	}
	return got[0]
}

// TestCheckMemEnv: a plan's "# check-mem:" becomes WAVEGO_CHECK_MEM; a plan without it adds nothing.
func TestCheckMemEnv(t *testing.T) {
	if got := CheckMemEnv("6G"); !slices.Equal(got, []string{"WAVEGO_CHECK_MEM=6G"}) {
		t.Errorf("6G: %q", got)
	}
	if got := CheckMemEnv(""); got != nil {
		t.Errorf("none: %q", got)
	}
}
