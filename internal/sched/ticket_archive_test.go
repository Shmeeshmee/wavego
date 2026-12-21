package sched

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// movingPurger removes the plan folder from the repository, as the real purge does, before answering as the
// fake purger; the run folder already holds the plan's copy.
type movingPurger struct {
	*fakePurger
	root string
}

func (p movingPurger) PlanDocs(r core.Runner, repo core.Repo, run core.Run, pl *core.Plan) (string, string, error) {
	if _, err := os.Stat(filepath.Join(run.Dir(), "plan", "RUN.tsv")); err != nil {
		return "", "", err
	}
	if err := os.RemoveAll(filepath.Join(p.root, planDir)); err != nil {
		return "", "", err
	}
	return p.fakePurger.PlanDocs(r, repo, run, pl)
}

// TestPlanPRIssueAfterPurge: the plan's pull request still closes its issue when the purge has removed the
// plan folder before the pull request opens; the issue is read from the archive, with no warning.
func TestPlanPRIssueAfterPurge(t *testing.T) {
	w := newWorld(t, "1.1")
	w.repo.remote = true
	w.purge.commit = "purge01"
	w.tune = func(d *Deps) { d.Purge = movingPurger{fakePurger: w.purge, root: w.root} }
	path := filepath.Join(w.root, planDir, "RUN.tsv")
	run, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, strings.Replace(string(run), "# title: test plan\n", "# title: test plan\n# issue: 7\n", 1))
	writeFile(t, filepath.Join(w.root, planDir, "README.md"), "# Keep the column order.\n")
	o := w.opts()
	o.PR = core.PRPlan
	if err := w.wait(w.start(o)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(w.root, planDir)); !os.IsNotExist(err) {
		t.Fatalf("the plan folder was not removed: %v; %v", err, warnings(w.events()))
	}
	if len(w.pub.reqs) != 1 {
		t.Fatalf("pull requests %d", len(w.pub.reqs))
	}
	if req := w.pub.reqs[0]; req.Title != "test plan (#7)" || !strings.HasPrefix(req.Body, "Closes #7\n\nKeep the column order.") {
		t.Errorf("request %q\n%s", req.Title, req.Body)
	}
	for _, msg := range warnings(w.events()) {
		if strings.Contains(msg, "issue") {
			t.Errorf("warning %q", msg)
		}
	}
}
