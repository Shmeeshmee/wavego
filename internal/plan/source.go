package plan

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// folder is a plan folder of a repository, read from the disk.
type folder struct {
	root, dir string // dir is relative to root, in slash form, without a trailing slash
}

// RepoDir is the plan folder dir of the repository at root: Name is dir, cleaned and in slash form, as
// Plan.Dir has always been.
func RepoDir(root, dir string) core.PlanSource {
	return folder{root: root, dir: strings.TrimRight(filepath.ToSlash(filepath.Clean(dir)), "/")}
}

// Dir wraps the folder at path: Name is the folder's base name, Path the folder itself. A caller that knows
// the repository root uses RepoDir, so that Name is the folder relative to it.
func Dir(path string) core.PlanSource {
	clean := filepath.Clean(path)
	return RepoDir(filepath.Dir(clean), filepath.Base(clean))
}

func (f folder) Kind() string { return core.PlanRepo }
func (f folder) Name() string { return f.dir }

// Path is the folder; absolute when the root is, as the callers give it.
func (f folder) Path() string { return filepath.Join(f.root, filepath.FromSlash(f.dir)) }

// ReadFile reads name, relative to the plan folder. A name that leaves the folder reads as absent.
func (f folder) ReadFile(name string) ([]byte, error) {
	clean := filepath.Clean(filepath.FromSlash(name))
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%s: outside the plan folder: %w", name, fs.ErrNotExist)
	}
	return os.ReadFile(filepath.Join(f.Path(), clean))
}

// Files lists the regular files of the folder and its subfolders, relative and in slash form, sorted.
func (f folder) Files() ([]string, error) {
	base := f.Path()
	var out []string
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(base, p)
		if err != nil {
			return err
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}
