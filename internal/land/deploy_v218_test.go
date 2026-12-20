package land

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

const mergeSHA = "0123456789abcdef0123456789abcdef01234567"

// deployWorld is a world whose repository deploys, with the default branch main, and the deploys it started.
type deployWorld struct {
	*world
	mu      sync.Mutex
	started []string // "<root> <sha>"
	ended   []bool   // whether the land's run had finished when its deploy started
}

func newDeployWorld(t *testing.T, listed bool) *deployWorld {
	w := &deployWorld{world: newWorld(t)}
	if listed {
		w.cfg.Deploy.Targets = map[string]config.Target{w.repo.root: {Workflow: "deploy-staging.yml", Environment: "staging"}}
	}
	w.git.On("git symbolic-ref", core.Response{Stdout: "origin/main\n"})
	w.git.On("git rev-parse --verify origin/main", core.Response{Stdout: mergeSHA + "\n"})
	old := startDeploy
	t.Cleanup(func() { startDeploy = old })
	startDeploy = func(_ context.Context, root, sha string) (string, error) {
		ended := false
		if run, ok, err := w.st.Active(root, core.LandPrefix); err == nil && !ok {
			ended = true
		} else if err == nil && ok {
			st, _ := run.State()
			ended = st.Status == core.RunFinished
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		w.started = append(w.started, root+" "+sha)
		w.ended = append(w.ended, ended)
		return "deploy deploy-x started in the background", nil
	}
	return w
}

func (w *deployWorld) approve(n int, base string) {
	w.pr(n, "feat/f"+string(rune('a'+n)), base)
	w.decide(n, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
}

// TestLandDeploysItsLastMergeOnce: a land of three pull requests into the default branch of a repository of
// deploy.targets starts one deploy, of the default branch's head after its last merge, after its run ended.
func TestLandDeploysItsLastMergeOnce(t *testing.T) {
	w := newDeployWorld(t, true)
	for _, n := range []int{1, 2, 3} {
		w.approve(n, "main")
	}
	id, err := w.land(Options{PRs: []int{1, 2, 3}})
	if err != nil {
		t.Fatal(err)
	}
	if len(w.forge.Merged) != 3 {
		t.Fatalf("merged %+v", w.forge.Merged)
	}
	if want := []string{w.repo.root + " " + mergeSHA}; !reflect.DeepEqual(w.started, want) {
		t.Fatalf("deploys %v, want %v", w.started, want)
	}
	if !w.ended[0] {
		t.Error("the deploy started before the land's run finished")
	}
	fetched := false
	for _, l := range w.git.Lines() {
		fetched = fetched || strings.HasPrefix(l, "git fetch --quiet origin main")
	}
	if !fetched {
		t.Error("the default branch was not fetched before its head was read")
	}
	if !strings.Contains(w.out.String(), "deploy of "+mergeSHA) {
		t.Errorf("output:\n%s", w.out.String())
	}
	if st, _ := mustRun(t, w.world, id).State(); st.Status != core.RunFinished {
		t.Errorf("land %s", st.Status)
	}
}

// TestLandMergeElsewhereDoesNotDeploy: a merge into another branch, or into a repository not listed, starts
// no deploy; nor does a land that merged nothing.
func TestLandMergeElsewhereDoesNotDeploy(t *testing.T) {
	w := newDeployWorld(t, true)
	w.approve(4, "release/next")
	if _, err := w.land(Options{PRs: []int{4}}); err != nil {
		t.Fatal(err)
	}
	if len(w.forge.Merged) != 1 || len(w.started) != 0 {
		t.Fatalf("merged %+v, deploys %v", w.forge.Merged, w.started)
	}

	w = newDeployWorld(t, false)
	w.approve(5, "main")
	if _, err := w.land(Options{PRs: []int{5}}); err != nil {
		t.Fatal(err)
	}
	if len(w.forge.Merged) != 1 || len(w.started) != 0 {
		t.Fatalf("not listed: merged %+v, deploys %v", w.forge.Merged, w.started)
	}

	w = newDeployWorld(t, true)
	w.pr(6, "feat/held", "main")
	if _, err := w.land(Options{PRs: []int{6}}); err != nil {
		t.Fatal(err)
	}
	if len(w.forge.Merged) != 0 || len(w.started) != 0 {
		t.Fatalf("nothing merged: merged %+v, deploys %v", w.forge.Merged, w.started)
	}
}
