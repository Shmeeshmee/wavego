package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/setup"
)

// TestSetupFlags: every flag of SPEC Q2 reaches the options.
func TestSetupFlags(t *testing.T) {
	var got setup.Options
	old := runSetup
	runSetup = func(_ *cobra.Command, o setup.Options) error { got = o; return nil }
	t.Cleanup(func() { runSetup = old })
	_, errOut, code := run(t, "setup", "--allow", "/r", "--parent", "--no-code", "--no-desktop", "--no-skill",
		"--desktop-config", "/d.json", "--skill-zip", "/s.zip", "--dry-run")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if got.Allow != "/r" || !got.Parent || !got.NoCode || !got.NoDesktop || !got.NoSkill ||
		got.DesktopConfig != "/d.json" || got.SkillZip != "/s.zip" || !got.DryRun {
		t.Errorf("options %+v", got)
	}
	if _, _, code := run(t, "setup", "extra"); code != 2 {
		t.Errorf("setup with an argument: exit %d, want 2", code)
	}
}

// TestSetupDryRun: wavego setup --dry-run runs on a machine of fakes and prints one line per step and a last
// line. git, claude and gh are scripts on a PATH of their own; the home folders are temporary.
func TestSetupDryRun(t *testing.T) {
	bin, home := t.TempDir(), t.TempDir()
	for _, name := range []string{"git", "claude", "gh"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("WAVEGO_CONFIG", filepath.Join(home, "config.toml"))
	out, errOut, code := run(t, "setup", "--dry-run")
	if code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "fix:") {
			lines = append(lines, l)
		}
	}
	steps := []string{"wavego", "git", "claude", "gh", "allow", "claude code mcp", "claude desktop mcp",
		"skill (claude code)", "skill zip"}
	if len(lines) != len(steps)+1 {
		t.Fatalf("%d lines, want %d:\n%s", len(lines), len(steps)+1, out)
	}
	for i, s := range steps {
		if !strings.Contains(lines[i], "  "+s+" ") {
			t.Errorf("line %d %q is not the step %s", i, lines[i], s)
		}
	}
	if ents, _ := os.ReadDir(home); len(ents) != 0 {
		t.Errorf("the dry run wrote into the home folder: %v", ents)
	}
}

// TestSetupExitsOneOnFailedStep: with git missing, wavego setup prints every step and exits 1.
func TestSetupExitsOneOnFailedStep(t *testing.T) {
	bin, home := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("WAVEGO_CONFIG", filepath.Join(home, "config.toml"))
	out, errOut, code := run(t, "setup", "--dry-run")
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s%s", code, out, errOut)
	}
	if !strings.Contains(out, "failed   git") || !strings.Contains(out, "skill zip") {
		t.Errorf("output:\n%s", out)
	}
}
