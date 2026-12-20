package planstore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// tempPrefix starts the name of a plan being written; Put renames it into place when it is whole.
const tempPrefix = ".put-"

// Repair puts back what an interrupted Put left, in every project of the store (v2.0 SPEC §2): a plan whose
// folder is missing while its <name>.prev exists gets the .prev back, and a half-written temporary folder is
// removed. A .prev beside a whole plan is the version before, kept as Put keeps it. Both lists name what was
// done as "<project>/<folder>", sorted, so the caller can warn about each in its log; a healthy store is left
// exactly as it is, its lock included. Open's callers call it once per process.
func (s *Store) Repair() (restored, removed []string, err error) {
	projects, err := os.ReadDir(filepath.Join(s.home, "projects"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("repair the plan store: %w", err)
	}
	var errs []error
	for _, p := range projects {
		if !p.IsDir() || validProject(p.Name()) != nil {
			continue
		}
		res, rem, err := s.repairProject(p.Name())
		restored, removed = append(restored, res...), append(removed, rem...)
		if err != nil {
			errs = append(errs, err)
		}
	}
	sort.Strings(restored)
	sort.Strings(removed)
	return restored, removed, errors.Join(errs...)
}

// repairProject repairs the plans of one project. It looks first without the lock and takes the lock only
// when something is to be done, looking again under it: a Put of another process holds the lock while its
// temporary folder is being written.
func (s *Store) repairProject(project string) (restored, removed []string, err error) {
	dir := s.plansDir(project)
	if todo, err := repairs(dir); err != nil || len(todo) == 0 {
		return nil, nil, err
	}
	unlock, err := s.lock(project, true, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	todo, err := repairs(dir)
	if err != nil {
		return nil, nil, err
	}
	var errs []error
	for _, r := range todo {
		if r.restore != "" {
			if err := os.Rename(filepath.Join(dir, r.name), filepath.Join(dir, r.restore)); err != nil {
				errs = append(errs, fmt.Errorf("put back the plan %s of %s from %s: %w", r.restore, project, r.name, err))
				continue
			}
			restored = append(restored, project+"/"+r.restore)
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, r.name)); err != nil {
			errs = append(errs, fmt.Errorf("remove the half-written plan %s of %s: %w", r.name, project, err))
			continue
		}
		removed = append(removed, project+"/"+r.name)
	}
	return restored, removed, errors.Join(errs...)
}

// repair is one thing Repair does in a plans folder: the folder name is renamed to restore, or removed when
// restore is "".
type repair struct{ name, restore string }

// repairs lists what the plans folder dir needs; none when it does not exist.
func repairs(dir string) ([]repair, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("repair the plan store %s: %w", dir, err)
	}
	present := map[string]bool{}
	for _, e := range entries {
		present[e.Name()] = true
	}
	var out []repair
	for _, e := range entries {
		n := e.Name()
		switch {
		case !e.IsDir():
		case strings.HasPrefix(n, tempPrefix):
			out = append(out, repair{name: n})
		case strings.HasSuffix(n, prevSuffix):
			plan := strings.TrimSuffix(n, prevSuffix)
			if ValidName(plan) == nil && !present[plan] {
				out = append(out, repair{name: n, restore: plan})
			}
		}
	}
	return out, nil
}
