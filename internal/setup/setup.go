// Package setup is wavego setup: it makes a machine ready to drive wavego from a chat, one step after another,
// and prints one line per step in doctor's format.
package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/mcp"
)

// Status is the outcome of a step.
type Status string

// The outcomes of a step.
const (
	OK      Status = "ok"
	Changed Status = "changed"
	Skipped Status = "skipped"
	Failed  Status = "failed"
)

// Step is one line of setup's output.
type Step struct {
	Name   string // as in SPEC Q2's table
	Status Status
	Detail string
	Fix    string // printed as an indented "fix:" line when not empty
}

// Execer runs an external command; tests pass a fake.
type Execer interface {
	Run(ctx context.Context, name string, args ...string) (stdout, stderr []byte, exitCode int, err error)
}

// Options is what setup needs to know; the command line fills it.
type Options struct {
	Exe           string // absolute path of the running wavego, symlinks resolved
	Home          string // the user's home; tests give a temp folder
	ConfigHome    string // $XDG_CONFIG_HOME, or Home/.config
	WavegoHome    string
	Cwd           string
	Allow         string
	Parent        bool
	NoCode        bool
	NoDesktop     bool
	NoSkill       bool
	DesktopConfig string
	SkillZip      string // default WavegoHome/wavego-skill.zip
	DryRun        bool
	Now           func() time.Time
	Exec          Execer
	LookPath      func(string) (string, error)
	ConfigPath    string // wavego's config.toml, for the allow step
}

// OSExec runs commands with os/exec.
type OSExec struct{}

// Run runs name with args and returns its output and exit code; err is set only when it could not run.
func (OSExec) Run(ctx context.Context, name string, args ...string) (stdout, stderr []byte, exitCode int, err error) {
	var o, e bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = &o, &e
	err = cmd.Run()
	var xe *exec.ExitError
	if errors.As(err, &xe) {
		return o.Bytes(), e.Bytes(), xe.ExitCode(), nil
	}
	if err != nil {
		return o.Bytes(), e.Bytes(), -1, err
	}
	return o.Bytes(), e.Bytes(), 0, nil
}

// defaults fills the options a caller left empty.
func (o Options) defaults() Options {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Exec == nil {
		o.Exec = OSExec{}
	}
	if o.LookPath == nil {
		o.LookPath = exec.LookPath
	}
	if o.ConfigHome == "" && o.Home != "" {
		o.ConfigHome = filepath.Join(o.Home, ".config")
	}
	if o.SkillZip == "" && o.WavegoHome != "" {
		o.SkillZip = filepath.Join(o.WavegoHome, "wavego-skill.zip")
	}
	return o
}

// Run runs every step in order, prints each with Print, and returns them. Every step runs even after one
// failed. The error is non-nil only when at least one step failed.
func Run(ctx context.Context, o Options, w io.Writer) ([]Step, error) {
	o = o.defaults()
	var steps []Step
	add := func(s ...Step) {
		for _, x := range s {
			Print(w, x)
			steps = append(steps, x)
		}
	}
	add(stepWavego(o))
	add(stepGit(o))
	add(stepClaude(o))
	add(stepGh(ctx, o))
	add(stepAllow(o))
	add(stepCode(ctx, o))
	add(stepDesktop(o))
	add(stepSkill(o)...)
	failed := 0
	for _, s := range steps {
		if s.Status == Failed {
			failed++
		}
	}
	fmt.Fprintln(w, nextLine(o, steps))
	if failed > 0 {
		return steps, fmt.Errorf("%d step(s) of setup failed", failed)
	}
	return steps, nil
}

// nextLine is the last line of setup's output: what to do next.
func nextLine(o Options, steps []Step) string {
	if o.DryRun {
		return "dry run: nothing was changed; run wavego setup without --dry-run to make these changes"
	}
	for _, s := range steps {
		if s.Name == "claude desktop mcp" && s.Status == Changed {
			return "next: restart Claude Desktop, then ask the chat for a plan; or wavego init docs/demo in the terminal"
		}
	}
	return "next: ask the chat for a plan; or wavego init docs/demo in the terminal"
}

// Print writes one step in doctor's line format, and its fix on an indented line.
func Print(w io.Writer, s Step) {
	fmt.Fprintf(w, "%-7s  %-19s  %s\n", s.Status, s.Name, s.Detail)
	if s.Fix != "" {
		fmt.Fprintf(w, "%-7s  fix: %s\n", "", s.Fix)
	}
}

// stepWavego reports the running binary and whether its folder is on PATH.
func stepWavego(o Options) Step {
	s := Step{Name: "wavego"}
	if o.Exe == "" {
		s.Status, s.Detail = Failed, "the path of the running binary is unknown"
		return s
	}
	s.Status, s.Detail = OK, o.Exe
	if !onPath(filepath.Dir(o.Exe)) {
		s.Detail += " (warning: " + filepath.Dir(o.Exe) + " is not on PATH)"
		s.Fix = "add " + filepath.Dir(o.Exe) + " to PATH"
	}
	return s
}

// onPath reports whether dir is one of PATH's folders.
func onPath(dir string) bool {
	for _, p := range filepath.SplitList(os.Getenv("PATH")) {
		if p != "" && filepath.Clean(p) == filepath.Clean(dir) {
			return true
		}
	}
	return false
}

// stepGit finds git.
func stepGit(o Options) Step {
	if p, err := o.LookPath("git"); err == nil {
		return Step{Name: "git", Status: OK, Detail: p}
	}
	return Step{Name: "git", Status: Failed, Detail: "git is not on PATH", Fix: "install git"}
}

// stepClaude finds the Claude Code CLI.
func stepClaude(o Options) Step {
	if p, err := o.LookPath("claude"); err == nil {
		return Step{Name: "claude", Status: OK, Detail: p}
	}
	return Step{Name: "claude", Status: Failed, Detail: "the Claude Code CLI (claude) is not on PATH",
		Fix: "install Claude Code (docs/SETUP.md), then run claude once to log in"}
}

// stepGh finds gh and whether it is signed in; only pull requests need it.
func stepGh(ctx context.Context, o Options) Step {
	s := Step{Name: "gh"}
	p, err := o.LookPath("gh")
	if err != nil {
		s.Status, s.Detail = Skipped, "gh is not on PATH; only pull requests need it"
		s.Fix = "install the GitHub CLI (gh), then gh auth login"
		return s
	}
	_, stderr, code, err := o.Exec.Run(ctx, p, "auth", "status")
	if err != nil || code != 0 {
		s.Status, s.Detail = Skipped, "gh is not signed in; only pull requests need it"
		if line := lastLine(stderr); line != "" {
			s.Detail += " (" + line + ")"
		}
		s.Fix = "gh auth login"
		return s
	}
	s.Status, s.Detail = OK, p+", signed in"
	return s
}

// stepAllow adds a repository, or with --parent a folder of them, to the MCP server's allow list in [mcp] of
// wavego's config file, with config.SetMCP as wavego allow does. Without --allow it takes the git repository
// the working directory is in; with neither it is skipped.
func stepAllow(o Options) Step {
	s := Step{Name: "allow"}
	target := o.Allow
	if target == "" {
		if o.Parent {
			s.Status, s.Detail = Failed, "--parent needs the folder of repositories in --allow"
			s.Fix = "wavego setup --allow <folder> --parent"
			return s
		}
		if target = repoOf(o.Cwd); target == "" {
			s.Status, s.Detail = Skipped, "not inside a git repository and no --allow"
			s.Fix = "wavego allow <repository>, or wavego allow --parent <folder of repositories>"
			return s
		}
	} else if !filepath.IsAbs(target) && o.Cwd != "" {
		target = filepath.Join(o.Cwd, target)
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		s.Status, s.Detail = Failed, err.Error()
		return s
	}
	abs = filepath.Clean(abs)
	key, verb := "mcp.allow_repos", "wavego allow "+shellQuote(abs)
	if o.Parent {
		key, verb = "mcp.allow_parents", "wavego allow --parent "+shellQuote(abs)
	}
	if o.ConfigPath == "" {
		s.Status, s.Detail, s.Fix = Failed, "no config file: set WAVEGO_CONFIG", verb
		return s
	}
	if o.Parent {
		if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
			s.Status, s.Detail, s.Fix = Failed, abs+" is not a folder", "wavego setup --allow <folder> --parent"
			return s
		}
	} else if _, err := os.Lstat(filepath.Join(abs, ".git")); err != nil {
		s.Status, s.Detail = Failed, abs+" is not a git repository"
		s.Fix = "give a repository to --allow, or add --parent for a folder of them"
		return s
	}
	cfg, err := config.LoadFile(o.ConfigPath)
	if err != nil {
		s.Status, s.Detail, s.Fix = Failed, err.Error(), verb
		return s
	}
	repos, parents := cfg.MCP.AllowRepos, cfg.MCP.AllowParents
	switch {
	case o.Parent && hasPath(parents, abs):
		s.Status, s.Detail = OK, abs+" is already an allowed parent folder"
		return s
	case !o.Parent && hasPath(repos, abs):
		s.Status, s.Detail = OK, abs+" is already allowed"
		return s
	case !o.Parent && mcp.Allowed(cfg.MCP, abs):
		s.Status, s.Detail = OK, abs+" is already allowed through its parent folder"
		return s
	}
	if o.Parent {
		parents = append(append([]string{}, parents...), abs)
	} else {
		repos = append(append([]string{}, repos...), abs)
	}
	if o.DryRun {
		s.Status, s.Detail = Changed, "would change: add "+abs+" to "+key+" in "+o.ConfigPath
		return s
	}
	backup, err := backupConfig(o)
	if err == nil {
		err = config.SetMCP(o.ConfigPath, repos, parents)
	}
	if err != nil {
		s.Status, s.Detail, s.Fix = Failed, err.Error(), verb
		return s
	}
	s.Status, s.Detail = Changed, "added "+abs+" to "+key+" in "+o.ConfigPath
	if backup != "" {
		s.Detail += " (backup " + backup + ")"
	}
	return s
}

// backupConfig copies wavego's config file, when it exists, to <file>.bak-<time> before the allow step
// rewrites it (SPEC Q3), and makes its folder when it is missing. Returns the backup path or "".
func backupConfig(o Options) (string, error) {
	path := o.ConfigPath
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	old, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", os.MkdirAll(filepath.Dir(path), 0o755)
	}
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	backup := path + ".bak-" + now().Format("20060102-150405")
	if err := writeAtomic(filepath.Dir(path), backup, old, fi.Mode().Perm()); err != nil {
		return "", fmt.Errorf("back up %s: %w", path, err)
	}
	return backup, nil
}

// repoOf returns the top folder of the git repository dir is in (the nearest folder up holding a .git entry),
// or "" when there is none.
func repoOf(dir string) string {
	if dir == "" {
		return ""
	}
	d, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	for {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		up := filepath.Dir(d)
		if up == d {
			return ""
		}
		d = up
	}
}

// hasPath reports whether list holds p, compared as the MCP server compares paths.
func hasPath(list []string, p string) bool {
	n := mcp.Norm(p)
	for _, x := range list {
		if mcp.Norm(x) == n {
			return true
		}
	}
	return false
}

// lastLine returns the last non-empty line of b.
func lastLine(b []byte) string {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// backupAndWrite writes data atomically; when path exists it first copies it to
// path+".bak-"+o.Now().Format("20060102-150405"). Returns the backup path or "".
func backupAndWrite(o Options, path string, data []byte, mode os.FileMode) (backup string, err error) {
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	dir := filepath.Dir(path)
	if old, err := os.ReadFile(path); err == nil {
		fi, err := os.Stat(path)
		if err != nil {
			return "", err
		}
		backup = path + ".bak-" + now().Format("20060102-150405")
		if err := writeAtomic(dir, backup, old, fi.Mode().Perm()); err != nil {
			return "", fmt.Errorf("back up %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := writeAtomic(dir, path, data, mode); err != nil {
		return backup, err
	}
	return backup, nil
}

// writeAtomic writes data to a temporary file in dir, then renames it to path.
func writeAtomic(dir, path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // a no-op after the rename
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
