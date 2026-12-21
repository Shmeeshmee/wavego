package sched

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// commitsRepo records the commit of every branch the run sets.
type commitsRepo struct {
	*fakeRepo
	mu  sync.Mutex
	set []string // "name=commit"
}

func (c *commitsRepo) SetBranch(name, commit string) error {
	c.mu.Lock()
	c.set = append(c.set, name+"="+commit)
	c.mu.Unlock()
	return c.fakeRepo.SetBranch(name, commit)
}

// sizeWorld is a four-batch plan, one package a batch; package <k>.1 moves the feature branch to h<k>, so
// batch k's integration commit is h<k>. diffs answers `git diff --numstat <range>`.
func sizeWorld(t *testing.T, max int, diffs map[string]string) (*world, *commitsRepo) {
	t.Helper()
	w := newWorld(t, "1.1", "2.1", "3.1", "4.1")
	w.repo.remote = true
	for _, k := range []string{"1", "2", "3", "4"} {
		w.launc.scripts[core.PackageID(k+".1")] = func(spec core.SessionSpec) core.SessionResult {
			w.repo.mu.Lock()
			w.repo.head = "h" + k
			w.repo.mu.Unlock()
			writeReport(spec, "STATUS: done")
			return core.SessionResult{SessionID: spec.SessionID}
		}
	}
	runner := &core.FakeRunner{}
	for rng, out := range diffs {
		runner.On("git diff --numstat "+rng, core.Response{Stdout: out})
	}
	cr := &commitsRepo{fakeRepo: w.repo}
	w.tune = func(d *Deps) {
		d.Runner = runner
		d.Repo = cr
		d.Cfg.PR.MaxLines = max
	}
	return w, cr
}

// numstat is a numstat output with code lines in a.go and test lines in a_test.go.
func numstatOf(code, tests int) string {
	return itoa(code) + "\t0\tinternal/a.go\n" + itoa(tests) + "\t0\tinternal/a_test.go\n-\t-\timg.bin\n"
}

func itoa(n int) string { return strconv.Itoa(n) }

// The plan's 3,000 changed lines, 1,000 of them tests, over four batches: 250, 200, 1,100 and 450 lines of
// real code, with 250 test lines each.
var fourBatches = map[string]string{
	"main...h4": numstatOf(2000, 1000),
	"main...h1": numstatOf(250, 250),
	"h1...h2":   numstatOf(200, 250),
	"h2...h3":   numstatOf(1100, 250),
	"h3...h4":   numstatOf(450, 250),
}

func runSized(t *testing.T, w *world, mode core.PRMode) {
	t.Helper()
	o := w.opts()
	o.PR = mode
	if err := w.wait(w.start(o)); err != nil {
		t.Fatalf("%v\n%s", err, w.out.String())
	}
}

func partEvents(w *world) []core.PROpenedData {
	var out []core.PROpenedData
	for _, e := range w.events() {
		var d core.PROpenedData
		if e.Type == core.EvPROpened && e.Decode(&d) == nil {
			out = append(out, d)
		}
	}
	return out
}

// TestPlanPRSplit (v2.22 SPEC S1): at a limit of 500 the run opens three stacked parts: batches 1 and 2 (450
// lines), batch 3 alone over the limit (1,100 lines), batch 4 (450 lines); the earlier bodies are edited with
// the later links and the feature branch is not opened.
func TestPlanPRSplit(t *testing.T) {
	w, cr := sizeWorld(t, 500, fourBatches)
	runSized(t, w, core.PRPlan)

	if got := strings.Join(cr.set, " "); got != "pr/tp/part-1=h2 pr/tp/part-2=h3 pr/tp/part-3=h4" {
		t.Errorf("branches set %s", got)
	}
	for _, b := range []string{"pr/tp/part-1", "pr/tp/part-2", "pr/tp/part-3"} {
		if !strings.Contains(strings.Join(w.repo.pushes, " "), b) {
			t.Errorf("%s not pushed: %v", b, w.repo.pushes)
		}
	}
	ev := partEvents(w)
	if len(ev) != 3 {
		t.Fatalf("pr.opened %+v", ev)
	}
	for i, want := range [][2]string{{"pr/tp/part-1", "main"}, {"pr/tp/part-2", "pr/tp/part-1"}, {"pr/tp/part-3", "pr/tp/part-2"}} {
		if ev[i].Head != want[0] || ev[i].Base != want[1] || ev[i].Mode != core.PRPlan {
			t.Errorf("part %d opened %+v", i+1, ev[i])
		}
	}
	reqs := w.pub.reqs
	if len(reqs) != 5 {
		t.Fatalf("publisher calls %d: %+v", len(reqs), reqs)
	}
	for i, title := range []string{"test plan (part 1 of 3)", "test plan (part 2 of 3)", "test plan (part 3 of 3)"} {
		if reqs[i].Title != title {
			t.Errorf("part %d title %q", i+1, reqs[i].Title)
		}
		if !strings.Contains(reqs[i].Body, "## test plan\n\nRun `") {
			t.Errorf("part %d lacks the usual body:\n%s", i+1, reqs[i].Body)
		}
	}
	for _, c := range []struct {
		req  int
		want []string
	}{
		{0, []string{"Part 1 of 3 of a stack", "- Before: none; this part goes into `main`", "- After: part 2, not opened yet",
			"Batches 1, 2: packages 1.1, 2.1.", "Real code: 450 of 500 lines\n"}},
		{1, []string{"- Before: part 1, https://example.invalid/pr/1", "- After: part 3, not opened yet", "Batch 3: packages 3.1.",
			"Real code: 1,100 lines: one batch over the limit of 500 stays whole\n"}},
		{2, []string{"- Before: part 2, https://example.invalid/pr/2", "- After: none; this is the last part", "Batch 4: packages 4.1.",
			"Real code: 450 of 500 lines\n"}},
		// The edits: part 1 learns part 2's link, part 2 learns part 3's.
		{3, []string{"- Before: none", "- After: part 2, https://example.invalid/pr/2", "Real code: 450 of 500 lines"}},
		{4, []string{"- Before: part 1, https://example.invalid/pr/1", "- After: part 3, https://example.invalid/pr/3"}},
	} {
		for _, s := range c.want {
			if !strings.Contains(reqs[c.req].Body, s) {
				t.Errorf("call %d lacks %q:\n%s", c.req+1, s, reqs[c.req].Body)
			}
		}
	}
	if reqs[3].Head != "pr/tp/part-1" || reqs[3].Base != "main" || reqs[4].Head != "pr/tp/part-2" || reqs[4].Base != "pr/tp/part-1" ||
		reqs[3].Title != reqs[0].Title {
		t.Errorf("edits %+v %+v", reqs[3], reqs[4])
	}
	for _, r := range reqs {
		if r.Head == feature {
			t.Errorf("the feature branch was opened: %+v", r)
		}
	}
}

// TestPlanPRSplitClosesIssueFromLastPart: only the last part closes the plan's issue.
func TestPlanPRSplitClosesIssueFromLastPart(t *testing.T) {
	w, _ := sizeWorld(t, 500, fourBatches)
	path := filepath.Join(w.root, planDir, "RUN.tsv")
	run, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, strings.Replace(string(run), "# title: test plan\n", "# title: test plan\n# issue: 7\n", 1))
	runSized(t, w, core.PRPlan)
	reqs := w.pub.reqs
	if len(reqs) != 5 {
		t.Fatalf("publisher calls %d", len(reqs))
	}
	for i, r := range reqs {
		closes := strings.Contains(r.Body, "Closes #7")
		if closes != (i == 2) {
			t.Errorf("call %d (%s) closes the issue: %v", i+1, r.Head, closes)
		}
	}
	if reqs[2].Title != "test plan (part 3 of 3) (#7)" {
		t.Errorf("last title %q", reqs[2].Title)
	}
}

// TestPlanPRUnderLimit: real code at or under the limit opens the one pull request as before.
func TestPlanPRUnderLimit(t *testing.T) {
	w, cr := sizeWorld(t, 2000, fourBatches)
	runSized(t, w, core.PRPlan)
	if len(w.pub.reqs) != 1 || w.pub.reqs[0].Head != feature || w.pub.reqs[0].Base != "main" || w.pub.reqs[0].Title != "test plan" ||
		strings.Contains(w.pub.reqs[0].Body, "Real code") {
		t.Errorf("pull requests %+v", w.pub.reqs)
	}
	if len(cr.set) != 0 {
		t.Errorf("branches set %v", cr.set)
	}
}

// TestPlanPRSplitNoLimit: pr.max_lines 0 counts nothing.
func TestPlanPRSplitNoLimit(t *testing.T) {
	w, _ := sizeWorld(t, 0, fourBatches)
	var runner *core.FakeRunner
	tune := w.tune
	w.tune = func(d *Deps) { tune(d); runner = d.Runner.(*core.FakeRunner) }
	runSized(t, w, core.PRPlan)
	if len(w.pub.reqs) != 1 || w.pub.reqs[0].Head != feature {
		t.Errorf("pull requests %+v", w.pub.reqs)
	}
	for _, l := range runner.Lines() {
		if strings.Contains(l, "--numstat") {
			t.Errorf("counted with no limit: %s", l)
		}
	}
}

// TestPlanPRSplitSingleBatch: a run of one batch over the limit stays one pull request.
func TestPlanPRSplitSingleBatch(t *testing.T) {
	w := newWorld(t, "1.1")
	w.repo.remote = true
	runner := &core.FakeRunner{}
	runner.On("git diff --numstat main...base000", core.Response{Stdout: numstatOf(900, 0)})
	w.tune = func(d *Deps) { d.Runner = runner; d.Cfg.PR.MaxLines = 500 }
	runSized(t, w, core.PRPlan)
	if len(w.pub.reqs) != 1 || w.pub.reqs[0].Head != feature {
		t.Errorf("pull requests %+v", w.pub.reqs)
	}
}

// TestBatchPRIgnoresMaxLines: pr: batch opens its batch pull requests whatever pr.max_lines says.
func TestBatchPRIgnoresMaxLines(t *testing.T) {
	w, cr := sizeWorld(t, 500, fourBatches)
	runSized(t, w, core.PRBatch)
	ev := partEvents(w)
	if len(ev) != 4 {
		t.Fatalf("pr.opened %+v", ev)
	}
	for i, e := range ev {
		if e.Mode != core.PRBatch || e.Head != batchBranch(prefix, i+1) {
			t.Errorf("batch %d opened %+v", i+1, e)
		}
	}
	for _, s := range cr.set {
		if strings.Contains(s, "part-") {
			t.Errorf("a part branch was set: %s", s)
		}
	}
	for _, r := range w.pub.reqs {
		if strings.Contains(r.Body, "Real code") {
			t.Errorf("a batch body has a size line:\n%s", r.Body)
		}
	}
}

// TestDryRunSplitLine: the dry run of a plan-mode run says the pull request is split at the end when
// pr.max_lines is set, and says nothing of it otherwise.
func TestDryRunSplitLine(t *testing.T) {
	for _, c := range []struct {
		max  int
		mode core.PRMode
		want bool
	}{{500, core.PRPlan, true}, {0, core.PRPlan, false}, {500, core.PRBatch, false}} {
		w := newWorld(t, "1.1", "2.1")
		w.repo.remote = true
		d := w.deps()
		d.Cfg.PR.MaxLines = c.max
		o := w.opts()
		o.DryRun, o.PR = true, c.mode
		if _, err := Run(context.Background(), d, o); err != nil {
			t.Fatal(err)
		}
		got := strings.Contains(w.out.String(), "pull requests: split by pr.max_lines at the end (500 lines of real code each)\n")
		if got != c.want {
			t.Errorf("max %d, %s: split line %v:\n%s", c.max, c.mode, got, w.out.String())
		}
	}
}
