package check

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// inDir runs the test with the working directory set to a fresh temporary folder and returns it; TMPDIR is
// another fresh folder, so logs outside a session are cleaned up with the test.
func inDir(t *testing.T) string {
	t.Helper()
	t.Setenv("TMPDIR", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	return dir
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func events(t *testing.T, pkgDir string) []core.Event {
	t.Helper()
	f, err := os.Open(filepath.Join(pkgDir, "checks", EventsFile))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []core.Event
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e core.Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("line %q: %v", sc.Text(), err)
		}
		out = append(out, e)
	}
	return out
}

func TestPassPrintsOneLine(t *testing.T) {
	pkg := t.TempDir()
	var out strings.Builder
	exit := Run(context.Background(), Options{Name: "make lint", Argv: []string{"sh", "-c", "echo out; echo err >&2"}, PkgDir: pkg}, &out)
	if exit != 0 {
		t.Fatalf("exit %d, output %q", exit, out.String())
	}
	log := filepath.Join(pkg, "checks", "1-make-lint.log")
	want := regexp.MustCompile(`^ok  make lint  \(\d+s\)  log: ` + regexp.QuoteMeta(log) + "\n$")
	if !want.MatchString(out.String()) {
		t.Fatalf("output %q", out.String())
	}
	if got := readFile(t, log); got != "out\nerr\n" {
		t.Fatalf("log %q", got)
	}
}

func TestFailPrintsTailAndLog(t *testing.T) {
	pkg := t.TempDir()
	script := "for i in 1 2 3 4 5 6; do echo line$i; done; exit 3"
	var out strings.Builder
	exit := Run(context.Background(), Options{Name: "go test", Tail: 2, Argv: []string{"sh", "-c", script}, PkgDir: pkg}, &out)
	if exit != 3 {
		t.Fatalf("exit %d", exit)
	}
	log := filepath.Join(pkg, "checks", "1-go-test.log")
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("output %q", out.String())
	}
	if !regexp.MustCompile(`^FAIL go test \(exit 3, \d+s\)$`).MatchString(lines[0]) ||
		lines[1] != "line5" || lines[2] != "line6" || lines[3] != "log: "+log {
		t.Fatalf("output %q", out.String())
	}
	if got := readFile(t, log); got != "line1\nline2\nline3\nline4\nline5\nline6\n" {
		t.Fatalf("log %q", got)
	}
}

func TestDefaultTailAndName(t *testing.T) {
	inDir(t)
	var out strings.Builder
	exit := Run(context.Background(), Options{Argv: []string{"sh", "-c", "seq 1 100; exit 1"}}, &out)
	if exit != 1 {
		t.Fatalf("exit %d", exit)
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) != DefaultTail+2 || lines[1] != "61" || lines[DefaultTail] != "100" {
		t.Fatalf("output %q", out.String())
	}
	if !strings.HasPrefix(lines[0], "FAIL sh -c seq 1 100; exit 1 (exit 1, ") {
		t.Fatalf("status line %q", lines[0])
	}
}

func TestNotFound(t *testing.T) {
	pkg := t.TempDir()
	var out strings.Builder
	exit := Run(context.Background(), Options{Argv: []string{"wavego-no-such-command-xyz", "a"}, PkgDir: pkg}, &out)
	if exit != ExitNotFound {
		t.Fatalf("exit %d", exit)
	}
	s := out.String()
	if !strings.Contains(s, "(exit 127, ") || !strings.Contains(s, "command not found: wavego-no-such-command-xyz") ||
		!strings.Contains(s, "log: ") {
		t.Fatalf("output %q", s)
	}
	evs := events(t, pkg)
	var d core.CheckFinishedData
	if len(evs) != 1 || evs[0].Decode(&d) != nil || d.OK || d.Exit != 127 {
		t.Fatalf("events %+v", evs)
	}
	if !strings.Contains(readFile(t, d.Log), "command not found") {
		t.Fatalf("log does not say why")
	}
}

func TestNotFoundPath(t *testing.T) {
	inDir(t)
	var out strings.Builder
	if exit := Run(context.Background(), Options{Argv: []string{"./missing"}}, &out); exit != ExitNotFound {
		t.Fatalf("exit %d, output %q", exit, out.String())
	}
}

func TestEventAppendedInSession(t *testing.T) {
	pkg := t.TempDir()
	var out strings.Builder
	Run(context.Background(), Options{Name: "one", Argv: []string{"true"}, PkgDir: pkg}, &out)
	Run(context.Background(), Options{Name: "two", Argv: []string{"false"}, PkgDir: pkg}, &out)
	evs := events(t, pkg)
	if len(evs) != 2 {
		t.Fatalf("events %+v", evs)
	}
	for i, want := range []core.CheckFinishedData{
		{Name: "one", OK: true, Exit: 0, Log: filepath.Join(pkg, "checks", "1-one.log")},
		{Name: "two", OK: false, Exit: 1, Log: filepath.Join(pkg, "checks", "2-two.log")},
	} {
		var d core.CheckFinishedData
		if evs[i].Type != core.EvCheckFinished || evs[i].Time.IsZero() || evs[i].Decode(&d) != nil {
			t.Fatalf("event %d: %+v", i, evs[i])
		}
		d.DurationMS = 0
		if d != want {
			t.Fatalf("event %d: %+v, want %+v", i, d, want)
		}
		if _, err := os.Stat(d.Log); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEmitInsteadOfFile(t *testing.T) {
	pkg := t.TempDir()
	var got []core.Event
	var out strings.Builder
	Run(context.Background(), Options{Name: "x", Argv: []string{"true"}, PkgDir: pkg, Emit: func(e core.Event) { got = append(got, e) }}, &out)
	if len(got) != 1 || got[0].Type != core.EvCheckFinished {
		t.Fatalf("emitted %+v", got)
	}
	if _, err := os.Stat(filepath.Join(pkg, "checks", EventsFile)); !os.IsNotExist(err) {
		t.Fatalf("events file written with Emit set: %v", err)
	}
}

func TestNothingWrittenInWorkingDirectory(t *testing.T) {
	wd := inDir(t)
	var out strings.Builder
	Run(context.Background(), Options{Name: "pass", Argv: []string{"true"}}, &out)
	Run(context.Background(), Options{Name: "fail", Argv: []string{"sh", "-c", "echo bad; exit 2"}}, &out)
	entries, err := os.ReadDir(wd)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("working directory has %v", entries)
	}
	for _, line := range strings.Split(out.String(), "\n") {
		if _, path, ok := strings.Cut(line, "log: "); ok {
			if strings.HasPrefix(path, wd) {
				t.Fatalf("log in the working directory: %s", path)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("log missing: %v", err)
			}
			os.RemoveAll(filepath.Dir(path))
		}
	}
}

func TestSignalExit(t *testing.T) {
	inDir(t)
	var out strings.Builder
	if exit := Run(context.Background(), Options{Argv: []string{"sh", "-c", "kill -TERM $$"}}, &out); exit != 128+15 {
		t.Fatalf("exit %d, output %q", exit, out.String())
	}
}

func TestNumbering(t *testing.T) {
	pkg := t.TempDir()
	dir := filepath.Join(pkg, "checks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "7-old.log"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	Run(context.Background(), Options{Name: "new", Argv: []string{"true"}, PkgDir: pkg}, &out)
	if _, err := os.Stat(filepath.Join(dir, "8-new.log")); err != nil {
		t.Fatalf("%v; output %q", err, out.String())
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{
		"make lint":                     "make-lint",
		"go test ./internal/check/...":  "go-test-.-internal-check",
		"  ":                            "check",
		"Go_Vet":                        "go_vet",
		strings.Repeat("abcdefghij", 6): strings.Repeat("abcdefghij", 4),
	} {
		if got := Slug(in); got != want {
			t.Errorf("Slug(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNoCommand(t *testing.T) {
	var out strings.Builder
	if exit := Run(context.Background(), Options{}, &out); exit != core.ExitUsage {
		t.Fatalf("exit %d", exit)
	}
}

// TestRunPathInFront: run.path goes in front of the command's PATH, as for a session (v1.7).
func TestRunPathInFront(t *testing.T) {
	pkg, tools := t.TempDir(), t.TempDir()
	var out strings.Builder
	exit := Run(context.Background(), Options{Name: "path", Argv: []string{"sh", "-c", `echo "$PATH"`}, PkgDir: pkg,
		Run: config.Run{Path: []string{tools}}}, &out)
	if exit != 0 {
		t.Fatalf("exit %d, output %q", exit, out.String())
	}
	if got := readFile(t, filepath.Join(pkg, "checks", "1-path.log")); !strings.HasPrefix(got, tools+string(os.PathListSeparator)) {
		t.Fatalf("PATH %q does not start with %s", got, tools)
	}
}
