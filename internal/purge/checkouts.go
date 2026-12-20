package purge

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/dockerx"
	"github.com/Shmeeshmee/wavego/internal/gitx"
)

// Docker returns the Docker that removes the compose projects of a run checkout before the checkout goes; it
// is asked for only when a run checkout is removed. Tests replace it.
var Docker = func() core.Docker { return dockerx.New() }

// RunCheckout is a run checkout of a repository that exists on disk: the last run that worked in it and that
// run's status (v2.11 SPEC R7).
type RunCheckout struct {
	Path, Repo, Run, Status, Prefix string
}

// RunCheckouts lists the run checkouts of the runs of repo ("" every repository) that still exist as
// folders, each once with its newest run, sorted by path. A shared main checkout is never one.
func RunCheckouts(st core.Store, repo string) ([]RunCheckout, error) {
	cands, _, err := checkouts(st, repo)
	if err != nil {
		return nil, err
	}
	out := make([]RunCheckout, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.RunCheckout)
	}
	return out, nil
}

// candidate is a run checkout and whether a run of its repository and prefix is unfinished.
type candidate struct {
	RunCheckout
	busy bool
}

// checkouts returns the run checkouts of the runs of repo ("" every repository) that exist as folders, newest
// run first per path, sorted by path, with the runs it could not read as warnings.
func checkouts(st core.Store, repo string) ([]candidate, []string, error) {
	sums, err := st.Runs(core.RunFilter{Repo: repo})
	if err != nil {
		return nil, nil, err
	}
	busy := map[[2]string]bool{}
	for _, s := range sums {
		if s.Status != core.RunFinished {
			busy[[2]string{s.Repo, s.Prefix}] = true
		}
	}
	sort.SliceStable(sums, func(i, j int) bool { return sums[i].Started.After(sums[j].Started) })
	var warns []string
	seen := map[string]bool{}
	var out []candidate
	for _, s := range sums {
		run, err := st.OpenRun(s.ID)
		if err != nil {
			continue // a run folder gc removed: its checkout, if any, is named by a newer run or nobody
		}
		state, err := run.State()
		if err != nil {
			warns = append(warns, fmt.Sprintf("run %s: %v", s.ID, err))
			continue
		}
		path := filepath.Clean(state.Checkout.Path)
		if state.Checkout.Shared || state.Checkout.Path == "" || seen[path] {
			continue
		}
		seen[path] = true
		if path == filepath.Clean(s.Repo) || path == filepath.Clean(state.Repo) || !isDir(path) {
			continue
		}
		prefix := state.Prefix
		if prefix == "" {
			prefix = s.Prefix
		}
		out = append(out, candidate{RunCheckout{Path: path, Repo: s.Repo, Run: s.ID, Status: s.Status, Prefix: prefix},
			busy[[2]string{s.Repo, prefix}] || s.Status != core.RunFinished})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, warns, nil
}

// Checkouts is the run checkout part of `wavego purge` and `wavego gc` (v2.11 SPEC R7): the run checkouts of
// finished runs of repo ("" every repository) that are clean are removed with their compose projects; one with
// uncommitted files is kept and listed. A run checkout whose prefix has an unfinished run, a shared main
// checkout, and a folder that is not a worktree of its repository are left alone. The branch always stays;
// nothing is forced. With dryRun nothing is removed.
func Checkouts(r core.Runner, st core.Store, repo string, dryRun bool, out io.Writer) (Result, error) {
	var res Result
	cands, warns, err := checkouts(st, repo)
	if err != nil {
		return res, err
	}
	warn := func(format string, a ...any) {
		w := fmt.Sprintf(format, a...)
		res.Warnings = append(res.Warnings, w)
		fmt.Fprintf(out, "warning: %s\n", w)
	}
	for _, w := range warns {
		warn("%s", w)
	}
	verb := "removed"
	if dryRun {
		verb = "would remove"
	}
	var dock core.Docker
	repos := map[string]core.Repo{}
	for _, c := range cands {
		if c.busy {
			continue
		}
		g, ok := repos[c.Repo]
		if !ok {
			if g, err = gitx.OpenWith(c.Repo, r); err != nil {
				warn("run checkout %s stays: its repository %s: %v", c.Path, c.Repo, err)
				continue
			}
			repos[c.Repo] = g
		}
		main := g.MainCheckout()
		if filepath.Clean(main) == c.Path || !g.IsWorktree(c.Path) {
			continue
		}
		tracked, untracked, err := g.At(c.Path).Dirty("")
		if err != nil {
			warn("run checkout %s stays: %v", c.Path, err)
			continue
		}
		if files := append(tracked, untracked...); len(files) > 0 {
			res.KeptCheckouts = append(res.KeptCheckouts, c.Path)
			if len(files) > 5 {
				files = append(files[:5:5], "...")
			}
			fmt.Fprintf(out, "kept run checkout %s of run %s: %d uncommitted file(s) (%s); commit or remove them, then run again\n",
				c.Path, c.Run, len(tracked)+len(untracked), strings.Join(files, ", "))
			continue
		}
		size := dirSize(c.Path)
		if !dryRun {
			if dock == nil {
				dock = Docker()
			}
			if dock != nil && dock.Available() {
				if _, _, _, err := dock.Remove(c.Path, main); err != nil {
					warn("removing the compose projects of %s failed: %v", c.Path, err)
				}
			}
			if err := g.RemoveWorktree(c.Path); err != nil {
				warn("run checkout %s stays: %v", c.Path, err)
				continue
			}
		}
		res.Checkouts = append(res.Checkouts, c.Path)
		res.Files++
		res.Bytes += size
		fmt.Fprintf(out, "%s run checkout %s of run %s (%s)\n", verb, c.Path, c.Run, Size(size))
	}
	return res, nil
}

func isDir(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.IsDir()
}
