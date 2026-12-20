package sched

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/purge"
	"github.com/Shmeeshmee/wavego/internal/triage"
)

// splitRepo is a repository whose run checkout is apart from its main checkout: At(work) is the run
// checkout's fake, any other folder the main checkout's. After arm, a read of the main checkout's branch,
// merge state or status is counted.
type splitRepo struct {
	*fakeRepo
	work    *fakeRepo
	mu      sync.Mutex
	armed   bool
	mainUse []string
}

func (s *splitRepo) At(dir string) core.Repo {
	if dir == s.work.root {
		return s.work
	}
	return s
}

func (s *splitRepo) touch(what string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.armed {
		s.mainUse = append(s.mainUse, what)
	}
}

func (s *splitRepo) Branch() (string, error) { s.touch("Branch"); return s.fakeRepo.Branch() }
func (s *splitRepo) MergeInProgress() bool {
	s.touch("MergeInProgress")
	return s.fakeRepo.MergeInProgress()
}

// recPurger records the folder of the repository each purge call was given.
type recPurger struct {
	mu          sync.Mutex
	plan, after string
}

func (p *recPurger) PlanDocs(_ core.Runner, repo core.Repo, _ core.Run, _ *core.Plan) (string, string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.plan = repo.Root()
	return "", "", nil
}

func (p *recPurger) AfterRun(_ core.Runner, repo core.Repo, _ core.Run, _ core.RunState, _ purge.Options) (purge.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.after = repo.Root()
	return purge.Result{}, nil
}

// splitWorld is a world whose run works in its own checkout. The main checkout, once the run is prepared, is
// on another branch with a merge in progress: anything of the integration that read it would fail.
func splitWorld(t *testing.T) (*world, *splitRepo, *recPurger) {
	w := newWorld(t, "1.1")
	work := &fakeRepo{root: filepath.Join(filepath.Dir(w.root), "repo-tp-run"), branch: feature, head: "base000",
		worktrees: map[string]bool{}, verdicts: map[core.PackageID]core.Verdict{}}
	s := &splitRepo{fakeRepo: w.repo, work: work}
	p := &recPurger{}
	w.tune = func(d *Deps) { d.Repo, d.Purge = s, p }
	return w, s, p
}

// runSplit prepares the run, points it at the run checkout, turns the main checkout away and runs it.
func runSplit(t *testing.T, w *world, s *splitRepo) error {
	r, err := prepare(w.deps(), w.opts(), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.create(); err != nil {
		t.Fatal(err)
	}
	r.work = s.work.root
	s.fakeRepo.mu.Lock()
	s.fakeRepo.branch, s.fakeRepo.merging = "owner-topic", true
	s.fakeRepo.mu.Unlock()
	s.mu.Lock()
	s.armed = true
	s.mu.Unlock()
	return r.loop(context.Background(), 1, nil)
}

// TestIntegrationInTheRunCheckout (v2.11 SPEC R4): with a run checkout apart from the main checkout, the
// integration session starts there with a brief that names it, its checks read it, the purge commits there
// and the main checkout's git state is never read.
func TestIntegrationInTheRunCheckout(t *testing.T) {
	w, s, p := splitWorld(t)
	w.launc.scripts["batch-1"] = func(sp core.SessionSpec) core.SessionResult {
		writeReport(sp, "STATUS: done")
		return core.SessionResult{}
	}
	if err := runSplit(t, w, s); err != nil {
		t.Fatalf("err %v; output:\n%s", err, w.out.String())
	}
	var spec *core.SessionSpec
	for i := range w.launc.specs {
		if pkgOf(w.launc.specs[i]) == "batch-1" {
			spec = &w.launc.specs[i]
		}
	}
	if spec == nil {
		t.Fatal("no integration session")
	}
	if spec.Dir != s.work.root {
		t.Errorf("the integration session ran in %s, want the run checkout %s", spec.Dir, s.work.root)
	}
	if !strings.Contains(spec.Prompt, "- Run checkout, the folder to work in (on the feature branch): `"+s.work.root+"`") {
		t.Errorf("the integration brief does not name the run checkout:\n%s", spec.Prompt)
	}
	if p.plan != s.work.root || p.after != s.work.root {
		t.Errorf("the purge ran in %q and %q, want the run checkout %s", p.plan, p.after, s.work.root)
	}
	if len(s.mainUse) > 0 {
		t.Errorf("the main checkout's git state was read: %v", s.mainUse)
	}
}

// TestIntegrationChecksReadTheRunCheckout: a run checkout left dirty after the integration fails it, naming
// that checkout; triage then runs and guards there.
func TestIntegrationChecksReadTheRunCheckout(t *testing.T) {
	w, s, _ := splitWorld(t)
	var triageRoot string
	runTriage = func(ctx context.Context, d triage.Deps, run string) (triage.Result, error) {
		triageRoot = d.Repo.Root()
		return triage.Result{}, nil
	}
	t.Cleanup(func() { runTriage = triage.Run })
	w.launc.scripts["batch-1"] = func(sp core.SessionSpec) core.SessionResult {
		s.work.mu.Lock()
		s.work.dirty = func() ([]string, []string) { return []string{"left.go"}, nil }
		s.work.mu.Unlock()
		writeReport(sp, "STATUS: done")
		return core.SessionResult{}
	}
	err := runSplit(t, w, s)
	if !errors.Is(err, core.ErrStopped) || !strings.Contains(err.Error(), "the run checkout "+s.work.root+" is not clean") {
		t.Fatalf("err %v", err)
	}
	if triageRoot != s.work.root {
		t.Errorf("triage ran in %q, want the run checkout %s", triageRoot, s.work.root)
	}
	if len(s.mainUse) > 0 {
		t.Errorf("the main checkout's git state was read: %v", s.mainUse)
	}
}
