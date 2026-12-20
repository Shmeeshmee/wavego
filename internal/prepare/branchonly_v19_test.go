package prepare

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

// storedPlan writes a plan into a folder outside the checkout, as the plan store keeps one.
func storedPlan(t *testing.T) core.PlanSource {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "plans", "demo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "RUN.tsv"), []byte(runTSV), 0o644); err != nil {
		t.Fatal(err)
	}
	return plan.Dir(dir)
}

func (f *fixture) doBranchOnly(src core.PlanSource, dryRun bool) (Result, error) {
	f.t.Helper()
	repo, err := gitx.OpenWith(f.root, f.rec)
	if err != nil {
		f.t.Fatal(err)
	}
	return DoWith(f.rec, repo, f.st, "", dryRun, Options{BranchOnly: true, Source: src})
}

// TestBranchOnlyMakesTheBranchAndCommitsNothing: a stored plan gets its branch from the base and the run
// checkout, nothing else, whatever branch and changes the main checkout has.
func TestBranchOnlyMakesTheBranchAndCommitsNothing(t *testing.T) {
	f := setup(t)
	head := f.git("rev-parse", "HEAD")
	f.git("switch", "--quiet", "--create", "other")
	f.write("notes.txt", "x\n")
	before := f.mainState()
	res, err := f.doBranchOnly(storedPlan(t), false)
	if err != nil {
		t.Fatal(err)
	}
	rc := f.runCheckout()
	if !res.Created || res.Commit != "" || len(res.Plan) != 0 || res.From != "main" || res.Checkout != rc || !res.CheckoutCreated {
		t.Fatalf("result %+v", res)
	}
	if got := f.gitAt(rc, "branch", "--show-current"); got != "feat/demo" {
		t.Fatalf("on %s", got)
	}
	if got := f.gitAt(rc, "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD %s, want the base %s", got, head)
	}
	if s := f.gitAt(rc, "status", "--porcelain", "--untracked-files=all"); s != "" {
		t.Fatalf("left files: %s", s)
	}
	if f.mainState() != before {
		t.Fatal("main checkout changed")
	}
	for _, c := range f.rec.mutating() {
		if strings.HasPrefix(c, "git add") || strings.HasPrefix(c, "git commit") {
			t.Errorf("command %q", c)
		}
	}
	want := "prepare: created feat/demo from main in the new run checkout " + rc +
		"; the plan is kept outside the repository, so nothing is committed; your folder " + f.root + " is unchanged"
	if line := res.Line(false); line != want {
		t.Errorf("line %q\nwant %q", line, want)
	}
	f.forbidden()

	// A second time the branch and the run checkout are there and nothing is done.
	f.rec.calls, f.rec.dirs = nil, nil
	if res, err := f.doBranchOnly(storedPlan(t), false); err != nil || res.Created || res.CheckoutCreated || len(f.rec.mutating()) > 0 {
		t.Fatalf("again: %+v %v %v", res, err, f.rec.calls)
	}
}

func TestBranchOnlyDryRun(t *testing.T) {
	f := setup(t)
	f.writePlan() // a plan folder in the checkout is not looked at
	before := f.state()
	res, err := f.doBranchOnly(storedPlan(t), true)
	if err != nil {
		t.Fatal(err)
	}
	if f.state() != before || len(f.rec.mutating()) > 0 {
		t.Errorf("the dry run changed something: %v", f.rec.calls)
	}
	if _, err := os.Stat(f.runCheckout()); !os.IsNotExist(err) {
		t.Errorf("the dry run made the run checkout: %v", err)
	}
	if line := res.Line(true); !strings.HasPrefix(line, "prepare (dry run): created feat/demo from main in the new run checkout ") ||
		!strings.Contains(line, "nothing is committed") {
		t.Errorf("line %q", line)
	}
}
