package planstore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// The layout of a project's plans:
//
//	projects/<project>/plans/<name>/       the plan's files, as a plan folder holds them
//	projects/<project>/plans/<name>.prev/  the version before the last put
//	projects/<project>/plans/.lock         taken shared to read, exclusive to change
//	projects/<project>/plans/.put-*        a plan being written, renamed into place when whole (tempPrefix)
//
// The put time is the modification time of the plan's folder, set when it is written.

const lockFile = ".lock"

// plansDir is the folder of project's stored plans.
func (s *Store) plansDir(project string) string {
	return filepath.Join(s.home, "projects", project, "plans")
}

// validProject checks a project name: one plain path element.
func validProject(project string) error {
	if project == "" || project == "." || project == ".." || strings.HasPrefix(project, ".") ||
		strings.ContainsAny(project, `/\`) || strings.ContainsRune(project, 0) {
		return fmt.Errorf("the project name %q cannot name a folder of the store; use the repository's name", project)
	}
	return nil
}

// lock takes the lock of project's plans, creating the folder when create is set. A missing folder without
// create gives a nil unlock and fs.ErrNotExist.
func (s *Store) lock(project string, exclusive, create bool) (func(), error) {
	dir := s.plansDir(project)
	if create {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create the plan store %s: %w", dir, err)
		}
	}
	f, err := os.OpenFile(filepath.Join(dir, lockFile), os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fs.ErrNotExist
		}
		return nil, fmt.Errorf("lock the plan store %s: %w", dir, err)
	}
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		f.Close()
		return nil, fmt.Errorf("lock the plan store %s: %w", dir, err)
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// Put replaces the plan project/name whole with files, after check finds no problem. The names of files are
// relative to the plan, in slash form. Problems with the files (SPEC §2 limits) and those check finds come back
// together, and then nothing is stored. The plan before is kept as <name>.prev, one generation. A nil check
// checks only the limits.
func (s *Store) Put(project, name string, files map[string][]byte, check func(core.PlanSource) []Problem) (Info, []Problem, error) {
	sizes := make(map[string]int64, len(files))
	for n, b := range files {
		sizes[n] = int64(len(b))
	}
	return s.put(project, name, files, sizes, check)
}

// put is Put with the sizes given apart, so that Import can name a file too large without reading it.
func (s *Store) put(project, name string, files map[string][]byte, sizes map[string]int64, check func(core.PlanSource) []Problem) (Info, []Problem, error) {
	if err := validProject(project); err != nil {
		return Info{}, nil, err
	}
	if err := ValidName(name); err != nil {
		return Info{}, nil, err
	}
	accepted, problems := checkLimits(sizes)
	dir := s.plansDir(project)
	final := filepath.Join(dir, name)
	src := &memSource{name: name, path: absPath(final), files: map[string][]byte{}}
	for _, n := range accepted {
		if b, ok := files[n]; ok {
			src.files[n] = b
		}
	}
	if check != nil {
		problems = append(problems, check(src)...)
	}
	if len(problems) > 0 {
		return Info{}, problems, nil
	}

	unlock, err := s.lock(project, true, true)
	if err != nil {
		return Info{}, nil, err
	}
	defer unlock()
	tmp, err := os.MkdirTemp(dir, tempPrefix+name+"-")
	if err != nil {
		return Info{}, nil, fmt.Errorf("write the plan %s: %w", name, err)
	}
	if err := writeFiles(tmp, src.files); err != nil {
		os.RemoveAll(tmp)
		return Info{}, nil, fmt.Errorf("write the plan %s: %w", name, err)
	}
	now := time.Now()
	if err := os.Chtimes(tmp, now, now); err != nil {
		os.RemoveAll(tmp)
		return Info{}, nil, fmt.Errorf("write the plan %s: %w", name, err)
	}
	prev := final + prevSuffix
	if err := os.RemoveAll(prev); err != nil {
		os.RemoveAll(tmp)
		return Info{}, nil, fmt.Errorf("remove the version before of %s: %w", name, err)
	}
	if err := os.Rename(final, prev); err != nil && !errors.Is(err, fs.ErrNotExist) {
		os.RemoveAll(tmp)
		return Info{}, nil, fmt.Errorf("keep the version before of %s: %w", name, err)
	}
	if err := os.Rename(tmp, final); err != nil {
		os.RemoveAll(tmp)
		_ = os.Rename(prev, final) // put the old plan back
		return Info{}, nil, fmt.Errorf("write the plan %s: %w", name, err)
	}
	fi, err := os.Stat(final)
	if err == nil {
		now = fi.ModTime()
	}
	return info(project, src, now), nil, nil
}

// writeFiles writes files under dir, creating the folders they are in, each synced to the disk.
func writeFiles(dir string, files map[string][]byte) error {
	for n, b := range files {
		p := filepath.Join(dir, filepath.FromSlash(n))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		_, err = f.Write(b)
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Get returns the stored plan project/name, read whole under the store's lock, so that a put at the same time
// gives the plan before or after it, never a mix; ErrNotFound when there is none.
func (s *Store) Get(project, name string) (core.PlanSource, Info, error) {
	if err := validProject(project); err != nil {
		return nil, Info{}, err
	}
	if err := ValidName(name); err != nil {
		return nil, Info{}, err
	}
	unlock, err := s.lock(project, false, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, Info{}, notFound(project, name)
	}
	if err != nil {
		return nil, Info{}, err
	}
	defer unlock()
	return s.read(project, name)
}

func notFound(project, name string) error {
	return fmt.Errorf("%w: %s in project %s", ErrNotFound, name, project)
}

// read reads the plan project/name; the caller holds the lock.
func (s *Store) read(project, name string) (core.PlanSource, Info, error) {
	dir := filepath.Join(s.plansDir(project), name)
	fi, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !fi.IsDir() {
		return nil, Info{}, notFound(project, name)
	}
	if err != nil {
		return nil, Info{}, fmt.Errorf("read the plan %s: %w", name, err)
	}
	src := &memSource{name: name, path: absPath(dir), files: map[string][]byte{}}
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		src.files[filepath.ToSlash(rel)] = b
		return nil
	})
	if err != nil {
		return nil, Info{}, fmt.Errorf("read the plan %s: %w", name, err)
	}
	return src, info(project, src, fi.ModTime()), nil
}

// info describes the plan in src; the packages and batches are those of its RUN.tsv when it loads.
func info(project string, src *memSource, putAt time.Time) Info {
	in := Info{Project: project, Name: src.name, PutAt: putAt}
	for _, n := range src.sorted() {
		in.Files = append(in.Files, FileInfo{Name: n, Bytes: int64(len(src.files[n]))})
	}
	if p, err := plan.Load(src); err == nil {
		in.Title, in.Packages = p.Title, len(p.Packages)
		for _, b := range p.Batches {
			ids := make([]string, len(b))
			for i, id := range b {
				ids[i] = string(id)
			}
			in.Batches = append(in.Batches, ids)
		}
	}
	return in
}

// List returns the stored plans of project, by name; none when the project has no store.
func (s *Store) List(project string) ([]Info, error) {
	if err := validProject(project); err != nil {
		return nil, err
	}
	unlock, err := s.lock(project, false, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer unlock()
	entries, err := os.ReadDir(s.plansDir(project))
	if err != nil {
		return nil, fmt.Errorf("list the stored plans of %s: %w", project, err)
	}
	var out []Info
	for _, e := range entries {
		if !e.IsDir() || ValidName(e.Name()) != nil {
			continue // the lock, plans being written, versions before
		}
		_, in, err := s.read(project, e.Name())
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, nil
}

// Remove removes the stored plan project/name and the version before it; ErrNotFound when there is none. The
// caller refuses with ErrInUse first while a run of it is active or waiting: the store does not know the runs.
func (s *Store) Remove(project, name string) error {
	if err := validProject(project); err != nil {
		return err
	}
	if err := ValidName(name); err != nil {
		return err
	}
	unlock, err := s.lock(project, true, false)
	if errors.Is(err, fs.ErrNotExist) {
		return notFound(project, name)
	}
	if err != nil {
		return err
	}
	defer unlock()
	dir := filepath.Join(s.plansDir(project), name)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return notFound(project, name)
	}
	// The version before goes first: a removal cut short then leaves the plan, never a lone .prev that Repair
	// would put back.
	if err := os.RemoveAll(dir + prevSuffix); err != nil {
		return fmt.Errorf("remove the version before of %s: %w", name, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove the plan %s: %w", name, err)
	}
	return nil
}

// Import puts the plan folder folder as project/name. Its files are taken as Put takes them; a file too large
// is named without being read, and anything that is not a regular file is refused.
func (s *Store) Import(project, name, folder string, check func(core.PlanSource) []Problem) (Info, []Problem, error) {
	fi, err := os.Stat(folder)
	if err != nil {
		return Info{}, nil, fmt.Errorf("import %s: %w", folder, err)
	}
	if !fi.IsDir() {
		return Info{}, nil, fmt.Errorf("import %s: not a folder; give the plan folder", folder)
	}
	files := map[string][]byte{}
	sizes := map[string]int64{}
	var odd []Problem
	err = filepath.WalkDir(folder, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(folder, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			odd = append(odd, Problem{File: rel, Message: rel + " is not a regular file; a plan holds only plain files"})
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		sizes[rel] = fi.Size()
		if fi.Size() > MaxFileBytes || checkName(rel) != "" || len(sizes) > MaxFiles+1 {
			return nil // named by the limits, not read
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[rel] = b
		sizes[rel] = int64(len(b))
		return nil
	})
	if err != nil {
		return Info{}, nil, fmt.Errorf("import %s: %w", folder, err)
	}
	if len(odd) > 0 {
		_, problems := checkLimits(sizes)
		return Info{}, append(odd, problems...), nil
	}
	return s.put(project, name, files, sizes, check)
}

// Export writes the stored plan into folder, which must not exist or be empty.
func (s *Store) Export(project, name, folder string) error {
	src, _, err := s.Get(project, name)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(folder)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("export to %s: %w", folder, err)
	case len(entries) > 0:
		return fmt.Errorf("export to %s: the folder is not empty (%d entries); give a new or empty folder", folder, len(entries))
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return fmt.Errorf("export to %s: %w", folder, err)
	}
	if err := writeFiles(folder, src.(*memSource).files); err != nil {
		return fmt.Errorf("export to %s: %w", folder, err)
	}
	return nil
}

// Old returns the stored plans whose last run ended more than keep before now and that have no unfinished
// run; keep 0 returns none, and so does a plan never run. lastRun gives the end of a plan's last run (zero
// when it never ran) and whether one of its runs is unfinished.
func (s *Store) Old(now time.Time, keep time.Duration, lastRun func(project, name string) (ended time.Time, unfinished bool)) []Info {
	if keep <= 0 || lastRun == nil {
		return nil
	}
	projects, err := os.ReadDir(filepath.Join(s.home, "projects"))
	if err != nil {
		return nil
	}
	var out []Info
	for _, p := range projects {
		if !p.IsDir() || validProject(p.Name()) != nil {
			continue
		}
		list, err := s.List(p.Name())
		if err != nil {
			continue
		}
		for _, in := range list {
			ended, unfinished := lastRun(in.Project, in.Name)
			if unfinished || ended.IsZero() || !ended.Before(now.Add(-keep)) {
				continue
			}
			out = append(out, in)
		}
	}
	return out
}

// absPath is p made absolute when it can be.
func absPath(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

// memSource is a stored plan held in memory: read whole under the lock, so that it stays one version.
type memSource struct {
	name, path string
	files      map[string][]byte
}

func (m *memSource) Kind() string { return core.PlanStore }
func (m *memSource) Name() string { return m.name }
func (m *memSource) Path() string { return m.path }

// ReadFile returns the file name, relative to the plan; fs.ErrNotExist when the plan has none.
func (m *memSource) ReadFile(name string) ([]byte, error) {
	clean := path.Clean(filepath.ToSlash(name))
	b, ok := m.files[clean]
	if !ok {
		return nil, fmt.Errorf("%s: not in the stored plan %s: %w", name, m.name, fs.ErrNotExist)
	}
	return append([]byte(nil), b...), nil
}

// Files lists the plan's files, relative and in slash form, sorted.
func (m *memSource) Files() ([]string, error) { return m.sorted(), nil }

func (m *memSource) sorted() []string {
	out := make([]string, 0, len(m.files))
	for n := range m.files {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
