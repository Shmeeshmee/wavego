package setup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func fixedNow() time.Time { return time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC) }

// TestBackupAndWriteNewFile: a file that did not exist is written with its mode, with no backup and no
// temporary file left.
func TestBackupAndWriteNewFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.json")
	backup, err := backupAndWrite(Options{Now: fixedNow}, p, []byte("new\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if backup != "" {
		t.Errorf("backup = %q for a new file", backup)
	}
	if b, _ := os.ReadFile(p); string(b) != "new\n" {
		t.Errorf("content = %q", b)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", fi.Mode().Perm())
	}
	assertOnly(t, dir, "a.json")
}

// TestBackupAndWriteExisting: an existing file is copied to <file>.bak-<time> with its bytes and mode, then
// replaced.
func TestBackupAndWriteExisting(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.json")
	if err := os.WriteFile(p, []byte("old\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	backup, err := backupAndWrite(Options{Now: fixedNow}, p, []byte("new\n"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if want := p + ".bak-20260304-050607"; backup != want {
		t.Errorf("backup = %q, want %q", backup, want)
	}
	if b, _ := os.ReadFile(backup); string(b) != "old\n" {
		t.Errorf("backup holds %q", b)
	}
	if fi, _ := os.Stat(backup); fi.Mode().Perm() != 0o640 {
		t.Errorf("backup mode = %v", fi.Mode().Perm())
	}
	if b, _ := os.ReadFile(p); string(b) != "new\n" {
		t.Errorf("content = %q", b)
	}
	assertOnly(t, dir, "a.json", "a.json.bak-20260304-050607")
}

// TestBackupAndWriteAtomic: a write that cannot finish leaves the old file as it was, and no temporary file.
func TestBackupAndWriteAtomic(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.json")
	if err := os.WriteFile(p, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The rename onto a non-empty folder fails after the temporary file was written.
	target := filepath.Join(dir, "sub")
	if err := os.MkdirAll(filepath.Join(target, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := backupAndWrite(Options{Now: fixedNow}, target, []byte("new\n"), 0o644); err == nil {
		t.Fatal("writing over a folder did not fail")
	}
	if b, _ := os.ReadFile(p); string(b) != "old\n" {
		t.Errorf("the other file changed: %q", b)
	}
	assertOnly(t, dir, "a.json", "sub")
	// The file is replaced by a rename: a reader holding the old file keeps the old bytes.
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := backupAndWrite(Options{Now: fixedNow}, p, []byte("new and longer\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(f); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "old\n" {
		t.Errorf("the open file reads %q: the write was not a rename", buf.String())
	}
}

// assertOnly fails unless dir holds exactly names.
func assertOnly(t *testing.T, dir string, names ...string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range ents {
		got = append(got, e.Name())
	}
	if strings.Join(got, " ") != strings.Join(names, " ") {
		t.Errorf("%s holds %v, want %v", dir, got, names)
	}
}

type fakeExec struct {
	calls []string
	code  int
}

func (f *fakeExec) Run(_ context.Context, name string, args ...string) ([]byte, []byte, int, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	return nil, []byte("not logged in\n"), f.code, nil
}

func lookAll(name string) (string, error) { return "/usr/bin/" + name, nil }

// TestRunPrintsEveryStep: Run prints one line per step in the order of SPEC Q2, then the next step.
func TestRunPrintsEveryStep(t *testing.T) {
	home := t.TempDir()
	ex := &fakeExec{}
	var out bytes.Buffer
	steps, err := Run(context.Background(), Options{Exe: "/opt/wavego/wavego", Home: home,
		WavegoHome: filepath.Join(home, "wg"), Cwd: home, DryRun: true, Now: fixedNow, Exec: ex,
		LookPath: lookAll}, &out)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"wavego", "git", "claude", "gh", "allow", "claude code mcp", "claude desktop mcp",
		"skill (claude code)", "skill zip"}
	var names []string
	for _, s := range steps {
		names = append(names, s.Name)
	}
	if strings.Join(names, "|") != strings.Join(want, "|") {
		t.Errorf("steps %v, want %v", names, want)
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		if !strings.HasPrefix(l, "         fix: ") {
			lines = append(lines, l)
		}
	}
	if len(lines) != len(want)+1 {
		t.Fatalf("%d lines, want one per step and a last one:\n%s", len(lines), out.String())
	}
	for i, n := range want {
		if !strings.Contains(lines[i], "  "+n+" ") {
			t.Errorf("line %d %q does not name %s", i, lines[i], n)
		}
	}
	if strings.Join(ex.calls, ";") != "/usr/bin/gh auth status;/usr/bin/claude mcp get wavego" {
		t.Errorf("commands run: %v", ex.calls)
	}
}

// TestRunFailedStep: a failed step makes Run's error, and the later steps still run.
func TestRunFailedStep(t *testing.T) {
	var out bytes.Buffer
	steps, err := Run(context.Background(), Options{Exe: "/x/wavego", Home: t.TempDir(), Now: fixedNow,
		Exec: &fakeExec{code: 1}, LookPath: func(string) (string, error) { return "", errors.New("no") }}, &out)
	if err == nil {
		t.Fatal("no error with git and claude missing")
	}
	if len(steps) != 9 {
		t.Errorf("%d steps ran", len(steps))
	}
	if !strings.Contains(out.String(), "failed   git") || !strings.Contains(out.String(), "skipped  gh") {
		t.Errorf("output:\n%s", out.String())
	}
}

// TestPrint: doctor's columns, and the fix on an indented line.
func TestPrint(t *testing.T) {
	var out bytes.Buffer
	Print(&out, Step{Name: "gh", Status: Skipped, Detail: "not signed in", Fix: "gh auth login"})
	want := "skipped  gh                   not signed in\n         fix: gh auth login\n"
	if out.String() != want {
		t.Errorf("Print =\n%q\nwant\n%q", out.String(), want)
	}
}

// claudeState is a fake Execer that keeps Claude Code's MCP servers as the real claude does, so setup can run
// twice; gh is signed in.
type claudeState struct {
	servers map[string]string // name -> command
	calls   []string
}

func (c *claudeState) Run(_ context.Context, name string, args ...string) ([]byte, []byte, int, error) {
	c.calls = append(c.calls, filepath.Base(name)+" "+strings.Join(args, " "))
	if filepath.Base(name) != "claude" || len(args) < 3 || args[0] != "mcp" {
		return nil, nil, 0, nil
	}
	n := args[len(args)-1]
	switch args[1] {
	case "get":
		if cmd, ok := c.servers[n]; ok {
			return []byte(n + ":\n  Command: " + cmd + "\n  Args: mcp\n"), nil, 0, nil
		}
		return nil, []byte("No MCP server found with name: " + n + "\n"), 1, nil
	case "remove":
		delete(c.servers, n)
	case "add":
		c.servers[args[4]] = args[6]
	}
	return nil, nil, 0, nil
}

// machine is a home with a repository as the working directory, and the options of a run on it.
func machine(t *testing.T) (string, Options, *claudeState) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	ex := &claudeState{servers: map[string]string{"other": "/bin/other"}}
	return root, Options{Exe: "/opt/wavego/wavego", Home: filepath.Join(root, "home"),
		WavegoHome: filepath.Join(root, "wg"), ConfigPath: filepath.Join(root, "wg", "config.toml"), Cwd: repo,
		Now: fixedNow, Exec: ex, LookPath: lookAll}, ex
}

// files lists every path under root.
func files(t *testing.T, root string) []string {
	var out []string
	_ = filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
		out = append(out, p)
		return err
	})
	return out
}

func statusOf(steps []Step, name string) Status {
	for _, s := range steps {
		if s.Name == name {
			return s.Status
		}
	}
	return ""
}

// TestRunTwice: the first run changes the allow list and Claude Code; the second is ok on both, and the other
// server is left alone.
func TestRunTwice(t *testing.T) {
	_, o, ex := machine(t)
	var out bytes.Buffer
	steps, err := Run(context.Background(), o, &out)
	if err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if statusOf(steps, "allow") != Changed || statusOf(steps, "claude code mcp") != Changed {
		t.Errorf("first run:\n%s", out.String())
	}
	out.Reset()
	steps, err = Run(context.Background(), o, &out)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		if s.Status != OK && s.Status != Skipped {
			t.Errorf("second run, %s is %s:\n%s", s.Name, s.Status, out.String())
		}
	}
	if ex.servers["other"] != "/bin/other" || ex.servers["wavego"] != o.Exe {
		t.Errorf("servers %v", ex.servers)
	}
}

// TestRunDryRunChangesNothing: a dry run writes no file and runs no command that changes anything, and says
// so on its last line.
func TestRunDryRunChangesNothing(t *testing.T) {
	root, o, ex := machine(t)
	o.DryRun = true
	before := files(t, root)
	var out bytes.Buffer
	steps, err := Run(context.Background(), o, &out)
	if err != nil {
		t.Fatal(err)
	}
	if after := files(t, root); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Errorf("the dry run wrote files:\n%v\nwas\n%v", after, before)
	}
	for _, c := range ex.calls {
		if c != "claude mcp get wavego" && c != "gh auth status" {
			t.Errorf("the dry run ran %q", c)
		}
	}
	for _, n := range []string{"allow", "claude code mcp"} {
		if statusOf(steps, n) != Changed || !strings.Contains(out.String(), "would change: ") {
			t.Errorf("%s:\n%s", n, out.String())
		}
	}
	if !strings.Contains(out.String(), "dry run: nothing was changed") {
		t.Errorf("last line:\n%s", out.String())
	}
}

// TestRunFailedClaudeStillRunsAll: a failing claude command fails its step, the steps after it still run, and
// Run returns the error that makes the exit code 1.
func TestRunFailedClaudeStillRunsAll(t *testing.T) {
	_, o, _ := machine(t)
	o.Exec = &scriptExec{replies: map[string]reply{"mcp get wavego": {code: 1},
		"mcp add --scope user wavego -- /opt/wavego/wavego mcp": {errOut: "boom\n", code: 1}}}
	var out bytes.Buffer
	steps, err := Run(context.Background(), o, &out)
	if err == nil {
		t.Fatal("no error with a failed step")
	}
	if len(steps) != 9 || statusOf(steps, "claude code mcp") != Failed || statusOf(steps, "allow") != Changed {
		t.Errorf("steps:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "fix: claude mcp add --scope user wavego -- /opt/wavego/wavego mcp") {
		t.Errorf("no manual command:\n%s", out.String())
	}
}
