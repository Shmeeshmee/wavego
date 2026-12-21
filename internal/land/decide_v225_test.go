package land

import (
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

// baseForge is the fake forge with a base branch a test drives: whether the pull request is behind, the
// base's head and its checks, and what an update of the branch brings.
type baseForge struct {
	*forgetest.Fake
	mu       sync.Mutex
	behind   bool
	baseHead string
	base     map[string][]core.Check // the checks of each base commit
	onUpdate func(n int)             // after an update that did not conflict
	behinds  int                     // Behind calls
	baseRead []string                // BaseChecks calls, by commit
}

func (w *world) baseForge(baseHead string) *baseForge {
	bf := &baseForge{Fake: w.forge, baseHead: baseHead, base: map[string][]core.Check{}}
	w.forgeWrap = func(core.Forge) core.Forge { return bf }
	return bf
}

func (f *baseForge) Behind(int) (bool, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.behinds++
	return f.behind, f.baseHead, nil
}

func (f *baseForge) BaseChecks(sha string) ([]core.Check, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.baseRead = append(f.baseRead, sha)
	return append([]core.Check(nil), f.base[sha]...), nil
}

func (f *baseForge) UpdateBranch(n int) error {
	if err := f.Fake.UpdateBranch(n); err != nil {
		return err
	}
	if f.onUpdate != nil {
		f.onUpdate(n)
	}
	return nil
}

// set changes the base under the land.
func (f *baseForge) set(fn func(f *baseForge)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// setChecks puts in the checks of pull request n.
func (w *world) setChecks(n int, checks ...core.Check) {
	w.forge.Lock()
	defer w.forge.Unlock()
	w.forge.ChecksOf[n] = checks
}

var (
	testFails  = core.Check{Name: "test", State: core.CheckFail, RunID: "r1"}
	testPasses = core.Check{Name: "test", State: core.CheckPass}
)

// failingCI makes pull request n approved with the check test failing, its log a Go test failure.
func failingCI(w *world, n int) {
	w.pr(n, "feat/demo", "main")
	w.setChecks(n, testFails)
	w.forge.Lock()
	w.forge.Logs["r1"] = "=== RUN   TestX\n--- FAIL: TestX (0.01s)\n    x_test.go:9: got 1\nFAIL\n"
	w.forge.Unlock()
	w.decide(n, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved, Failing: []core.Check{testFails}})
}

// eventsOf decodes the events of type typ of run id.
func eventsOf[T any](w *world, id, typ string) []T {
	var out []T
	for _, e := range w.events(id) {
		if e.Type == typ {
			var d T
			_ = e.Decode(&d)
			out = append(out, d)
		}
	}
	return out
}

// TestV225StaleBranchUpdatedNoSession: failing checks on a branch behind its base give one update of the
// branch and no fix session; the new checks pass and the pull request is merged.
func TestV225StaleBranchUpdatedNoSession(t *testing.T) {
	w := newWorld(t)
	failingCI(w, 8)
	bf := w.baseForge("base111")
	bf.behind = true
	bf.onUpdate = func(n int) {
		bf.set(func(f *baseForge) { f.behind = false })
		w.setChecks(n, testPasses)
	}
	id, err := w.land(Options{PRs: []int{8}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 8); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v\n%s", f, w.out.String())
	}
	if !reflect.DeepEqual(w.forge.Updated, []int{8}) || w.launch.starts(8) != 0 || len(w.forge.Reruns) != 0 {
		t.Fatalf("updated %v, sessions %d, reruns %v", w.forge.Updated, w.launch.starts(8), w.forge.Reruns)
	}
	if st := eventsOf[core.LandStaleData](w, id, core.EvLandStale); len(st) != 1 || st[0] != (core.LandStaleData{Number: 8, BaseHead: "base111"}) {
		t.Fatalf("land.stale: %+v", st)
	}
	if !strings.Contains(w.out.String(), "#8: the checks ran on an old main; updated the branch and ran them again") {
		t.Fatalf("output:\n%s", w.out.String())
	}
}

// TestV225StaleOncePerLand: a branch still behind and failing after its update is not updated again; with no
// re-run possible and a green base, a fix session follows.
func TestV225StaleOncePerLand(t *testing.T) {
	w := newWorld(t)
	failingCI(w, 8)
	bf := w.baseForge("base111")
	bf.behind = true
	w.script(8, func(int, core.SessionSpec) act {
		w.setChecks(8, testPasses)
		return act{commit: true}
	})
	id, err := w.land(Options{PRs: []int{8}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 8); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v\n%s", f, w.out.String())
	}
	if len(w.forge.Updated) != 1 || w.launch.starts(8) != 1 || len(w.forge.Reruns) != 0 {
		t.Fatalf("updated %v, sessions %d, reruns %v", w.forge.Updated, w.launch.starts(8), w.forge.Reruns)
	}
}

// TestV225FlakyRerunMerges: a re-run of the failed jobs that passes merges without a fix session, with a
// land.flaky event carrying the first failure lines of the earlier log, and a report line.
func TestV225FlakyRerunMerges(t *testing.T) {
	w := newWorld(t)
	failingCI(w, 9)
	w.baseForge("base111")
	w.forge.OnRerun = func([]string) { w.setChecks(9, testPasses) }
	id, err := w.land(Options{PRs: []int{9}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 9); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v\n%s", f, w.out.String())
	}
	if !reflect.DeepEqual(w.forge.Reruns, [][]string{{"r1"}}) || w.launch.starts(9) != 0 || len(w.forge.Updated) != 0 {
		t.Fatalf("reruns %v, sessions %d, updated %v", w.forge.Reruns, w.launch.starts(9), w.forge.Updated)
	}
	fl := eventsOf[core.LandFlakyData](w, id, core.EvLandFlaky)
	want := core.LandFlakyData{Number: 9, Checks: []string{"test"}, FirstFailures: []string{"--- FAIL: TestX (0.01s)", "FAIL"}}
	if len(fl) != 1 || !reflect.DeepEqual(fl[0], want) {
		t.Fatalf("land.flaky: %+v", fl)
	}
	if !strings.Contains(w.out.String(), "#9: test failed, then passed when re-run") {
		t.Fatalf("output:\n%s", w.out.String())
	}
}

// TestV225RedBaseWaitsThenContinues: a re-run that fails again, with the same check red on the base's head,
// waits for the base without a fix session; when the base turns green the branch is updated and merged.
func TestV225RedBaseWaitsThenContinues(t *testing.T) {
	w := newWorld(t)
	failingCI(w, 10)
	bf := w.baseForge("base111")
	bf.base["base111"] = []core.Check{{Name: "test", State: core.CheckFail}, {Name: "lint", State: core.CheckPass}}
	bf.base["base222"] = []core.Check{{Name: "test", State: core.CheckPass}}
	var redAt time.Time
	w.forge.OnRerun = func([]string) {
		redAt = w.clock.Now()
		go func() {
			// The base is fixed 12 minutes later.
			<-w.clock.After(12 * time.Minute)
			bf.set(func(f *baseForge) { f.baseHead = "base222" })
		}()
	}
	bf.onUpdate = func(n int) { w.setChecks(n, testPasses) }
	id, err := w.land(Options{PRs: []int{10}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 10); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v\n%s", f, w.out.String())
	}
	if w.launch.starts(10) != 0 || !reflect.DeepEqual(w.forge.Updated, []int{10}) || len(w.forge.Reruns) != 1 {
		t.Fatalf("sessions %d, updated %v, reruns %v", w.launch.starts(10), w.forge.Updated, w.forge.Reruns)
	}
	red := eventsOf[core.LandBaseRedData](w, id, core.EvLandBaseRed)
	if len(red) != 1 || !reflect.DeepEqual(red[0], core.LandBaseRedData{Number: 10, Checks: []string{"test"}, SHA: "base111", Base: "main", Reason: "main is red: test fails on base111"}) {
		t.Fatalf("land.base_red: %+v", red)
	}
	green := eventsOf[core.LandBaseGreenData](w, id, core.EvLandBaseGreen)
	if len(green) != 1 || green[0] != (core.LandBaseGreenData{Number: 10, SHA: "base222"}) {
		t.Fatalf("land.base_green: %+v", green)
	}
	if len(eventsOf[core.LandStaleData](w, id, core.EvLandStale)) != 0 {
		t.Fatal("the update after a green base is not L1's")
	}
	reason := eventsOf[core.LandBaseRedData](w, id, core.EvLandBaseRed)[0].Reason
	if reason != "main is red: test fails on base111" {
		t.Fatalf("reason %q", reason)
	}
	if !strings.Contains(w.out.String(), "#10: main is red: test fails on base111") {
		t.Fatalf("output:\n%s", w.out.String())
	}
	if waited := w.clock.Since(redAt); waited < 12*time.Minute {
		t.Fatalf("waited %s", waited)
	}
}

// TestV225RedBaseTimeout: a base that stays red for land.base_wait leaves the pull request with the reason
// that names the check, the commit and the wait.
func TestV225RedBaseTimeout(t *testing.T) {
	w := newWorld(t)
	failingCI(w, 11)
	w.cfg.Land.RerunFailed = 0
	bf := w.baseForge("base111")
	bf.base["base111"] = []core.Check{{Name: "test", State: core.CheckFail}}
	start := w.clock.Now()
	id, err := w.land(Options{PRs: []int{11}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 11)
	want := "main is red: test has failed on base111 for 2h; fix main, then land again"
	if f.Verdict != core.VerdictLeft || f.Stage != core.StageCI || f.Reason != want {
		t.Fatalf("%+v", f)
	}
	if w.launch.starts(11) != 0 || len(w.forge.Merged) != 0 || len(w.forge.Updated) != 0 {
		t.Fatalf("sessions %d, merged %v, updated %v", w.launch.starts(11), w.forge.Merged, w.forge.Updated)
	}
	if waited := w.clock.Since(start); waited < 2*time.Hour {
		t.Fatalf("waited %s", waited)
	}
	// Polled every land.base_poll (5m): about 24 reads of the base in 2h, and the first.
	bf.mu.Lock()
	reads := len(bf.baseRead)
	bf.mu.Unlock()
	if reads < 20 || reads > 30 {
		t.Fatalf("%d reads of the base", reads)
	}
}

// TestV225RedOnlyOnPRGoesToSession: a check that fails on the pull request and passes on the base goes to a
// fix session, after the one re-run.
func TestV225RedOnlyOnPRGoesToSession(t *testing.T) {
	w := newWorld(t)
	failingCI(w, 12)
	bf := w.baseForge("base111")
	bf.base["base111"] = []core.Check{{Name: "test", State: core.CheckPass}}
	w.script(12, func(int, core.SessionSpec) act {
		w.setChecks(12, testPasses)
		return act{commit: true}
	})
	id, err := w.land(Options{PRs: []int{12}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 12); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v\n%s", f, w.out.String())
	}
	if w.launch.starts(12) != 1 || len(w.forge.Reruns) != 1 || len(w.forge.Updated) != 0 {
		t.Fatalf("sessions %d, reruns %v, updated %v", w.launch.starts(12), w.forge.Reruns, w.forge.Updated)
	}
	if len(eventsOf[core.LandBaseRedData](w, id, core.EvLandBaseRed)) != 0 || len(eventsOf[core.LandFlakyData](w, id, core.EvLandFlaky)) != 0 {
		t.Fatal("no base_red or flaky event expected")
	}
}

// TestV225SettingsOffSkipSteps: land.rerun_failed 0 and land.base_wait 0 skip the re-run and the base's
// checks: a failing check on an up-to-date branch goes straight to a fix session, even with a red base.
func TestV225SettingsOffSkipSteps(t *testing.T) {
	w := newWorld(t)
	failingCI(w, 13)
	w.cfg.Land.RerunFailed, w.cfg.Land.BaseWait = 0, 0
	bf := w.baseForge("base111")
	bf.base["base111"] = []core.Check{{Name: "test", State: core.CheckFail}}
	w.script(13, func(int, core.SessionSpec) act {
		w.setChecks(13, testPasses)
		return act{commit: true}
	})
	id, err := w.land(Options{PRs: []int{13}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 13); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v\n%s", f, w.out.String())
	}
	bf.mu.Lock()
	reads := len(bf.baseRead)
	bf.mu.Unlock()
	if w.launch.starts(13) != 1 || len(w.forge.Reruns) != 0 || reads != 0 {
		t.Fatalf("sessions %d, reruns %v, base reads %d", w.launch.starts(13), w.forge.Reruns, reads)
	}
}

// TestV225CommentsKeepTheirSession: a decision with comments to fix as well as failing checks runs its fix
// session at once, as before v2.25.
func TestV225CommentsKeepTheirSession(t *testing.T) {
	w := newWorld(t)
	failingCI(w, 14)
	w.decide(14, landrule.Decision{Action: landrule.FixMerge, Answer: landrule.AnswerApproved,
		Fix: []core.Comment{comment("c1", "t1", me)}, Failing: []core.Check{testFails}})
	bf := w.baseForge("base111")
	bf.behind = true
	w.script(14, func(int, core.SessionSpec) act {
		w.setChecks(14, testPasses)
		return act{commit: true, report: "REPLY c1 fixed: done\n"}
	})
	id, err := w.land(Options{PRs: []int{14}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 14); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v\n%s", f, w.out.String())
	}
	if w.launch.starts(14) != 1 || len(w.forge.Updated) != 0 || bf.behinds != 0 {
		t.Fatalf("sessions %d, updated %v, behind reads %d", w.launch.starts(14), w.forge.Updated, bf.behinds)
	}
}
