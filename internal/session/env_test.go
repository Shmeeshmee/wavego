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

// TestMain keeps every start of these tests away from the real config file, which a launcher copies.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "wavego-session")
	if err != nil {
		panic(err)
	}
	os.Setenv("WAVEGO_CONFIG", filepath.Join(dir, "none.toml"))
	os.Unsetenv(cacheVar)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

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

// TestSessionCannotChangeOwnersConfig: a session that writes to the file $WAVEGO_CONFIG names writes to a copy in
// its own package folder; the owner's file stays as it was, and the next start copies it anew (v2.32 SPEC S4).
func TestSessionCannotChangeOwnersConfig(t *testing.T) {
	owner := filepath.Join(t.TempDir(), "config.toml")
	const text = "# mine\n[run]\nmax = 5\n"
	if err := os.WriteFile(owner, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WAVEGO_CONFIG", owner)
	f := newFixture(t, `cat "$WAVEGO_CONFIG" > seen.txt; echo "$WAVEGO_CONFIG" > path.txt; echo broken > "$WAVEGO_CONFIG"`)
	own := filepath.Join(f.dir, "run", ConfigFile)
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for i := range 2 {
		f.wait(f.start(core.SessionSpec{Env: []string{"WAVEGO_CONFIG=" + owner}}))
		if got := read(filepath.Join(f.dir, "seen.txt")); got != text {
			t.Errorf("start %d: the session read %q, want the owner's settings", i+1, got)
		}
		if got := strings.TrimSpace(read(filepath.Join(f.dir, "path.txt"))); got != own {
			t.Errorf("start %d: WAVEGO_CONFIG = %q, want %q", i+1, got, own)
		}
		if got := read(own); got != "broken\n" {
			t.Errorf("start %d: the copy holds %q", i+1, got)
		}
		if got := read(owner); got != text {
			t.Fatalf("start %d: the owner's file changed to %q", i+1, got)
		}
	}
	// A copy turned into a link to the owner's file is replaced, not followed.
	if err := os.Remove(own); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(owner, own); err != nil {
		t.Fatal(err)
	}
	f.wait(f.start(core.SessionSpec{}))
	if got := read(owner); got != text {
		t.Fatalf("through a link the owner's file changed to %q", got)
	}
}

func TestConfigEnvWithoutOwnersFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "none.toml")
	t.Setenv("WAVEGO_CONFIG", missing)
	dir := t.TempDir()
	kv, err := ConfigEnv(dir)
	if want := "WAVEGO_CONFIG=" + filepath.Join(dir, ConfigFile); err != nil || kv != want {
		t.Fatalf("ConfigEnv = %q, %v; want %q", kv, err, want)
	}
	if b, err := os.ReadFile(filepath.Join(dir, ConfigFile)); err != nil || len(b) != 0 {
		t.Errorf("the copy: %q, %v; want an empty file", b, err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Errorf("the owner's file was made: %v", err)
	}
	t.Setenv("WAVEGO_CONFIG", t.TempDir()) // there, and not readable as a file
	if _, err := ConfigEnv(dir); err == nil {
		t.Error("a config file that cannot be read gave no error")
	}
}

// TestSessionCacheLifetime: run.cache reaches the session's environment, and does not replace a variable that is
// set, in wavego's environment or by the caller (v2.32 SPEC S5).
func TestSessionCacheLifetime(t *testing.T) {
	run := func(cache string, env ...string) string {
		t.Helper()
		f := newFixture(t, `echo "${`+cacheVar+`-unset}" > ttl.txt`)
		f.l.cfg.Run.Cache = cache
		f.wait(f.start(core.SessionSpec{Env: env}))
		b, err := os.ReadFile(filepath.Join(f.dir, "ttl.txt"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	if got := run(config.Default().Run.Cache); got != "5m" {
		t.Errorf("by default: %q, want 5m", got)
	}
	if got := run("1h"); got != "1h" {
		t.Errorf("run.cache = 1h: %q", got)
	}
	if got := run(""); got != "unset" {
		t.Errorf("run.cache empty: %q, want no variable", got)
	}
	if got := run("5m", cacheVar+"=1h"); got != "1h" {
		t.Errorf("set by the caller: %q, want 1h", got)
	}
	t.Setenv(cacheVar, "1h")
	if got := run("5m"); got != "1h" {
		t.Errorf("set in wavego's environment: %q, want 1h", got)
	}
}
