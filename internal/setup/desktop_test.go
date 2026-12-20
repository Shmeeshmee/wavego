package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const testExe = "/opt/wavego/wavego"

// desktopOpts gives options for the desktop step with a temporary home.
func desktopOpts(t *testing.T) Options {
	t.Helper()
	home := t.TempDir()
	return Options{Exe: testExe, Home: home, ConfigHome: filepath.Join(home, ".config"), Now: fixedNow}
}

// claudeDir creates the Claude Desktop folder under o.ConfigHome and returns the config file's path.
func claudeDir(t *testing.T, o Options) string {
	t.Helper()
	dir := filepath.Join(o.ConfigHome, "Claude")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "claude_desktop_config.json")
}

func writeFile(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	// An old modification time, so a rewrite would show.
	old := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
}

func decode(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("invalid JSON %q: %v", b, err)
	}
	return m
}

// assertUntouched fails unless p still holds want with its old modification time.
func assertUntouched(t *testing.T, p, want string, mtime time.Time) {
	t.Helper()
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("%s changed:\n%s", p, got)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.ModTime().Equal(mtime) {
		t.Errorf("modification time of %s changed: %v, want %v", p, fi.ModTime(), mtime)
	}
}

func mtimeOf(t *testing.T, p string) time.Time {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.ModTime()
}

// TestDesktopNoClaudeFolder: without a Claude folder the step is skipped, names the flag, and creates nothing.
func TestDesktopNoClaudeFolder(t *testing.T) {
	o := desktopOpts(t)
	s := stepDesktop(o)
	if s.Status != Skipped || s.Detail != "Claude Desktop not found" || !strings.Contains(s.Fix, "--desktop-config") {
		t.Errorf("got %+v", s)
	}
	if _, err := os.Stat(o.ConfigHome); !os.IsNotExist(err) {
		t.Errorf("%s was created", o.ConfigHome)
	}
}

// TestDesktopNoDesktop: --no-desktop skips the step.
func TestDesktopNoDesktop(t *testing.T) {
	o := desktopOpts(t)
	p := claudeDir(t, o)
	o.NoDesktop = true
	if s := stepDesktop(o); s.Status != Skipped {
		t.Errorf("got %+v", s)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("%s was created", p)
	}
}

// TestDesktopDefaultConfigHome: without ConfigHome the folder is Home/.config/Claude.
func TestDesktopDefaultConfigHome(t *testing.T) {
	o := desktopOpts(t)
	p := claudeDir(t, o)
	o.ConfigHome = ""
	if s := stepDesktop(o); s.Status != Changed {
		t.Fatalf("got %+v", s)
	}
	if _, err := os.Stat(p); err != nil {
		t.Error(err)
	}
}

// TestDesktopCreatesMissingFile: a missing file in an existing folder is created with only wavego, and the
// second run is ok.
func TestDesktopCreatesMissingFile(t *testing.T) {
	o := desktopOpts(t)
	p := claudeDir(t, o)
	s := stepDesktop(o)
	if s.Status != Changed || !strings.Contains(s.Detail, "restart Claude Desktop") || strings.Contains(s.Detail, "backup") {
		t.Fatalf("got %+v", s)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"mcpServers\": {\n    \"wavego\": {\n      \"command\": \"" + testExe + "\",\n      \"args\": [\n        \"mcp\"\n      ]\n    }\n  }\n}\n"
	if string(b) != want {
		t.Errorf("got\n%s\nwant\n%s", b, want)
	}
	assertOnly(t, filepath.Dir(p), "claude_desktop_config.json")
	if s := stepDesktop(o); s.Status != OK {
		t.Errorf("second run: %+v", s)
	}
}

// TestDesktopKeepsOthers: other top-level keys and other servers are kept, wavego is added, and the old file
// is backed up.
func TestDesktopKeepsOthers(t *testing.T) {
	o := desktopOpts(t)
	p := claudeDir(t, o)
	orig := `{"globalShortcut": "Ctrl+Space", "mcpServers": {"other": {"command": "/bin/other", "args": ["x"], "env": {"K": "V"}}}, "z": [1, 2]}`
	writeFile(t, p, orig)
	s := stepDesktop(o)
	backup := p + ".bak-20260304-050607"
	if s.Status != Changed || !strings.Contains(s.Detail, "restart Claude Desktop") || !strings.Contains(s.Detail, backup) {
		t.Fatalf("got %+v", s)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(b), "}\n") || !strings.Contains(string(b), "\n  \"") {
		t.Errorf("not 2-space indented with a trailing newline:\n%s", b)
	}
	want := decode(t, []byte(orig))
	want["mcpServers"].(map[string]any)["wavego"] = map[string]any{"command": testExe, "args": []any{"mcp"}}
	if got := decode(t, b); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
	bak, err := os.ReadFile(backup)
	if err != nil || string(bak) != orig {
		t.Errorf("backup %q, %v", bak, err)
	}
	assertOnly(t, filepath.Dir(p), "claude_desktop_config.json", "claude_desktop_config.json.bak-20260304-050607")
}

// TestDesktopReplacesOtherPath: a wavego entry with another path is replaced, other servers kept.
func TestDesktopReplacesOtherPath(t *testing.T) {
	o := desktopOpts(t)
	p := claudeDir(t, o)
	writeFile(t, p, `{"mcpServers": {"wavego": {"command": "/old/wavego", "args": ["mcp"]}, "other": {"command": "o"}}}`)
	if s := stepDesktop(o); s.Status != Changed {
		t.Fatalf("got %+v", s)
	}
	b, _ := os.ReadFile(p)
	srv := decode(t, b)["mcpServers"].(map[string]any)
	if srv["wavego"].(map[string]any)["command"] != testExe || srv["other"] == nil {
		t.Errorf("got %s", b)
	}
}

// TestDesktopEqualUntouched: an equal entry gives ok and leaves the file's bytes and time as they were.
func TestDesktopEqualUntouched(t *testing.T) {
	o := desktopOpts(t)
	p := claudeDir(t, o)
	orig := `{"mcpServers":{"other":{"command":"o"},"wavego":{"args":["mcp"],"command":"` + testExe + `"}},"a":1}`
	writeFile(t, p, orig)
	mt := mtimeOf(t, p)
	if s := stepDesktop(o); s.Status != OK {
		t.Errorf("got %+v", s)
	}
	assertUntouched(t, p, orig, mt)
	assertOnly(t, filepath.Dir(p), "claude_desktop_config.json")
}

// TestDesktopInvalid: invalid JSON or a non-object mcpServers fails and leaves the file untouched.
func TestDesktopInvalid(t *testing.T) {
	for name, orig := range map[string]string{
		"invalid JSON":       `{"mcpServers": {`,
		"not an object":      `[1, 2]`,
		"servers a list":     `{"mcpServers": []}`,
		"servers a string":   `{"mcpServers": "x"}`,
		"servers null":       `{"mcpServers": null}`,
		"top-level null":     `null`,
		"empty file content": ``,
	} {
		t.Run(name, func(t *testing.T) {
			o := desktopOpts(t)
			p := claudeDir(t, o)
			writeFile(t, p, orig)
			mt := mtimeOf(t, p)
			s := stepDesktop(o)
			if s.Status != Failed || !strings.Contains(s.Fix, "repair") || !strings.Contains(s.Fix, "--desktop-config") {
				t.Errorf("got %+v", s)
			}
			assertUntouched(t, p, orig, mt)
			assertOnly(t, filepath.Dir(p), "claude_desktop_config.json")
		})
	}
}

// TestDesktopConfigFlag: --desktop-config is used even when no Claude folder exists, and the default file is
// not touched.
func TestDesktopConfigFlag(t *testing.T) {
	o := desktopOpts(t)
	o.DesktopConfig = filepath.Join(t.TempDir(), "sub", "desktop.json")
	s := stepDesktop(o)
	if s.Status != Changed {
		t.Fatalf("got %+v", s)
	}
	b, err := os.ReadFile(o.DesktopConfig)
	if err != nil {
		t.Fatal(err)
	}
	if decode(t, b)["mcpServers"].(map[string]any)["wavego"] == nil {
		t.Errorf("got %s", b)
	}
	if _, err := os.Stat(filepath.Join(o.ConfigHome, "Claude")); !os.IsNotExist(err) {
		t.Error("the Claude folder was created")
	}

	// With a Claude folder too, the flag wins.
	def := claudeDir(t, o)
	writeFile(t, o.DesktopConfig, `{"x": true}`)
	if s := stepDesktop(o); s.Status != Changed || !strings.Contains(s.Detail, o.DesktopConfig) {
		t.Errorf("got %+v", s)
	}
	if _, err := os.Stat(def); !os.IsNotExist(err) {
		t.Errorf("%s was written", def)
	}
}

// TestDesktopDryRun: --dry-run says what would change and writes nothing.
func TestDesktopDryRun(t *testing.T) {
	o := desktopOpts(t)
	o.DryRun = true
	p := claudeDir(t, o)

	s := stepDesktop(o)
	if s.Status != Changed || !strings.HasPrefix(s.Detail, "would change: ") {
		t.Errorf("missing file: %+v", s)
	}
	assertOnly(t, filepath.Dir(p))

	orig := `{"mcpServers": {"other": {"command": "o"}}}`
	writeFile(t, p, orig)
	mt := mtimeOf(t, p)
	s = stepDesktop(o)
	if s.Status != Changed || !strings.HasPrefix(s.Detail, "would change: ") {
		t.Errorf("existing file: %+v", s)
	}
	assertUntouched(t, p, orig, mt)
	assertOnly(t, filepath.Dir(p), "claude_desktop_config.json")

	o.DesktopConfig = filepath.Join(t.TempDir(), "sub", "d.json")
	stepDesktop(o)
	if _, err := os.Stat(filepath.Dir(o.DesktopConfig)); !os.IsNotExist(err) {
		t.Error("dry run created the --desktop-config folder")
	}
}

// TestDesktopKeepsMode: a rewritten file keeps its permissions; a new one is private.
func TestDesktopKeepsMode(t *testing.T) {
	o := desktopOpts(t)
	p := claudeDir(t, o)
	stepDesktop(o)
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Errorf("new file mode %v", fi.Mode().Perm())
	}
	writeFile(t, p, `{}`)
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	stepDesktop(o)
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o644 {
		t.Errorf("rewritten file mode %v", fi.Mode().Perm())
	}
}
