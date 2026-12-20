package purge

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// EnvClaudeProjects overrides Claude Code's projects folder for ClaudeTranscripts (tests set it).
const EnvClaudeProjects = "WAVEGO_CLAUDE_PROJECTS"

// maxProjectName is the longest project folder name Claude Code writes as is; a longer one is cut to this
// length and given a hash suffix, which projectDirs matches by the cut prefix.
const maxProjectName = 200

// ClaudeProjectsRoot is Claude Code's projects folder: $WAVEGO_CLAUDE_PROJECTS, else
// $CLAUDE_CONFIG_DIR/projects, else ~/.claude/projects. It is "" when none can be told.
func ClaudeProjectsRoot() string {
	if v := os.Getenv(EnvClaudeProjects); v != "" {
		return v
	}
	if v := os.Getenv("CLAUDE_CONFIG_DIR"); v != "" {
		return filepath.Join(v, "projects")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".claude", "projects")
}

// ProjectName is the name Claude Code gives the project folder of the working directory dir: the absolute
// path with every character that is not an ASCII letter or digit replaced by "-". So /home/user/example-app
// is -home-user-example-app and /home/user/.config/x_y is -home-user--config-x-y. The rule was read off the
// folder names Claude Code wrote on a real machine (names only: every one is made of letters, digits and "-",
// with "/" and "." both turned into "-").
func ProjectName(dir string) string {
	b := []byte(dir)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			b[i] = '-'
		}
	}
	return string(b)
}

// ClaudeTranscripts deletes Claude Code's own transcript files for the sessions of a finished run.
// dirs are the working directories the sessions ran in (worktrees and the main checkout).
// projectsRoot is Claude Code's projects folder; "" means $WAVEGO_CLAUDE_PROJECTS, else the default under
// the user's home.
//
// Only regular files named <session id>.jsonl directly in the project folders of dirs are removed. A folder is
// never removed, a file with any other name stays, and a missing folder is not an error.
func ClaudeTranscripts(projectsRoot string, dirs []string, sessionIDs []string) (files int, bytes int64, err error) {
	var errs []error
	for _, it := range claudeFiles(projectsRoot, dirs, sessionIDs) {
		if rerr := os.Remove(it.path); rerr != nil {
			if !errors.Is(rerr, fs.ErrNotExist) {
				errs = append(errs, rerr)
			}
			continue
		}
		files++
		bytes += it.size
	}
	return files, bytes, errors.Join(errs...)
}

// claudeFiles lists the transcript files ClaudeTranscripts removes, with their sizes.
func claudeFiles(projectsRoot string, dirs []string, sessionIDs []string) []item {
	if projectsRoot == "" {
		projectsRoot = ClaudeProjectsRoot()
	}
	if projectsRoot == "" {
		return nil
	}
	ids := map[string]bool{}
	var order []string
	for _, id := range sessionIDs {
		if validID(id) && !ids[id] {
			ids[id] = true
			order = append(order, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var out []item
	for _, folder := range projectDirs(projectsRoot, dirs) {
		for _, id := range order {
			p := filepath.Join(folder, id+".jsonl")
			fi, lerr := os.Lstat(p)
			if lerr != nil || !fi.Mode().IsRegular() {
				continue
			}
			out = append(out, item{path: p, size: fi.Size()})
		}
	}
	return out
}

// validID reports whether id can only name a file directly inside a folder.
func validID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, `/\`) && !strings.ContainsRune(id, 0)
}

// projectDirs returns the existing project folders under root of the working directories dirs, each once.
// A directory reached through a symbolic link counts under both its paths.
func projectDirs(root string, dirs []string) []string {
	names := map[string]bool{}
	for _, d := range dirs {
		if strings.TrimSpace(d) == "" {
			continue
		}
		abs, err := filepath.Abs(d)
		if err != nil {
			continue
		}
		names[ProjectName(abs)] = true
		if real, err := filepath.EvalSymlinks(abs); err == nil {
			names[ProjectName(real)] = true
		}
	}
	var long []string
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if seen[p] {
			return
		}
		if fi, err := os.Lstat(p); err == nil && fi.IsDir() {
			seen[p] = true
			out = append(out, p)
		}
	}
	for n := range names {
		if len(n) > maxProjectName {
			long = append(long, n[:maxProjectName]+"-")
			continue
		}
		add(filepath.Join(root, n))
	}
	if len(long) > 0 {
		entries, _ := os.ReadDir(root)
		for _, e := range entries {
			for _, pre := range long {
				if e.IsDir() && strings.HasPrefix(e.Name(), pre) {
					add(filepath.Join(root, e.Name()))
				}
			}
		}
	}
	return out
}

// runSessions returns the working directories and session ids of a run: the main checkout and every package's
// worktree, and every session id the state or a session.started event names.
func runSessions(repo core.Repo, run core.Run, st core.RunState) (dirs, ids []string) {
	dirs = append(dirs, repo.Root())
	seenID := map[string]bool{}
	addID := func(id string) {
		if id != "" && !seenID[id] {
			seenID[id] = true
			ids = append(ids, id)
		}
	}
	for _, b := range st.Batches {
		for _, p := range b.Packages {
			if st.Prefix != "" {
				dirs = append(dirs, repo.WorktreePath(st.Prefix, p.ID))
			}
			addID(p.Session.SessionID)
		}
		if b.Integration != nil {
			addID(b.Integration.SessionID)
		}
	}
	events, _ := run.Events()
	for _, e := range events {
		var d core.SessionStartedData
		if e.Type == core.EvSessionStarted && e.Decode(&d) == nil {
			addID(d.SessionID)
		}
	}
	return dirs, ids
}
