package deploy

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
	"github.com/Shmeeshmee/wavego/internal/notify"
	"github.com/Shmeeshmee/wavego/internal/store"
)

const (
	shaA = "aaaaaaa111111111111111111111111111111111"
	shaB = "bbbbbbb222222222222222222222222222222222"
	shaC = "ccccccc333333333333333333333333333333333"
	shaD = "ddddddd444444444444444444444444444444444"
)

type rigRepo struct {
	core.Repo
	root string
}

func (r rigRepo) Root() string      { return r.root }
func (r rigRepo) CommonDir() string { return filepath.Join(r.root, ".git") }

// rig is one test's fakes: the store, a repository, git, Follow, Fix and the notifications.
type rig struct {
	t     *testing.T
	root  string
	st    *store.Store
	git   *core.FakeRunner
	clock *core.FakeClock
	cfg   config.Config
	out   *syncBuf
	acts  *recActions

	mu      sync.Mutex
	follows []string
	fixes   []string
	sent    []notify.Message
	// follow answers Follow; nil: the run succeeds.
	follow func(sha string) (forge.WorkflowRun, Result)
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type recActions struct {
	fakeActions
	mu   sync.Mutex
	logs []int64
}

func (a *recActions) FailedJobLogs(runID int64, maxBytes int) (map[string]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.logs = append(a.logs, runID)
	if maxBytes != 16<<10 {
		return nil, errors.New("not 16 KB")
	}
	return map[string]string{"deploy": "ssh: connect refused"}, nil
}

func newRig(t *testing.T) *rig {
	t.Helper()
	parent := t.TempDir()
	r := &rig{t: t, root: filepath.Join(parent, "example-app"), git: &core.FakeRunner{}, out: &syncBuf{}, acts: &recActions{},
		clock: core.NewFakeClock(time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC))}
	if err := os.MkdirAll(filepath.Join(r.root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.OpenWith(filepath.Join(parent, "home"), store.Options{Clock: r.clock, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r.st = st
	r.cfg = config.Default()
	r.cfg.Home = filepath.Join(parent, "home")
	r.cfg.Deploy.Targets = map[string]config.Target{r.root: {Workflow: "deploy-staging.yml", Environment: "staging"}}
	r.git.On("git remote", core.Response{Stdout: "origin\n"})
	r.git.On("git symbolic-ref", core.Response{Stdout: "origin/main\n"})
	r.git.OnFunc("git rev-parse --verify --quiet", func(c core.Call) core.Response {
		sha := strings.TrimSuffix(c.Args[len(c.Args)-1], "^{commit}")
		if len(sha) != 40 {
			return core.Response{Exit: 1}
		}
		return core.Response{Stdout: sha + "\n"}
	})
	r.git.On("git rev-parse --verify origin/main", core.Response{Stdout: shaD + "\n"})

	oldFollow, oldFix, oldSend := Follow, Fix, notifySend
	t.Cleanup(func() { Follow, Fix, notifySend = oldFollow, oldFix, oldSend })
	Follow = func(ctx context.Context, a Actions, clock core.Clock, tg config.Target, branch, sha string, timeout time.Duration) (forge.WorkflowRun, Result) {
		r.mu.Lock()
		r.follows = append(r.follows, sha)
		fn := r.follow
		r.mu.Unlock()
		if tg.Workflow != "deploy-staging.yml" || branch != "main" || timeout != 30*time.Minute {
			t.Errorf("Follow got %+v %s %s", tg, branch, timeout)
		}
		if fn != nil {
			return fn(sha)
		}
		return forge.WorkflowRun{ID: 7, HeadSHA: sha, Status: "completed", Conclusion: "success", URL: "https://example.com/runs/7"},
			Result{Verdict: VerdictDone, Commit: sha, RunURL: "https://example.com/runs/7"}
	}
	Fix = func(ctx context.Context, d Deps, run forge.WorkflowRun, logs map[string]string, sha string) (string, Result) {
		r.mu.Lock()
		r.fixes = append(r.fixes, sha+" "+logs["deploy"])
		r.mu.Unlock()
		return "https://example.com/pull/9", Result{Verdict: VerdictWaiting, Stage: "fix", Reason: "the fix waits in https://example.com/pull/9", Commit: sha, RunURL: run.URL}
	}
	notifySend = func(_ context.Context, _ config.Notify, _ core.Runner, m notify.Message) []notify.Result {
		r.mu.Lock()
		r.sent = append(r.sent, m)
		r.mu.Unlock()
		return []notify.Result{{Kind: "desktop", OK: true}}
	}
	return r
}

func (r *rig) deps() Deps {
	return Deps{Cfg: r.cfg, Repo: rigRepo{root: r.root}, Store: r.st, Actions: r.acts, Clock: r.clock, Runner: r.git, Out: r.out}
}

func (r *rig) run(commit string) (string, error) {
	return Run(context.Background(), r.deps(), Options{Commit: commit})
}

func (r *rig) state(id string) core.RunState {
	r.t.Helper()
	run, err := r.st.OpenRun(id)
	if err != nil {
		r.t.Fatal(err)
	}
	st, err := run.State()
	if err != nil {
		r.t.Fatal(err)
	}
	return st
}

func (r *rig) types(id string) []string {
	r.t.Helper()
	run, err := r.st.OpenRun(id)
	if err != nil {
		r.t.Fatal(err)
	}
	evs, _ := run.Events()
	var out []string
	for _, e := range evs {
		out = append(out, e.Type)
	}
	return out
}

func (r *rig) followed() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.follows...)
}

func (r *rig) runs() []core.RunSummary {
	r.t.Helper()
	rows, err := r.st.Runs(core.RunFilter{})
	if err != nil {
		r.t.Fatal(err)
	}
	var out []core.RunSummary
	for _, s := range rows {
		if strings.HasPrefix(s.ID, core.DeployPrefix+"-") {
			out = append(out, s)
		}
	}
	return out
}

// TestDeployRunDone: a deploy is a run of kind deploy with one package, its events, its report, a cleared
// active run and the notification "Deployed <sha> to staging" with the run's link.
func TestDeployRunDone(t *testing.T) {
	r := newRig(t)
	id, err := r.run(shaA)
	if err != nil || !strings.HasPrefix(id, "deploy-") {
		t.Fatalf("%q %v\n%s", id, err, r.out.String())
	}
	st := r.state(id)
	p := st.Pkg(core.DeployPkg(shaA))
	if st.Kind != core.RunKindDeploy || st.Status != core.RunFinished || p == nil || p.Status != core.PkgDone || p.Commit != shaA {
		t.Fatalf("state %s %s %+v", st.Kind, st.Status, p)
	}
	want := []string{core.EvRunStarted, core.EvBatchStarted, core.EvDeployStarted, core.EvDeployRun, core.EvDeployFinished,
		core.EvPkgFinalized, core.EvRunFinished, core.EvNotifySent}
	if got := r.types(id); !reflect.DeepEqual(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	run, _ := r.st.OpenRun(id)
	if b, err := os.ReadFile(filepath.Join(run.Dir(), "RUN-REPORT.md")); err != nil || len(b) == 0 {
		t.Fatalf("report: %v", err)
	}
	if _, ok, _ := r.st.Active(r.root, core.DeployPrefix); ok {
		t.Error("the active deploy was not cleared")
	}
	if len(r.sent) != 1 || r.sent[0].TitleText != "Deployed aaaaaaa to staging" ||
		!strings.Contains(r.sent[0].BodyText, "https://example.com/runs/7") || r.sent[0].RunID != id || r.sent[0].Done != 1 {
		t.Fatalf("notifications %+v", r.sent)
	}
	if !reflect.DeepEqual(r.followed(), []string{shaA}) {
		t.Fatalf("followed %v", r.followed())
	}
}

// TestDeployRunDefaultCommit: without --commit the head of the default branch on the remote is deployed,
// fetched first.
func TestDeployRunDefaultCommit(t *testing.T) {
	r := newRig(t)
	if _, err := r.run(""); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.followed(), []string{shaD}) {
		t.Fatalf("followed %v", r.followed())
	}
	fetched := false
	for _, l := range r.git.Lines() {
		fetched = fetched || strings.HasPrefix(l, "git fetch --quiet origin main")
	}
	if !fetched {
		t.Errorf("no fetch: %v", r.git.Lines())
	}
}

// TestDeployRunNotListed: a repository not in deploy.targets never deploys.
func TestDeployRunNotListed(t *testing.T) {
	r := newRig(t)
	r.cfg.Deploy.Targets = map[string]config.Target{}
	id, err := r.run(shaA)
	var ue *core.UsageError
	if id != "" || !errors.As(err, &ue) || !strings.Contains(err.Error(), "not in deploy.targets") {
		t.Fatalf("%q %v", id, err)
	}
	if len(r.followed()) != 0 || len(r.runs()) != 0 {
		t.Fatalf("followed %v, runs %v", r.followed(), r.runs())
	}
	if _, err := r.run("nope"); err == nil {
		t.Error("an unknown commit was taken")
	}
}

// blockFirst makes the first Follow wait until release is closed; started is closed when it began.
func (r *rig) blockFirst() (started, release chan struct{}) {
	started, release = make(chan struct{}), make(chan struct{})
	var once sync.Once
	r.follow = func(sha string) (forge.WorkflowRun, Result) {
		first := false
		once.Do(func() { first = true })
		if first {
			close(started)
			<-release
		}
		return forge.WorkflowRun{ID: 1, Status: "completed", Conclusion: "success", URL: "u"}, Result{Verdict: VerdictDone, Commit: sha}
	}
	return started, release
}

// TestDeploySecondWaits: a deploy asked for while one runs waits for it and is deployed after it, by the
// process that holds the repository's deploy.
func TestDeploySecondWaits(t *testing.T) {
	r := newRig(t)
	started, release := r.blockFirst()
	type res struct {
		id  string
		err error
	}
	done := make(chan res, 1)
	go func() { id, err := r.run(shaA); done <- res{id, err} }()
	<-started
	id, err := r.run(shaB)
	if id != "" || err != nil || !strings.Contains(r.out.String(), "bbbbbbb waits for it") || !strings.Contains(r.out.String(), "(deploy-") {
		t.Fatalf("%q %v\n%s", id, err, r.out.String())
	}
	if got := r.followed(); !reflect.DeepEqual(got, []string{shaA}) {
		t.Fatalf("followed %v before the first ended", got)
	}
	close(release)
	first := <-done
	if first.err != nil || first.id == "" {
		t.Fatalf("%+v", first)
	}
	if got := r.followed(); !reflect.DeepEqual(got, []string{shaA, shaB}) {
		t.Fatalf("followed %v, want A then B", got)
	}
	if n := len(r.runs()); n != 2 {
		t.Fatalf("%d deploy runs", n)
	}
	// nothing is left waiting: the next deploy takes its own commit only.
	if _, err := r.run(shaC); err != nil || !reflect.DeepEqual(r.followed(), []string{shaA, shaB, shaC}) {
		t.Fatalf("%v %v", err, r.followed())
	}
}

// TestDeployNewestWaitingOnly: of three commits waiting for a deploy, only the newest is deployed, once.
func TestDeployNewestWaitingOnly(t *testing.T) {
	r := newRig(t)
	started, release := r.blockFirst()
	done := make(chan error, 1)
	go func() { _, err := r.run(shaA); done <- err }()
	<-started
	for _, sha := range []string{shaB, shaC, shaD} {
		if id, err := r.run(sha); id != "" || err != nil {
			t.Fatalf("%s: %q %v", sha, id, err)
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := r.followed(); !reflect.DeepEqual(got, []string{shaA, shaD}) {
		t.Fatalf("followed %v, want A then D only", got)
	}
	if n := len(r.runs()); n != 2 {
		t.Fatalf("%d deploy runs", n)
	}
}

// TestDeployFailedStartsFix: a failed workflow run gets the failed jobs' logs (16 KB each) and one fix
// session; its pull request is a deploy.fix event; deploy.rounds = 0 runs none.
func TestDeployFailedStartsFix(t *testing.T) {
	r := newRig(t)
	r.follow = func(sha string) (forge.WorkflowRun, Result) {
		return forge.WorkflowRun{ID: 12, Status: "completed", Conclusion: "failure", URL: "https://example.com/runs/12"},
			Result{Verdict: VerdictFailed, Reason: "the workflow run failed", Commit: sha}
	}
	id, err := r.run(shaA)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.fixes, []string{shaA + " ssh: connect refused"}) || !reflect.DeepEqual(r.acts.logs, []int64{12}) {
		t.Fatalf("fixes %v logs %v", r.fixes, r.acts.logs)
	}
	if !contains(r.types(id), core.EvDeployFix) {
		t.Fatalf("no deploy.fix: %v", r.types(id))
	}
	st := r.state(id)
	p := st.Pkg(core.DeployPkg(shaA))
	if p.Status != core.PkgWaiting || !strings.Contains(p.Reason, "pull/9") {
		t.Fatalf("%+v", p)
	}
	if len(r.sent) != 1 || !strings.Contains(r.sent[0].TitleText, "is waiting") || !strings.Contains(r.sent[0].BodyText, "https://example.com/runs/12") {
		t.Fatalf("%+v", r.sent)
	}

	r.cfg.Deploy.Rounds = 0
	id, err = r.run(shaB)
	if err != nil || len(r.fixes) != 1 {
		t.Fatalf("%v fixes %v", err, r.fixes)
	}
	st = r.state(id)
	if p := st.Pkg(core.DeployPkg(shaB)); p.Status != core.PkgFailed || !strings.Contains(p.Reason, "deploy.rounds is 0") {
		t.Fatalf("%+v", p)
	}
}

// TestDeployBillingNotifiedOnce: a deploy blocked by billing notifies once per blocked period; a deploy that
// succeeds ends the period.
func TestDeployBillingNotifiedOnce(t *testing.T) {
	r := newRig(t)
	blocked := true
	r.follow = func(sha string) (forge.WorkflowRun, Result) {
		if blocked {
			return forge.WorkflowRun{ID: 3, Blocked: true, BlockedReason: "spending limit"},
				Result{Verdict: VerdictWaiting, Stage: billingStage, Reason: "spending limit", Commit: sha}
		}
		return forge.WorkflowRun{ID: 4, Conclusion: "success", URL: "u"}, Result{Verdict: VerdictDone, Commit: sha}
	}
	for _, sha := range []string{shaA, shaB} {
		if _, err := r.run(sha); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.sent) != 1 || !strings.Contains(r.sent[0].BodyText, "GitHub billing is blocking the staging deploy of example-app; nothing was deployed") ||
		!strings.Contains(r.sent[0].BodyText, "https://github.com/settings/billing") || len(r.fixes) != 0 {
		t.Fatalf("%+v fixes %v", r.sent, r.fixes)
	}
	blocked = false
	_, _ = r.run(shaC)
	blocked = true
	_, _ = r.run(shaD)
	if len(r.sent) != 3 || !strings.Contains(r.sent[2].TitleText, "billing") {
		t.Fatalf("%+v", r.sent)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
