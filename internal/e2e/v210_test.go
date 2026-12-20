package e2e

// The end-to-end check of v2.10's `wavego setup` (SPEC Q2 to Q6), with the real binary, fakeclaude as `claude`
// on PATH, and a temporary home whose Claude Desktop config already holds another server: a dry run changes
// nothing; a real run allows the repository, registers wavego with fakeclaude, merges the Desktop config
// keeping the other server, writes the skill and its zip, and exits 0; a second run prints only ok and skipped;
// with no claude on PATH the Code step is skipped and every other step still runs.
//
// PATH holds only the build folder (wavego, and fakeclaude linked as claude) and a folder with a link to git:
// no real claude or gh on the machine is ever found, so setup never runs them.

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	skill "github.com/Shmeeshmee/wavego/skills/wavego"
)

// otherDesktopConfig is a Claude Desktop config that exists before setup: another server and another key.
const otherDesktopConfig = `{
  "globalShortcut": "Ctrl+Space",
  "mcpServers": {
    "other": {
      "command": "/opt/other/bin/server",
      "args": ["serve", "--quiet"]
    }
  }
}
`

// setupHarness is a harness whose home has a .config/Claude folder holding otherDesktopConfig, and the PATH
// setup runs with: git always, fakeclaude as claude only when withClaude.
type setupHarness struct {
	*Harness
	env []string // PATH=..., added to every setup run
}

func newSetupHarness(t *testing.T, withClaude bool) *setupHarness {
	t.Helper()
	h := New(t)
	gitDir := filepath.Join(h.Root, "setup-path")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("git is not on PATH: %v", err)
	}
	if err := os.Symlink(git, filepath.Join(gitDir, "git")); err != nil {
		t.Fatal(err)
	}
	path := gitDir
	if withClaude {
		if _, err := os.Stat(filepath.Join(filepath.Dir(h.Wavego), "claude")); err != nil {
			t.Fatalf("the build folder has no claude link to fakeclaude: %v", err)
		}
		path = filepath.Dir(h.Wavego) + string(os.PathListSeparator) + gitDir
	}
	h.write(desktopConfigPath(h), otherDesktopConfig)
	return &setupHarness{Harness: h, env: []string{"PATH=" + path}}
}

// desktopConfigPath is the Claude Desktop config under the harness's XDG_CONFIG_HOME.
func desktopConfigPath(h *Harness) string {
	return filepath.Join(h.UserHome, ".config", "Claude", "claude_desktop_config.json")
}

// skillPath is where setup installs the skill for Claude Code.
func skillPath(h *Harness) string {
	return filepath.Join(h.UserHome, ".claude", "skills", "wavego", "SKILL.md")
}

// zipPath is the default skill zip: in WAVEGO_HOME.
func zipPath(h *Harness) string { return filepath.Join(h.Home, "wavego-skill.zip") }

// setup runs wavego setup in the main checkout with the harness's PATH and fails unless it exits with want.
func (s *setupHarness) setup(t *testing.T, want int, args ...string) string {
	t.Helper()
	out, code := s.exec(s.Repo, s.Wavego, s.env, append([]string{"setup"}, args...)...)
	if code != want {
		t.Fatalf("wavego setup %s: exit %d, want %d\nstdout:\n%s\nstderr:\n%s",
			strings.Join(args, " "), code, want, out, s.Stderr)
	}
	return out
}

// setupLine is one step line of setup's output.
type setupLine struct{ status, name, detail string }

// setupLines reads the step lines of setup's output ("%-7s  %-19s  %s"), by step name; fix lines and the
// last line are left out.
func setupLines(t *testing.T, out string) (map[string]setupLine, []string) {
	t.Helper()
	steps := map[string]setupLine{}
	var order []string
	for _, line := range strings.Split(out, "\n") {
		if len(line) < 28 || line[7:9] != "  " {
			continue
		}
		st := strings.TrimSpace(line[:7])
		switch st {
		case "ok", "changed", "skipped", "failed":
		default:
			continue
		}
		l := setupLine{status: st, name: strings.TrimSpace(line[9:28])}
		if len(line) > 30 {
			l.detail = line[30:]
		}
		steps[l.name] = l
		order = append(order, l.name)
	}
	return steps, order
}

// setupStepNames are setup's steps in order (SPEC Q2).
var setupStepNames = []string{"wavego", "git", "claude", "gh", "allow", "claude code mcp", "claude desktop mcp",
	"skill (claude code)", "skill zip"}

// wantSetup checks every step is printed once, in order, with the wanted status.
func wantSetup(t *testing.T, out string, want map[string]string) map[string]setupLine {
	t.Helper()
	steps, order := setupLines(t, out)
	if !reflect.DeepEqual(order, setupStepNames) {
		t.Fatalf("steps printed %q, want %q\n%s", order, setupStepNames, out)
	}
	for name, st := range want {
		if steps[name].status != st {
			t.Errorf("step %q: %s %q, want %s\n%s", name, steps[name].status, steps[name].detail, st, out)
		}
	}
	return steps
}

// snapshot is every file and link under the folders, with its content, by path. fakeclaude's own call log is
// left out: it records every call, the read-only `claude mcp get` included.
func snapshot(t *testing.T, dirs ...string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			switch {
			case d.Type()&fs.ModeSymlink != 0:
				target, err := os.Readlink(p)
				files[p] = "link " + target
				return err
			case d.IsDir():
				files[p] = "dir"
				return nil
			case d.Name() == "calls.jsonl":
				return nil
			}
			b, err := os.ReadFile(p)
			files[p] = string(b)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return files
}

// resolved is p with its symlinks resolved, as setup records the binary's path.
func resolved(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TestE2EV210SetupDryRunChangesNothing: `wavego setup --dry-run` prints "would change:" for the allow step, the
// Claude Code registration, the Desktop config, the skill and the zip, and changes no file in the home, wavego's
// home, fakeclaude's folder or the repository.
func TestE2EV210SetupDryRunChangesNothing(t *testing.T) {
	fullSet(t)
	t.Parallel()
	s := newSetupHarness(t, true)
	dirs := []string{s.UserHome, s.Home, s.FakeDir, s.Repo}
	before := snapshot(t, dirs...)

	out := s.setup(t, 0, "--dry-run")
	steps := wantSetup(t, out, map[string]string{
		"wavego": "ok", "git": "ok", "claude": "ok", "gh": "skipped",
		"allow": "changed", "claude code mcp": "changed", "claude desktop mcp": "changed",
		"skill (claude code)": "changed", "skill zip": "changed",
	})
	for _, name := range []string{"allow", "claude code mcp", "claude desktop mcp", "skill (claude code)", "skill zip"} {
		if !strings.HasPrefix(steps[name].detail, "would change: ") {
			t.Errorf("step %q in a dry run: %q, want would change: ...", name, steps[name].detail)
		}
	}
	if !strings.Contains(out, "dry run: nothing was changed") {
		t.Errorf("the last line does not say nothing was changed:\n%s", out)
	}

	for _, c := range s.Calls() {
		if len(c.Argv) < 2 || c.Argv[0] != "mcp" || c.Argv[1] != "get" {
			t.Errorf("the dry run ran claude %q, want only claude mcp get", c.Argv)
		}
	}
	after := snapshot(t, dirs...)
	for p, b := range after {
		if old, ok := before[p]; !ok {
			t.Errorf("the dry run made %s", p)
		} else if old != b {
			t.Errorf("the dry run changed %s", p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			t.Errorf("the dry run removed %s", p)
		}
	}
}

// TestE2EV210SetupRegistersAndRunsTwice: `wavego setup` in a git repository allows it, registers wavego with
// fakeclaude in the user scope, merges the Desktop config keeping the other server and key (with a backup),
// writes the skill and the zip, and exits 0 asking to restart Claude Desktop. The second run prints only ok and
// skipped, exits 0 and makes no new backup.
func TestE2EV210SetupRegistersAndRunsTwice(t *testing.T) {
	fullSet(t)
	t.Parallel()
	s := newSetupHarness(t, true)
	exe := resolved(t, s.Wavego)

	out := s.setup(t, 0)
	wantSetup(t, out, map[string]string{
		"wavego": "ok", "git": "ok", "claude": "ok", "gh": "skipped",
		"allow": "changed", "claude code mcp": "changed", "claude desktop mcp": "changed",
		"skill (claude code)": "changed", "skill zip": "changed",
	})
	if !strings.Contains(out, "next: restart Claude Desktop") {
		t.Errorf("the last line does not ask to restart Claude Desktop:\n%s", out)
	}

	// allow: the repository is in [mcp] of the config every command reads.
	cfg, err := os.ReadFile(s.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cfg), "allow_repos") ||
		(!strings.Contains(string(cfg), `"`+s.Repo+`"`) && !strings.Contains(string(cfg), `"`+resolved(t, s.Repo)+`"`)) {
		t.Errorf("the config does not allow %s:\n%s", s.Repo, cfg)
	}
	if !strings.Contains(string(cfg), "[run]") || !strings.Contains(string(cfg), `timeout = "30s"`) {
		t.Errorf("the allow step lost the config's other settings:\n%s", cfg)
	}

	// claude code mcp: setup asked whether wavego was there, then added it; fakeclaude now has it in the user
	// scope, run as <exe> mcp.
	var argvs []string
	for _, c := range s.Calls() {
		argvs = append(argvs, strings.Join(c.Argv, " "))
	}
	if want := []string{"mcp get wavego", "mcp add --scope user wavego -- " + exe + " mcp"}; !reflect.DeepEqual(argvs, want) {
		t.Errorf("setup ran claude %q, want %q", argvs, want)
	}
	got, code := s.Fake(s.Repo, s.env, "mcp", "get", "wavego")
	if code != 0 || !strings.Contains(got, "Command: "+exe+"\n") || !strings.Contains(got, "Args: mcp\n") ||
		!strings.Contains(got, "Scope: user") {
		t.Errorf("claude mcp get wavego: exit %d\n%s%s\nwant %s mcp in the user scope", code, got, s.Stderr, exe)
	}

	// claude desktop mcp: the other server and key kept, wavego added, the old file backed up.
	b, err := os.ReadFile(desktopConfigPath(s.Harness))
	if err != nil {
		t.Fatal(err)
	}
	var desk map[string]json.RawMessage
	if err := json.Unmarshal(b, &desk); err != nil {
		t.Fatalf("the Desktop config is not JSON: %v\n%s", err, b)
	}
	var servers map[string]struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	if err := json.Unmarshal(desk["mcpServers"], &servers); err != nil {
		t.Fatalf("mcpServers: %v\n%s", err, b)
	}
	if w := servers["wavego"]; w.Command != exe || !reflect.DeepEqual(w.Args, []string{"mcp"}) {
		t.Errorf("the Desktop entry for wavego is %+v, want %s [mcp]\n%s", w, exe, b)
	}
	if o := servers["other"]; o.Command != "/opt/other/bin/server" || !reflect.DeepEqual(o.Args, []string{"serve", "--quiet"}) {
		t.Errorf("the other server became %+v\n%s", o, b)
	}
	if string(desk["globalShortcut"]) != `"Ctrl+Space"` || len(desk) != 2 || len(servers) != 2 {
		t.Errorf("the Desktop config lost or gained a key:\n%s", b)
	}
	if !strings.HasSuffix(string(b), "}\n") || !strings.Contains(string(b), "\n  \"") {
		t.Errorf("the Desktop config is not written with a 2-space indent and a trailing newline:\n%s", b)
	}
	backups, _ := filepath.Glob(desktopConfigPath(s.Harness) + ".bak-*")
	if len(backups) != 1 {
		t.Fatalf("%d backups of the Desktop config, want 1: %v", len(backups), backups)
	}
	if old, _ := os.ReadFile(backups[0]); string(old) != otherDesktopConfig {
		t.Errorf("the backup %s does not hold the old config:\n%s", backups[0], old)
	}

	// skill (claude code) and skill zip: the embedded skill, and a zip holding it as wavego/SKILL.md.
	if got, err := os.ReadFile(skillPath(s.Harness)); err != nil || !bytes.Equal(got, skill.Skill) {
		t.Errorf("%s does not hold the embedded skill (err %v)", skillPath(s.Harness), err)
	}
	zr, err := zip.OpenReader(zipPath(s.Harness))
	if err != nil {
		t.Fatalf("the skill zip: %v", err)
	}
	defer zr.Close()
	if len(zr.File) != 1 || zr.File[0].Name != "wavego/SKILL.md" {
		var names []string
		for _, f := range zr.File {
			names = append(names, f.Name)
		}
		t.Fatalf("the skill zip holds %q, want only wavego/SKILL.md", names)
	}
	rc, err := zr.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	inZip, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || !bytes.Equal(inZip, skill.Skill) {
		t.Errorf("the zip's SKILL.md is not the embedded skill (err %v)", err)
	}

	// The second run: nothing to do.
	files := snapshot(t, s.UserHome, s.Home, s.FakeDir)
	out = s.setup(t, 0)
	steps, _ := setupLines(t, out)
	wantSetup(t, out, map[string]string{
		"wavego": "ok", "git": "ok", "claude": "ok", "gh": "skipped",
		"allow": "ok", "claude code mcp": "ok", "claude desktop mcp": "ok",
		"skill (claude code)": "ok", "skill zip": "ok",
	})
	for name, l := range steps {
		if l.status != "ok" && l.status != "skipped" {
			t.Errorf("the second run printed %s for %q, want only ok and skipped\n%s", l.status, name, out)
		}
	}
	if strings.Contains(out, "restart Claude Desktop") {
		t.Errorf("the second run asks to restart Claude Desktop with nothing changed:\n%s", out)
	}
	if after := snapshot(t, s.UserHome, s.Home, s.FakeDir); !reflect.DeepEqual(after, files) {
		for p := range after {
			if files[p] != after[p] {
				t.Errorf("the second run changed or made %s", p)
			}
		}
		for p := range files {
			if _, ok := after[p]; !ok {
				t.Errorf("the second run removed %s", p)
			}
		}
	}
}

// TestE2EV210SetupWithoutClaude: with no claude on PATH the claude step fails with the install hint, the Code
// step is skipped and nothing asks fakeclaude anything, but the allow step, the Desktop config, the skill and the
// zip still run; setup exits 1 because one step failed.
func TestE2EV210SetupWithoutClaude(t *testing.T) {
	fullSet(t)
	t.Parallel()
	s := newSetupHarness(t, false)
	exe := resolved(t, s.Wavego)

	out := s.setup(t, 1)
	steps := wantSetup(t, out, map[string]string{
		"wavego": "ok", "git": "ok", "claude": "failed", "gh": "skipped",
		"allow": "changed", "claude code mcp": "skipped", "claude desktop mcp": "changed",
		"skill (claude code)": "changed", "skill zip": "changed",
	})
	if !strings.Contains(steps["claude code mcp"].detail, "not on PATH") {
		t.Errorf("the Code step is skipped with %q, want the reason that claude is not on PATH", steps["claude code mcp"].detail)
	}
	if !strings.Contains(out, "fix: install Claude Code") {
		t.Errorf("no install hint for claude:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(s.FakeDir, "mcp.json")); err == nil {
		t.Errorf("fakeclaude registered a server though claude was not on PATH")
	}
	if calls := s.Calls(); len(calls) != 0 {
		t.Errorf("fakeclaude was called %d time(s) with no claude on PATH", len(calls))
	}
	if b, err := os.ReadFile(desktopConfigPath(s.Harness)); err != nil || !strings.Contains(string(b), exe) ||
		!strings.Contains(string(b), "/opt/other/bin/server") {
		t.Errorf("the Desktop config was not merged (err %v):\n%s", err, b)
	}
	if _, err := os.Stat(skillPath(s.Harness)); err != nil {
		t.Errorf("the skill was not written: %v", err)
	}
	if _, err := os.Stat(zipPath(s.Harness)); err != nil {
		t.Errorf("the skill zip was not written: %v", err)
	}
}
