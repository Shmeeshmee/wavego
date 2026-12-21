package deploy

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
	"github.com/Shmeeshmee/wavego/internal/testrun"
)

// fakeTests replaces the start of the test run for one test and records each request.
func fakeTests(t *testing.T, err error) *[]testrun.Options {
	t.Helper()
	var mu sync.Mutex
	got := &[]testrun.Options{}
	old := startTests
	t.Cleanup(func() { startTests = old })
	startTests = func(ctx context.Context, d testrun.Deps, o testrun.Options) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if d.Repo == nil || d.Store == nil {
			t.Error("the test run got no repository or store")
		}
		*got = append(*got, o)
		return "", err
	}
	return got
}

// TestDeployDoneStartsTests: a successful deploy starts the test run of its commit on staging, detached,
// following the deploy; a deploy that did not succeed starts none.
func TestDeployDoneStartsTests(t *testing.T) {
	r := newRig(t)
	got := fakeTests(t, nil)
	id, err := r.run(shaA)
	if err != nil {
		t.Fatal(err)
	}
	want := testrun.Options{Where: testrun.WhereStaging, Commit: shaA, After: testrun.Link{Deploy: id}, Detach: true}
	if len(*got) != 1 || !optsEqual((*got)[0], want) {
		t.Fatalf("test runs %+v, want %+v", *got, want)
	}
	if slices.Contains(r.types(id), core.EvWarning) {
		t.Errorf("events %v", r.types(id))
	}

	r.follow = func(sha string) (forge.WorkflowRun, Result) {
		return forge.WorkflowRun{ID: 8, Status: "completed", Conclusion: "cancelled"}, Result{Verdict: VerdictWaiting, Reason: "cancelled"}
	}
	if _, err := r.run(shaB); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 {
		t.Errorf("a deploy that did not succeed started a test run: %+v", *got)
	}
}

func optsEqual(a, b testrun.Options) bool {
	return a.Where == b.Where && a.Commit == b.Commit && a.After == b.After && a.Detach == b.Detach &&
		slices.Equal(a.Areas, b.Areas) && a.Since == b.Since
}

// TestDeployTestsNotStarted: a repository with no TESTS.md is quiet; another refusal is a warning of the
// deploy, which stays done.
func TestDeployTestsNotStarted(t *testing.T) {
	r := newRig(t)
	fakeTests(t, core.UsageErr(testrun.ErrNoFile))
	id, err := r.run(shaA)
	if err != nil || slices.Contains(r.types(id), core.EvWarning) || strings.Contains(r.out.String(), "warning") {
		t.Fatalf("%v %v %s", err, r.types(id), r.out)
	}
	fakeTests(t, errors.New("the file has problems"))
	id, err = r.run(shaB)
	if err != nil || !slices.Contains(r.types(id), core.EvWarning) || !strings.Contains(r.out.String(), "the file has problems") {
		t.Fatalf("%v %v %s", err, r.types(id), r.out)
	}
	if st := r.state(id); st.Status != core.RunFinished {
		t.Errorf("state %+v", st.Status)
	}
}

// TestDeployTestAreas: through the real start, a deploy tests the API areas only when browser-runs is "on
// demand", every area when every-deploy.
func TestDeployTestAreas(t *testing.T) {
	r := newRig(t)
	oldLoad, oldDetach := testrun.Load, testrun.Detach
	t.Cleanup(func() { testrun.Load, testrun.Detach = oldLoad, oldDetach })
	file := testrun.File{Staging: "https://staging.example.test", BrowserRuns: testrun.BrowserOnDemand,
		Areas: []testrun.Area{{Name: "api", Kind: testrun.KindAPI}, {Name: "pages", Kind: testrun.KindBrowser}, {Name: "auth", Kind: testrun.KindAPI}}}
	testrun.Load = func(string) (testrun.File, bool, []string) { return file, true, nil }
	var got []testrun.Options
	testrun.Detach = func(ctx context.Context, d testrun.Deps, o testrun.Options) (string, error) {
		got = append(got, o)
		return "test-1", nil
	}
	if _, err := r.run(shaA); err != nil {
		t.Fatal(err)
	}
	file.BrowserRuns = testrun.BrowserEveryDeploy
	if _, err := r.run(shaB); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !slices.Equal(got[0].Areas, []string{"api", "auth"}) || !slices.Equal(got[1].Areas, []string{"api", "pages", "auth"}) ||
		got[0].Commit != shaA || got[0].Where != testrun.WhereStaging || !strings.HasPrefix(got[0].After.Deploy, "deploy-") {
		t.Errorf("test runs %+v", got)
	}
}
