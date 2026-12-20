// Package store keeps run folders, events, the run history and retention under $WAVEGO_HOME
// (docs/DESIGN.md, "Events and state").
//
// events.jsonl in each run folder is the truth about a run while its folder exists. history.jsonl holds one
// summary line per ended run (HistoryLine) and outlives the folder; projects.json holds the project names.
// There is no database: `gc --reindex` rebuilds history.jsonl from the folders.
package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// Options tune a store; zero fields take the defaults.
type Options struct {
	Clock      core.Clock   // default: the real clock
	Logger     *slog.Logger // warnings (a skipped line, a failed history write); default slog.Default()
	ReadDays   int          // a read run's folder is removed this many days after it ended; default 7
	UnreadDays int          // an unread run's folder is removed this many days after it ended; default 30
	// Merged reports whether the pull request at url, opened from repo, is merged. Nil: never merged.
	Merged func(repo, url string) (bool, error)
	// HasRemote reports whether repo has a remote; GC never asks Merged about a repository without one.
	// Nil: every repository has one.
	HasRemote func(repo string) bool
	// NoSync skips the fsync of every event and history line. For tests and seeds only.
	NoSync bool
	// Transcripts is the purge.transcripts setting ("finish", "read" or "keep"). With "read", GC removes the
	// session files of every ended run that was read, through PurgeTranscripts.
	Transcripts string
	// PurgeTranscripts removes the session files of one ended run (purge.Transcripts). Nil: GC removes none.
	// core.ErrNotImplemented from it means there is nothing to do.
	PurgeTranscripts func(run core.Run, st core.RunState) (files int, bytes int64, err error)
}

// Store is the store under one $WAVEGO_HOME. It implements core.Store.
type Store struct {
	home  string
	opt   Options
	cache *historyCache // history.jsonl as last read
}

var _ core.Store = (*Store)(nil)

// Open opens (creating if needed) the store in home.
func Open(home string) (core.Store, error) {
	s, err := OpenWith(home, Options{})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// oldFiles are the v1 database files; they are deleted when found (nothing is migrated).
var oldFiles = []string{"wavego.db", "wavego.db-wal", "wavego.db-shm", "wavego.db-journal"}

// OpenWith opens (creating if needed) the store in home with the given options.
func OpenWith(home string, opt Options) (*Store, error) {
	if home == "" {
		return nil, errors.New("store: no home folder; set WAVEGO_HOME")
	}
	if opt.Clock == nil {
		opt.Clock = core.RealClock{}
	}
	if opt.Logger == nil {
		opt.Logger = slog.Default()
	}
	if opt.ReadDays == 0 {
		opt.ReadDays = 7
	}
	if opt.UnreadDays == 0 {
		opt.UnreadDays = 30
	}
	if err := os.MkdirAll(filepath.Join(home, "projects"), 0o755); err != nil {
		return nil, fmt.Errorf("create the wavego home %s: %w; check its permissions or set WAVEGO_HOME", home, err)
	}
	for _, f := range oldFiles {
		if err := os.Remove(filepath.Join(home, f)); err != nil && !errors.Is(err, os.ErrNotExist) {
			opt.Logger.Warn("remove an old database file failed", "file", f, "err", err)
		}
	}
	return &Store{home: home, opt: opt, cache: &historyCache{}}, nil
}

// Home returns the folder the store lives in.
func (s *Store) Home() string { return s.home }

// Close releases the store. It holds nothing open between calls, so it never fails.
func (s *Store) Close() error { return nil }

// runFile is run.json: the run's frozen inputs.
type runFile struct {
	ID      string            `json:"id"`
	Created time.Time         `json:"created"`
	Project string            `json:"project"`
	Repo    string            `json:"repo"`
	PlanDir string            `json:"plan_dir"`
	Prefix  string            `json:"prefix"`
	Feature string            `json:"feature"`
	Plan    *core.Plan        `json:"plan,omitempty"`
	Options map[string]string `json:"options,omitempty"`
	// PlanKind and PlanName say where the plan came from (v1.9): "repo" or "store", and the folder or the stored
	// plan's name; older run.json files have neither, which means a repository plan.
	PlanKind string `json:"plan_kind,omitempty"`
	PlanName string `json:"plan_name,omitempty"`
}

func (s *Store) runDir(project, id string) string {
	return filepath.Join(s.home, "projects", project, "runs", id)
}

// CreateRun makes a new run folder with run.json and an empty events.jsonl.
// An empty Project is derived from Repo by the project name rule (ProjectName).
func (s *Store) CreateRun(m RunMeta) (core.Run, error) {
	if m.Prefix == "" {
		return nil, errors.New("create run: no prefix; the plan's RUN.tsv must name one")
	}
	if m.Repo != "" {
		if abs, err := filepath.Abs(m.Repo); err == nil {
			m.Repo = abs
		}
	}
	if m.Project == "" {
		if m.Repo == "" {
			return nil, errors.New("create run: neither a project nor a repository was given")
		}
		p, err := s.ProjectName(m.Repo)
		if err != nil {
			return nil, err
		}
		m.Project = p
	}
	if strings.ContainsAny(m.Project, `/\`) || m.Project == "." || m.Project == ".." {
		return nil, fmt.Errorf("create run: project name %q is not a folder name", m.Project)
	}
	now := s.opt.Clock.Now()
	base := m.Prefix + "-" + now.Local().Format("20060102-150405")
	if err := os.MkdirAll(filepath.Join(s.home, "projects", m.Project, "runs"), 0o755); err != nil {
		return nil, fmt.Errorf("create run folder: %w; check the permissions of %s", err, s.home)
	}
	var id, dir string
	for n := 1; ; n++ {
		id = base
		if n > 1 {
			id = base + "-" + strconv.Itoa(n)
		}
		if s.idTaken(id) {
			continue
		}
		dir = s.runDir(m.Project, id)
		err := os.Mkdir(dir, 0o755)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("create run folder %s: %w", dir, err)
		}
	}
	rf := runFile{ID: id, Created: now.UTC(), Project: m.Project, Repo: m.Repo, PlanDir: m.PlanDir,
		Prefix: m.Prefix, Feature: m.Feature, Plan: m.Plan, Options: m.Options,
		PlanKind: m.PlanKind, PlanName: m.PlanName}
	b, err := json.MarshalIndent(rf, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("create run: encode run.json: %w", err)
	}
	if err := writeFileSync(filepath.Join(dir, "run.json"), append(b, '\n')); err != nil {
		return nil, fmt.Errorf("create run: write run.json: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("create run: create events.jsonl: %w", err)
	}
	f.Close()
	if m.Repo != "" {
		if err := s.rememberProject(m.Project, m.Repo); err != nil {
			s.opt.Logger.Warn("record the project failed; `wavego gc --reindex` repairs it", "project", m.Project, "err", err)
		}
	}
	return &run{s: s, id: id, project: m.Project, dir: dir, endsNL: true}, nil
}

// RunMeta is core.RunMeta, named here for the store's callers.
type RunMeta = core.RunMeta

// idTaken reports whether a run id is in use in any project, by a folder or by a history line.
func (s *Store) idTaken(id string) bool {
	if m, _ := filepath.Glob(filepath.Join(s.home, "projects", "*", "runs", id)); len(m) > 0 {
		return true
	}
	h, _ := s.readHistory()
	_, ok := h.byID[id]
	return ok
}

// ProjectName returns the project of a repository: its folder name, or for a second repository with the same
// folder name, the name and "-" and 4 hex digits of a hash of its path. The choice is remembered in
// projects.json.
func (s *Store) ProjectName(repo string) (string, error) {
	if abs, err := filepath.Abs(repo); err == nil {
		repo = abs
	}
	if name, ok := nameOf(s.readProjects(), repo); ok {
		return name, nil
	}
	unlock, err := s.lock()
	if err != nil {
		return "", fmt.Errorf("look up the project of %s: %w", repo, err)
	}
	defer unlock()
	m := s.readProjects()
	if name, ok := nameOf(m, repo); ok {
		return name, nil
	}
	base := filepath.Base(repo)
	sum := sha256.Sum256([]byte(repo))
	for _, cand := range []string{base, base + "-" + hex.EncodeToString(sum[:])[:4]} {
		if _, taken := m[cand]; taken || !s.projectFolderFree(cand, repo) {
			continue
		}
		m[cand] = repo
		if err := s.writeProjects(m); err != nil {
			return "", fmt.Errorf("record the project of %s: %w", repo, err)
		}
		return cand, nil
	}
	return "", fmt.Errorf("no free project name for %s; rename the repository folder", repo)
}

func nameOf(m map[string]string, repo string) (string, bool) {
	for name, r := range m {
		if r == repo {
			return name, true
		}
	}
	return "", false
}

func (s *Store) projectsPath() string { return filepath.Join(s.home, "projects.json") }

// readProjects reads projects.json ({"<project>": "<repo path>"}); a missing or unreadable file is empty.
func (s *Store) readProjects() map[string]string {
	m := map[string]string{}
	b, err := os.ReadFile(s.projectsPath())
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			s.opt.Logger.Warn("read projects.json failed", "err", err)
		}
		return m
	}
	if err := json.Unmarshal(b, &m); err != nil {
		s.opt.Logger.Warn("projects.json does not decode; `wavego gc --reindex` rebuilds it", "err", err)
		return map[string]string{}
	}
	return m
}

// writeProjects replaces projects.json; the caller holds the lock.
func (s *Store) writeProjects(m map[string]string) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return s.replaceFile(s.projectsPath(), append(b, '\n'))
}

// rememberProject records name for repo unless the name or the repository is already known.
func (s *Store) rememberProject(name, repo string) error {
	if _, ok := nameOf(s.readProjects(), repo); ok {
		return nil
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	m := s.readProjects()
	if _, ok := m[name]; ok {
		return nil
	}
	if _, ok := nameOf(m, repo); ok {
		return nil
	}
	m[name] = repo
	return s.writeProjects(m)
}

// replaceFile writes b to path through a temporary file and a rename.
func (s *Store) replaceFile(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := writeFileSync(tmp, b); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// projectFolderFree reports whether a project folder is unused or holds runs of repo only (for a lost index).
func (s *Store) projectFolderFree(name, repo string) bool {
	runs, _ := filepath.Glob(filepath.Join(s.home, "projects", name, "runs", "*", "run.json"))
	for _, p := range runs {
		rf, err := readRunFile(filepath.Dir(p))
		if err == nil && rf.Repo != "" && rf.Repo != repo {
			return false
		}
	}
	return true
}

func readRunFile(dir string) (runFile, error) {
	var rf runFile
	b, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		return rf, err
	}
	if err := json.Unmarshal(b, &rf); err != nil {
		return rf, fmt.Errorf("%s/run.json: %w", dir, err)
	}
	return rf, nil
}

// OpenRun opens an existing run by id.
func (s *Store) OpenRun(id string) (core.Run, error) {
	r, err := s.openRun(id)
	if err != nil {
		return nil, err
	}
	return r, nil
}

// findRun returns the folder of a run and its project; "" when it has none.
func (s *Store) findRun(id string) (dir, project string) {
	if id == "" || strings.ContainsAny(id, `/\`) || strings.Contains(id, "*") {
		return "", ""
	}
	m, _ := filepath.Glob(filepath.Join(s.home, "projects", "*", "runs", id))
	for _, d := range m {
		if isDir(d) {
			return d, filepath.Base(filepath.Dir(filepath.Dir(d)))
		}
	}
	return "", ""
}

func (s *Store) openRun(id string) (*run, error) {
	if id == "" || strings.ContainsAny(id, `/\*?[`) {
		return nil, fmt.Errorf("%q is not a run id; see `wavego status --all` for the run ids", id)
	}
	dir, project := s.findRun(id)
	if dir == "" {
		return nil, fmt.Errorf("run %s has no folder in %s (unknown, or removed by gc); see `wavego status --all`", id, s.home)
	}
	r := &run{s: s, id: id, project: project, dir: dir}
	events, size, endsNL, err := r.read()
	if err != nil {
		return nil, err
	}
	r.size, r.seq, r.endsNL = size, lastSeq(events), endsNL
	return r, nil
}

func lastSeq(events []core.Event) int64 {
	var m int64
	for _, e := range events {
		if e.Seq > m {
			m = e.Seq
		}
	}
	return m
}

// gitDir returns the .git folder of a main checkout (following a "gitdir:" file).
func gitDir(repo string) string {
	g := filepath.Join(repo, ".git")
	if b, err := os.ReadFile(g); err == nil {
		if p, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "gitdir:"); ok {
			p = strings.TrimSpace(p)
			if !filepath.IsAbs(p) {
				p = filepath.Join(repo, p)
			}
			return p
		}
	}
	return g
}

func activePath(repo, prefix string) string {
	return filepath.Join(gitDir(repo), "wavego", prefix, "active")
}

// Active returns the run named in <repo>/.git/wavego/<prefix>/active; false when there is none.
func (s *Store) Active(repo, prefix string) (core.Run, bool, error) {
	b, err := os.ReadFile(activePath(repo, prefix))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read the active run of %s: %w", prefix, err)
	}
	id := strings.TrimSpace(string(b))
	if id == "" {
		return nil, false, nil
	}
	r, err := s.openRun(id)
	if err != nil {
		return nil, false, fmt.Errorf("the active run of %s: %w; remove %s if the run is gone", prefix, err, activePath(repo, prefix))
	}
	return r, true, nil
}

// SetActive records id as the active run of the repository's prefix.
func (s *Store) SetActive(repo, prefix, id string) error {
	p := activePath(repo, prefix)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return fmt.Errorf("record the active run: %w; is %s a git checkout?", err, repo)
	}
	tmp := p + ".tmp"
	if err := writeFileSync(tmp, []byte(id+"\n")); err != nil {
		return fmt.Errorf("record the active run: %w", err)
	}
	if err := os.Rename(tmp, p); err != nil {
		return fmt.Errorf("record the active run: %w", err)
	}
	return nil
}

// ClearActive removes the active run of the repository's prefix; no active run is not an error.
func (s *Store) ClearActive(repo, prefix string) error {
	err := os.Remove(activePath(repo, prefix))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("clear the active run: %w", err)
	}
	return nil
}

// activeID returns the id in the active file, or "".
func activeID(repo, prefix string) string {
	if repo == "" || prefix == "" {
		return ""
	}
	b, err := os.ReadFile(activePath(repo, prefix))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func writeFileSync(path string, b []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
