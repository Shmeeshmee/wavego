package e2e

// The end-to-end scenarios of the v2.18 SPEC, with cmd/fakegh as GitHub and its GitHub Actions runs: a land
// merges into main and the deploy it starts finds the workflow run of the merge commit and succeeds, with its
// notification (D2, D3); a failed workflow run gives a fix session that commits, and a pull request "Fix the
// staging deploy of …" with Copilot requested (D4); and a run that never started for the account's payments
// ends waiting at stage billing, tells the owner once and runs nothing locally (D4).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// deployWorkflow is the workflow file of the harness's repository in deploy.targets.
const deployWorkflow = "deploy-staging.yml"

// deployFinishWait is the longest the detached deploy after a land may take to finish.
const deployFinishWait = 2 * time.Minute

// ghRun is a workflow run as fakegh reads it from runs.json (cmd/fakegh, WorkflowRun).
type ghRun struct {
	ID         int64   `json:"id"`
	Workflow   string  `json:"workflow"`
	HeadSHA    string  `json:"head_sha"`
	Branch     string  `json:"branch,omitempty"`
	Status     string  `json:"status,omitempty"`
	Conclusion string  `json:"conclusion,omitempty"`
	Jobs       []ghJob `json:"jobs,omitempty"`
}

// ghJob is a job of a workflow run (cmd/fakegh, Job).
type ghJob struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Conclusion string `json:"conclusion,omitempty"`
	Log        string `json:"log,omitempty"`
	Blocked    string `json:"blocked,omitempty"`
}

// deployHarness is a land harness whose repository deploys to staging through deployWorkflow, with the
// workflow file on main, merges that land in the remote, and desktop notifications recorded by a fake
// notify-send in the file it returns, title and text of each followed by a line ---.
func deployHarness(t *testing.T) (*Harness, *Forge, string) {
	t.Helper()
	h, f := landHarness(t)
	h.EditConfig("[notify]\ndesktop = false\n", "[mcp]\nallow_repos = [\""+h.Repo+"\"]\n\n[deploy]\ntargets = [\""+h.Repo+"="+
		deployWorkflow+"\"]\ntimeout = \"1m\"\nrounds = 1\n\n[notify]\ndesktop = true\n")
	f.write("repo.json", map[string]any{"name_with_owner": Login + "/example-app", "default_branch": Base, "merge_in_remote": true})
	onBase(h, map[string]string{".github/workflows/" + deployWorkflow: "on:\n  push:\n    branches: [main]\n  workflow_dispatch:\n"})

	notes := filepath.Join(h.Root, "desktop.txt")
	bin := filepath.Join(h.Root, "notify-bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	// notify-send --app-name=wavego <title> <text>
	h.WriteExecutable(filepath.Join(bin, "notify-send"), []byte("#!/bin/sh\nshift\nprintf '%s\\n%s\\n---\\n' \"$1\" \"$2\" >> "+notes+"\n"))
	for i, kv := range h.Env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			h.Env[i] = "PATH=" + bin + string(os.PathListSeparator) + v
		}
	}
	h.Env = append(h.Env, "DBUS_SESSION_BUS_ADDRESS=unix:path="+filepath.Join(h.Root, "no-bus"))
	return h, f, notes
}

// desktopNotes returns the title and text of every desktop notification, oldest first.
func desktopNotes(t *testing.T, path string) [][2]string {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out [][2]string
	for _, block := range strings.Split(string(b), "---\n") {
		if title, text, ok := strings.Cut(strings.TrimSuffix(block, "\n"), "\n"); ok {
			out = append(out, [2]string{title, text})
		}
	}
	return out
}

// notesTitled returns the notifications whose title starts with prefix.
func notesTitled(notes [][2]string, prefix string) [][2]string {
	var out [][2]string
	for _, n := range notes {
		if strings.HasPrefix(n[0], prefix) {
			out = append(out, n)
		}
	}
	return out
}

// deployRuns returns the folders of the deploy runs in the store.
func deployRuns(h *Harness) []string {
	var out []string
	for _, d := range runDirs(h) {
		if strings.HasPrefix(filepath.Base(d), core.DeployPrefix+"-") {
			out = append(out, d)
		}
	}
	return out
}

// deployEnd returns the deploy.finished of a deploy run's events; the test fails when there is not one.
func deployEnd(t *testing.T, h *Harness, evs []core.Event) core.DeployFinishedData {
	t.Helper()
	ends := eventsOf[core.DeployFinishedData](t, evs, core.EvDeployFinished)
	if len(ends) != 1 {
		t.Fatalf("%d deploy.finished, want 1\n%s", len(ends), dump(t, h))
	}
	return ends[0]
}

// runsQueries returns the commits asked for in the gh calls that list deployWorkflow's runs.
func runsQueries(calls [][]string) []string {
	var out []string
	for _, argv := range calls {
		for _, a := range argv {
			if !strings.Contains(a, "actions/workflows/"+deployWorkflow+"/runs") {
				continue
			}
			_, q, _ := strings.Cut(a, "head_sha=")
			q, _, _ = strings.Cut(q, "&")
			out = append(out, q)
		}
	}
	return out
}

// callsWith counts the gh calls one of whose arguments contains s.
func callsWith(calls [][]string, s string) int {
	n := 0
	for _, argv := range calls {
		if strings.Contains(strings.Join(argv, " "), s) {
			n++
		}
	}
	return n
}

// ghCreate is a change "create" of changes.jsonl: a pull request fakegh was asked to open.
type ghCreate struct {
	Number            int
	Title, Base, Head string
}

// createdPRs returns the pull requests fakegh was asked to open, oldest first.
func createdPRs(t *testing.T, f *Forge) []ghCreate {
	t.Helper()
	var out []ghCreate
	f.lines("changes.jsonl", func(b []byte) {
		var c struct {
			Op     string `json:"op"`
			Number int    `json:"number"`
			Title  string `json:"title"`
			Base   string `json:"base"`
			Head   string `json:"head"`
		}
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatalf("changes.jsonl: %v", err)
		}
		if c.Op == "create" {
			out = append(out, ghCreate{c.Number, c.Title, c.Base, c.Head})
		}
	})
	return out
}

// TestE2EV218LandDeploys: a land merges pull request #1 into main in the remote and, once its run finished,
// starts the deploy of the merge commit in the background; the deploy finds the workflow run of that commit
// without dispatching it, ends done, and tells the owner "Deployed <sha> to staging" with the run's link
// (SPEC D2, D3).
func TestE2EV218LandDeploys(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f, notes := deployHarness(t)
	f.write("runs.json", []ghRun{{ID: 7001, Workflow: deployWorkflow, Branch: Base, Conclusion: "success",
		Jobs: []ghJob{{ID: 70011, Name: "deploy", Log: "deployed\n"}}}})
	f.Branch(demoBranch(1), "origin/"+Base, "demo-1.txt")
	f.PR(approvedPR(1, GHCheck{Name: "test", State: "pass"}))

	out := mustRun(t, h, 0, "land", "--pr", "1")
	if !strings.Contains(out, "deploy of ") {
		t.Errorf("the land does not say it started the deploy:\n%s", out)
	}
	merge := f.RemoteHead(Base)
	var dir string
	var evs []core.Event
	for deadline := time.Now().Add(deployFinishWait); ; {
		if ds := deployRuns(h); len(ds) == 1 {
			dir = ds[0]
			if evs = readEvents(t, dir); count(evs, core.EvRunFinished, "") > 0 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no deploy finished within %s\nland:\n%s\n%s", deployFinishWait, out, dump(t, h))
		}
		time.Sleep(200 * time.Millisecond)
	}
	if v := verdicts(t, readEvents(t, landRun(t, h)))["pr-1"]; v.Verdict != core.VerdictMerged {
		t.Fatalf("pr-1: %+v, want merged\n%s", v, dump(t, h))
	}
	end := deployEnd(t, h, evs)
	short := merge[:7]
	if end.Verdict != core.VerdictDone || !strings.Contains(end.Reason, "Deployed "+short+" to staging") {
		t.Fatalf("deploy.finished %+v, want done for %s\n%s", end, short, dump(t, h))
	}
	if n := count(evs, core.EvPkgFinalized, string(core.DeployPkg(merge))); n != 1 {
		t.Errorf("%d pkg.finalized of %s, want 1", n, core.DeployPkg(merge))
	}
	runURL := "https://github.com/" + Login + "/example-app/actions/runs/7001"
	if rs := eventsOf[core.DeployRunData](t, evs, core.EvDeployRun); len(rs) != 1 || rs[0].ID != 7001 || rs[0].URL != runURL {
		t.Errorf("deploy.run %+v, want the run 7001", rs)
	}
	qs := runsQueries(f.Calls())
	if len(qs) == 0 {
		t.Fatal("the deploy never read the workflow's runs")
	}
	for _, q := range qs {
		if q != merge {
			t.Errorf("the runs were read for %q, want the merge commit %s", q, merge)
		}
	}
	if ds := changesOf(f.Changes(), "dispatch"); len(ds) != 0 {
		t.Errorf("dispatches %+v, want none: the run had started", ds)
	}
	if n := len(h.Calls()); n != 0 {
		t.Errorf("%d session(s), want none", n)
	}
	// The notification is sent after deploy.finished is written, so wait for it rather than read it once.
	var got [][2]string
	for deadline := time.Now().Add(30 * time.Second); ; {
		got = notesTitled(desktopNotes(t, notes), "Deployed "+short+" to staging")
		if (len(got) == 1 && strings.Contains(got[0][1], runURL)) || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(got) != 1 || !strings.Contains(got[0][1], runURL) {
		t.Fatalf("deploy notifications %q, want one with the run's link %s\nall: %q", got, runURL, desktopNotes(t, notes))
	}
}

// landRun is the folder of the one land run in the store.
func landRun(t *testing.T, h *Harness) string {
	t.Helper()
	var out []string
	for _, d := range runDirs(h) {
		if !strings.HasPrefix(filepath.Base(d), core.DeployPrefix+"-") {
			out = append(out, d)
		}
	}
	if len(out) != 1 {
		t.Fatalf("%d land runs %v, want 1", len(out), out)
	}
	return out[0]
}

// TestE2EV218DeployFailFix: the workflow run of main's head failed in its deploy job; the deploy reads the
// failed job's log, runs one fix session in ../repo-deploy-<sha> on fix/deploy-<sha> whose brief has the log,
// pushes its commit and opens "Fix the staging deploy of <sha>" into main with Copilot requested, naming the
// failed run; nothing is merged, and the deploy ends waiting (SPEC D4).
func TestE2EV218DeployFailFix(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f, notes := deployHarness(t)
	sha := f.RemoteHead(Base)
	short := sha[:7]
	failure := "Error: config/staging.env does not exist"
	f.write("runs.json", []ghRun{{ID: 7101, Workflow: deployWorkflow, HeadSHA: sha, Branch: Base, Conclusion: "failure",
		Jobs: []ghJob{
			{ID: 71011, Name: "build", Log: "built\n"},
			{ID: 71012, Name: "deploy", Conclusion: "failure", Log: "copying files\n" + failure + "\n"},
		}}})
	h.Script("deploy-"+short, []Step{
		{"write": "config/staging.env", "text": "APP_ENV=staging\n"},
		{"commit": "fix(deploy): add config/staging.env"},
		{"report": "PACKAGE: deploy-" + short + "\nSTATUS: done\nCHANGED: added config/staging.env, which the deploy job copies\n"},
	})

	out := mustRun(t, h, 0, "deploy", "--commit", sha)
	dirs := deployRuns(h)
	if len(dirs) != 1 {
		t.Fatalf("%d deploy runs, want 1\n%s", len(dirs), out)
	}
	evs := readEvents(t, dirs[0])
	end := deployEnd(t, h, evs)
	if end.Verdict != core.VerdictWaiting || end.Stage != core.StagePR {
		t.Fatalf("deploy.finished %+v, want waiting at stage pr\n%s\n%s", end, out, dump(t, h))
	}
	calls := h.Calls()
	if len(calls) != 1 {
		t.Fatalf("%d session(s), want the one fix session\n%s", len(calls), dump(t, h))
	}
	if want := filepath.Join(h.Root, "repo-deploy-"+short); calls[0].Cwd != want {
		t.Errorf("the fix session ran in %s, want %s", calls[0].Cwd, want)
	}
	brief, err := os.ReadFile(filepath.Join(dirs[0], "packages", "deploy-"+short, "brief.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{failure, deployWorkflow, sha} {
		if !strings.Contains(string(brief), want) {
			t.Errorf("the fix session's brief lacks %q", want)
		}
	}
	if n := callsWith(f.Calls(), "actions/jobs/71012/logs"); n != 1 {
		t.Errorf("%d reads of the failed job's log, want 1", n)
	}
	if n := callsWith(f.Calls(), "actions/jobs/71011/logs"); n != 0 {
		t.Errorf("%d reads of the job that passed, want none", n)
	}

	branch := "fix/deploy-" + short
	fixHead := f.RemoteHead(branch)
	if fixHead == "" {
		t.Fatalf("the remote has no %s", branch)
	}
	if msg := strings.TrimSpace(h.GitIn(h.Root, "--git-dir", f.Remote, "log", "-1", "--format=%s", fixHead)); msg != "fix(deploy): add config/staging.env" {
		t.Errorf("the head of %s is %q, want the fix session's commit", branch, msg)
	}
	creates := createdPRs(t, f)
	if len(creates) != 1 {
		t.Fatalf("pull requests created %+v, want 1", creates)
	}
	c := creates[0]
	if c.Title != "Fix the staging deploy of "+short || c.Base != Base || c.Head != branch {
		t.Errorf("the pull request %+v, want %q from %s into %s", c, "Fix the staging deploy of "+short, branch, Base)
	}
	runURL := "https://github.com/" + Login + "/example-app/actions/runs/7101"
	p := f.ReadPR(c.Number)
	for _, want := range []string{runURL, "`deploy`", "added config/staging.env"} {
		if !strings.Contains(p.Body, want) {
			t.Errorf("the pull request's body lacks %q:\n%s", want, p.Body)
		}
	}
	copilot := false
	for _, argv := range f.Calls() {
		line := strings.Join(argv, " ")
		copilot = copilot || strings.HasPrefix(line, "pr edit ") && strings.Contains(line, "--add-reviewer")
	}
	if !copilot {
		t.Error("Copilot was not requested on the fix's pull request")
	}
	if ms := changesOf(f.Changes(), "merge"); len(ms) != 0 {
		t.Errorf("merges %+v, want none: the deploy never merges its fix", ms)
	}
	if fixes := eventsOf[core.DeployFixData](t, evs, core.EvDeployFix); len(fixes) == 0 || !strings.HasSuffix(fixes[0].PR, "/pull/"+strconv.Itoa(c.Number)) {
		t.Errorf("deploy.fix %+v, want the pull request #%d", fixes, c.Number)
	}
	if got := notesTitled(desktopNotes(t, notes), "The staging deploy of "+short); len(got) != 1 {
		t.Errorf("notifications %q, want one that the deploy waits", desktopNotes(t, notes))
	}
}

// TestE2EV218DeployBilling: the workflow run of main's head never started because of the account's payments;
// the deploy ends waiting at stage billing, reads no log, starts no session and no worktree, and tells the
// owner once with the billing link; a second deploy in the same blocked period tells nothing (SPEC D4).
func TestE2EV218DeployBilling(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f, notes := deployHarness(t)
	sha := f.RemoteHead(Base)
	short := sha[:7]
	f.write("runs.json", []ghRun{{ID: 7201, Workflow: deployWorkflow, HeadSHA: sha, Branch: Base, Conclusion: "failure",
		Jobs: []ghJob{{ID: 72011, Name: "deploy", Blocked: accountBlocked}}}})

	for i := 1; i <= 2; i++ {
		out := mustRun(t, h, 0, "deploy", "--commit", sha)
		dirs := deployRuns(h)
		if len(dirs) != i {
			t.Fatalf("%d deploy runs after deploy %d, want %d\n%s", len(dirs), i, i, out)
		}
	}
	for _, dir := range deployRuns(h) {
		end := deployEnd(t, h, readEvents(t, dir))
		if end.Verdict != core.VerdictWaiting || end.Stage != "billing" {
			t.Errorf("deploy.finished %+v, want waiting at stage billing\n%s", end, dump(t, h))
		}
	}
	if n := len(h.Calls()); n != 0 {
		t.Errorf("%d session(s), want none: nothing runs locally", n)
	}
	if n := callsWith(f.Calls(), "/logs"); n != 0 {
		t.Errorf("%d job log reads, want none", n)
	}
	if _, err := os.Stat(filepath.Join(h.Root, "repo-deploy-"+short)); err == nil {
		t.Error("a fix worktree was made")
	}
	if cs := createdPRs(t, f); len(cs) != 0 {
		t.Errorf("pull requests %+v, want none", cs)
	}
	all := desktopNotes(t, notes)
	got := notesTitled(all, "GitHub billing is blocking the staging deploy of repo")
	if len(got) != 1 {
		t.Fatalf("billing notifications %q, want one for the blocked period\nall: %q", got, all)
	}
	for _, want := range []string{"GitHub billing is blocking the staging deploy of repo; nothing was deployed. Add funds or raise the limit, then run wavego deploy.",
		"https://github.com/settings/billing"} {
		if !strings.Contains(got[0][1], want) {
			t.Errorf("the billing notification lacks %q:\n%s", want, got[0][1])
		}
	}
	if len(all) != 1 {
		t.Errorf("notifications %q, want only the billing one", all)
	}
}
