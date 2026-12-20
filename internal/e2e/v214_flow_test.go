package e2e

// The end-to-end tests of v2.14's flows (SPEC F1 to F5), with the real binary, cmd/fakeclaude and cmd/fakegh:
// three stored plans where two run at once and the third, which shares a file with the first, starts from the
// first's merged code; a /hold that leaves one plan stuck with a flow question while the others merge, and
// the answer retry that lands it; and a flow branch closed by one pull request with Copilot requested.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/mcp"
)

// flowConfig makes both logins reviewers and shortens the wait for CI.
const flowConfig = `[land]
reviewers = ["` + Login + `", "` + Reviewer + `"]
ci_timeout = "1s"

`

// flowWait is the longest a flow may take: its supervisor looks every flow.Poll.
const flowWait = 5 * time.Minute

// flowPlan is one stored plan of a flow test: one package that writes one file.
type flowPlan struct {
	name, prefix, title, pkg, file string
	sleepMS                        int // before the package commits
}

func (p flowPlan) head() string { return "feat/" + p.prefix }
func (p flowPlan) text() string { return "from plan " + p.name + "\n" }

// files is the plan as a stored plan: its own prefix and title, and an INTERFACES.md whose §1 table gives
// its package the one file it writes.
func (p flowPlan) files() map[string]string {
	files := planFiles([][]string{{p.pkg}})
	files["RUN.tsv"] = strings.NewReplacer("# prefix: "+Prefix+"\n", "# prefix: "+p.prefix+"\n",
		"# title: e2e test plan\n", "# title: "+p.title+"\n").Replace(files["RUN.tsv"])
	files["INTERFACES.md"] = "# " + p.title + ": interfaces\n\n## §1 Who owns which file\n\n" +
		"| Package | Files |\n|---|---|\n| " + p.pkg + " | `" + p.file + "` |\n"
	delete(files, "INTEGRATE.md")
	delete(files, "PROGRESS.md")
	return files
}

// store stores the plan and writes its package's script.
func (p flowPlan) store(t *testing.T, h *Harness) {
	t.Helper()
	putStored(t, h, p.name, p.files())
	var steps []Step
	if p.sleepMS > 0 {
		steps = append(steps, Step{"sleep_ms": p.sleepMS})
	}
	h.Script(p.pkg, append(steps,
		Step{"write": p.file, "text": p.text()},
		Step{"commit": p.prefix + "(" + p.pkg + "): write " + p.file},
		Step{"report": "PACKAGE: " + p.pkg + "\nSTATUS: done\n"}))
}

// noSystemd puts a systemd-run and a systemctl that always fail first on PATH: detached starts take the
// setsid way and no real systemd is asked anything.
func noSystemd(h *Harness) {
	h.T.Helper()
	dir := filepath.Join(h.Root, "no-systemd")
	for _, name := range []string{"systemd-run", "systemctl"} {
		h.WriteExecutable(filepath.Join(dir, name), []byte("#!/bin/sh\necho '"+name+": not in this test' >&2\nexit 1\n"))
	}
	for i, kv := range h.Env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			h.Env[i] = "PATH=" + dir + string(os.PathListSeparator) + v
		}
	}
}

// flowHarness is a harness for a flow: the land's config, a forge that merges into the remote and opens
// pull requests with a passing check (headTpl adds fields for one head branch), the main checkout on main
// with no plan in it and pushed, no systemd, and the plans stored.
func flowHarness(t *testing.T, headTpl map[string]map[string]any, plans ...flowPlan) (*Harness, *Forge) {
	t.Helper()
	h := New(t)
	h.EditConfig("[notify]\n", flowConfig+"[notify]\n")
	f := h.Forge()
	noPlanInRepo(h)
	h.Git("push", "-q", "origin", Base)
	f.write("repo.json", map[string]any{"name_with_owner": Login + "/example-app", "merge_in_remote": true})
	f.write("new-pr.json", map[string]any{
		"default": map[string]any{"checks": []GHCheck{{Name: "test", State: "pass"}}},
		"by_head": headTpl,
	})
	noSystemd(h)
	waitSupervisors(t, h)
	for _, p := range plans {
		p.store(t, h)
	}
	return h, f
}

// createFlow runs `wavego flow create` with args and returns its JSON answer.
func createFlow(t *testing.T, h *Harness, args ...string) mcp.FlowCreateOut {
	t.Helper()
	out := mustRun(t, h, 0, append(append([]string{"flow", "create"}, args...), "--json")...)
	// The supervisor's start lines come before the JSON on stdout (an integration note of this package).
	text := out
	if i := strings.Index(out, "\n{"); i >= 0 && !strings.HasPrefix(out, "{") {
		text = out[i+1:]
	}
	var res mcp.FlowCreateOut
	err := json.Unmarshal([]byte(text), &res)
	if res.Flow != "" {
		t.Cleanup(func() { endFlowSupervisor(t, h, res.Flow) })
	}
	if err != nil || res.Flow == "" {
		t.Fatalf("flow create --json: %v\n%s", err, out)
	}
	return res
}

// flowDir is the folder of flow id in the harness's store.
func flowDir(t *testing.T, h *Harness, id string) string {
	t.Helper()
	s := flow.Store{Home: h.Home}
	project, err := s.Find(id)
	if err != nil {
		t.Fatalf("flow %s: %v", id, err)
	}
	return s.Dir(project, id)
}

// flowState opens flow id; ok is false while it cannot be read.
func flowState(h *Harness, id string) (flow.State, bool) {
	s := flow.Store{Home: h.Home}
	project, err := s.Find(id)
	if err != nil {
		return flow.State{}, false
	}
	st, err := s.Open(project, id)
	return st, err == nil
}

// flowEvents reads the events of flow id.
func flowEvents(t *testing.T, h *Harness, id string) []flow.Event {
	t.Helper()
	file, err := os.Open(filepath.Join(flowDir(t, h, id), "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var out []flow.Event
	sc := bufio.NewScanner(file)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var e flow.Event
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Type != "" {
			out = append(out, e)
		}
	}
	return out
}

// flowDump is the flow's events and supervisor log with every run's, for a failure message.
func flowDump(t *testing.T, h *Harness, id string) string {
	t.Helper()
	dir := flowDir(t, h, id)
	ev, _ := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	log, _ := os.ReadFile(filepath.Join(dir, "supervisor.log"))
	return "flow events:\n" + string(ev) + "flow supervisor log:\n" + string(log) + "runs:\n" + dump(t, h)
}

// waitFlow polls flow id until ok holds; the test fails after flowWait.
func waitFlow(t *testing.T, h *Harness, id, what string, ok func(flow.State) bool) flow.State {
	t.Helper()
	deadline := time.Now().Add(flowWait)
	for {
		if st, read := flowState(h, id); read && ok(st) {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s\n%s", what, flowDump(t, h, id))
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// endFlowSupervisor waits for the flow's supervisor to exit, so the temporary folders can go; one still
// looking at an unfinished flow (a test that failed) is sent SIGTERM first.
func endFlowSupervisor(t *testing.T, h *Harness, id string) {
	st, ok := flowState(h, id)
	if !ok || st.PID <= 0 {
		return
	}
	if st.Status != flow.FlowFinished && st.Status != flow.FlowStopped {
		_ = syscall.Kill(st.PID, syscall.SIGTERM)
	}
	deadline := time.Now().Add(runWait)
	for syscall.Kill(st.PID, 0) == nil && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
}

// planOf returns the plan name of the flow state.
func planOf(st flow.State, name string) flow.PlanState {
	for _, p := range st.Plans {
		if p.Name == name {
			return p
		}
	}
	return flow.PlanState{}
}

// planIs returns a predicate: each plan named is in state.
func planIs(state string, names ...string) func(flow.State) bool {
	return func(st flow.State) bool {
		for _, n := range names {
			if planOf(st, n).State != state {
				return false
			}
		}
		return true
	}
}

// eventIndex returns the index of the first event of typ for plan ("" any) at or after from, -1 when none.
func eventIndex(evs []flow.Event, from int, typ, plan string) int {
	for i := max(from, 0); i < len(evs); i++ {
		if evs[i].Type == typ && (plan == "" || evs[i].Plan == plan) {
			return i
		}
	}
	return -1
}

// landReads returns the answers every land run read, by pull request number, oldest first.
func landReads(t *testing.T, h *Harness) map[int][]string {
	t.Helper()
	type read struct {
		at     time.Time
		number int
		answer string
	}
	var reads []read
	for _, dir := range runDirs(h) {
		if !strings.HasPrefix(filepath.Base(dir), core.LandPrefix+"-") {
			continue
		}
		for _, e := range readEvents(t, dir) {
			var d core.LandReadData
			if e.Type == core.EvLandRead && e.Decode(&d) == nil {
				reads = append(reads, read{e.Time, d.Number, d.Answer})
			}
		}
	}
	slices.SortStableFunc(reads, func(a, b read) int { return a.at.Compare(b.at) })
	out := map[int][]string{}
	for _, r := range reads {
		out[r.number] = append(out[r.number], r.answer)
	}
	return out
}

// rawPR reads pull request n as fakegh keeps it, every field.
func rawPR(t *testing.T, f *Forge, n int) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.Dir, fmt.Sprintf("pr-%d.json", n)))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// remoteGit runs git on the forge's bare repository.
func remoteGit(h *Harness, f *Forge, args ...string) string {
	h.T.Helper()
	return h.GitIn(h.Root, append([]string{"--git-dir", f.Remote}, args...)...)
}

// remoteHas reports whether file is in the tree of ref in the remote.
func remoteHas(h *Harness, f *Forge, ref, file string) bool {
	return remoteGit(h, f, "ls-tree", "--name-only", ref, file) == file
}

// mainUnchanged checks that the main checkout is still on Base at head, with a clean tree.
func mainUnchanged(t *testing.T, h *Harness, head string) {
	t.Helper()
	if b := h.Git("branch", "--show-current"); b != Base {
		t.Errorf("the main checkout is on %q, want %s: a flow never changes the main folder", b, Base)
	}
	if got := h.Git("rev-parse", "HEAD"); got != head {
		t.Errorf("the main checkout's HEAD moved from %s to %s", head, got)
	}
	if s := h.Git("status", "--porcelain"); s != "" {
		t.Errorf("the main checkout is not clean:\n%s", s)
	}
}

// TestE2EV214FlowLanesHoldRetry: a flow of three stored plans, alpha and beta apart and gamma sharing a file
// with alpha. alpha and beta run at once; each pull request is landed with --reviewed; gamma starts after
// alpha merged, from alpha's merged code. A /hold on beta's pull request leaves beta stuck with a flow question
// while alpha and gamma merge; once the hold is gone, the answer retry lands beta and the flow finishes. The
// main folder is never changed (SPEC F1 to F4).
func TestE2EV214FlowLanesHoldRetry(t *testing.T) {
	fullSet(t)
	t.Parallel()
	alpha := flowPlan{name: "alpha", prefix: "fa", title: "Plan alpha", pkg: "1.1", file: "shared/a.txt"}
	// beta commits late: fakeclaude's integration merges every unmerged wt/ branch of the repository, so
	// beta's package branch must not have a commit while alpha integrates (asserted below).
	beta := flowPlan{name: "beta", prefix: "fb", title: "Plan beta", pkg: "1.2", file: "other/b.txt", sleepMS: 8000}
	gamma := flowPlan{name: "gamma", prefix: "fc", title: "Plan gamma", pkg: "1.3", file: "shared/a.txt"}
	hold := map[string]map[string]any{beta.head(): {"comments": []GHComment{{ID: 901, Author: Reviewer, Body: "/hold"}}}}
	h, f := flowHarness(t, hold, alpha, beta, gamma)
	head := h.Git("rev-parse", "HEAD")

	res := createFlow(t, h, alpha.name, beta.name, gamma.name)
	id := res.Flow
	if res.Target != Base || !slices.Equal(res.Lanes[0], []string{alpha.name, gamma.name}) || len(res.Lanes) != 2 ||
		!slices.Equal(res.Lanes[1], []string{beta.name}) {
		t.Errorf("flow create: target %q, lanes %q; want %s and [[alpha gamma] [beta]]", res.Target, res.Lanes, Base)
	}
	for _, p := range res.Plans {
		switch p.Plan {
		case gamma.name:
			if !slices.Equal(p.WaitsFor, []string{alpha.name}) || len(p.Why) != 1 || !strings.Contains(p.Why[0], alpha.file) {
				t.Errorf("gamma waits for %q because %q; want alpha, sharing %s", p.WaitsFor, p.Why, alpha.file)
			}
		default:
			if len(p.WaitsFor) != 0 {
				t.Errorf("%s waits for %q; want nothing", p.Plan, p.WaitsFor)
			}
		}
	}

	// beta's land meets the /hold: beta is stuck with a flow question; alpha and gamma merge all the same.
	qid := "f:" + id + ":" + beta.name
	st := waitFlow(t, h, id, "beta stuck while alpha and gamma merged", func(st flow.State) bool {
		return planIs(flow.PlanMerged, alpha.name, gamma.name)(st) && planOf(st, beta.name).State == flow.PlanStuck
	})
	b := planOf(st, beta.name)
	if b.Question != qid || b.PR == 0 || !strings.Contains(b.Reason, "/hold") || st.Status != flow.FlowRunning {
		t.Fatalf("beta stuck as %+v in a flow %s; want question %s and the /hold as its reason\n%s", b, st.Status, qid, flowDump(t, h, id))
	}
	var status mcp.FlowStatusOut
	if out := mustRun(t, h, 0, "flow", "status", id, "--json"); json.Unmarshal([]byte(out), &status) != nil {
		t.Fatalf("flow status --json:\n%s", out)
	}
	for _, p := range status.Plans {
		if p.Plan == beta.name && (p.State != flow.PlanStuck || p.Question != qid || p.PR != b.PR) {
			t.Errorf("flow status shows beta as %+v", p)
		}
	}
	if out := mustRun(t, h, 0, "questions", "--json"); !strings.Contains(out, qid) {
		t.Errorf("wavego questions does not list the flow question %s:\n%s", qid, out)
	}

	// The reviewer takes the /hold back; the answer retry queues beta's land again.
	pr := rawPR(t, f, b.PR)
	delete(pr, "comments")
	f.write(fmt.Sprintf("pr-%d.json", b.PR), pr)
	if out := mustRun(t, h, 0, "flow", "answer", id, beta.name, "retry"); !strings.Contains(out, "queued again") {
		t.Errorf("flow answer retry said:\n%s", out)
	}
	st = waitFlow(t, h, id, "the flow finished", func(st flow.State) bool { return st.Status == flow.FlowFinished })
	if !planIs(flow.PlanMerged, alpha.name, beta.name, gamma.name)(st) {
		t.Fatalf("the finished flow: %+v, want every plan merged\n%s", st.Plans, flowDump(t, h, id))
	}

	// The order of events: alpha and beta both started before any run ended; gamma after alpha merged;
	// beta merged only after its question was answered.
	evs := flowEvents(t, h, id)
	firstEnd := eventIndex(evs, 0, "plan.run_ended", "")
	for _, p := range []flowPlan{alpha, beta} {
		if i := eventIndex(evs, 0, "plan.started", p.name); i < 0 || i > firstEnd {
			t.Errorf("%s started at event %d, after the first run ended (%d): alpha and beta run at once", p.name, i, firstEnd)
		}
	}
	if g, a := eventIndex(evs, 0, "plan.started", gamma.name), eventIndex(evs, 0, "plan.merged", alpha.name); g < 0 || a < 0 || g < a {
		t.Errorf("gamma started at event %d, alpha merged at %d: gamma waits for alpha", g, a)
	}
	stuck := eventIndex(evs, 0, "plan.stuck", beta.name)
	answered := eventIndex(evs, stuck, "plan.answered", beta.name)
	if stuck < 0 || answered < 0 || eventIndex(evs, answered, "plan.merged", beta.name) < 0 || eventIndex(evs, 0, "plan.merged", beta.name) < answered {
		t.Errorf("beta: stuck at %d, answered at %d; want it merged only after the answer", stuck, answered)
	}
	for _, p := range []flowPlan{alpha, gamma} {
		if eventIndex(evs, 0, "plan.stuck", p.name) >= 0 {
			t.Errorf("%s was stuck; only beta has a /hold", p.name)
		}
	}

	// GitHub: one pull request per plan, from its feature branch into main, each merged once, beta last; every
	// land read it with --reviewed, beta's first land met the /hold.
	numbers := map[string]int{}
	for _, c := range changesOf(f.Changes(), "create") {
		for _, p := range []flowPlan{alpha, beta, gamma} {
			if c.Body != "" && strings.Contains(c.Body, p.title) {
				numbers[p.name] = c.Number
			}
		}
	}
	var merged []int
	for _, c := range changesOf(f.Changes(), "merge") {
		merged = append(merged, c.Number)
	}
	if len(numbers) != 3 || len(merged) != 3 || merged[2] != numbers[beta.name] {
		t.Errorf("pull requests %v, merges %v: want one per plan, beta merged last", numbers, merged)
	}
	for _, p := range []flowPlan{alpha, beta, gamma} {
		got := f.ReadPR(numbers[p.name])
		if got.Head != p.head() || got.Base != Base || got.State != "merged" || numbers[p.name] != planOf(st, p.name).PR {
			t.Errorf("%s's pull request: %+v; want %s into %s, merged, and the flow's #%d", p.name, got, p.head(), Base, planOf(st, p.name).PR)
		}
	}
	reads := landReads(t, h)
	want := map[int][]string{numbers[alpha.name]: {"reviewed"}, numbers[gamma.name]: {"reviewed"}, numbers[beta.name]: {"hold", "reviewed"}}
	for n, w := range want {
		if !slices.Equal(reads[n], w) {
			t.Errorf("the lands read #%d as %q, want %q", n, reads[n], w)
		}
	}

	// The code: gamma's branch was cut from main with alpha merged; each pull request holds only its own
	// plan's file; main ends with all three.
	squash := remoteGit(h, f, "log", "--format=%H", "--fixed-strings", "--grep", fmt.Sprintf("%s (#%d)", alpha.title, numbers[alpha.name]), Base)
	if squash == "" {
		t.Fatalf("no merge commit of alpha on %s:\n%s", Base, remoteGit(h, f, "log", "--oneline", Base))
	}
	if _, code := h.execGit("--git-dir", f.Remote, "merge-base", "--is-ancestor", squash, gamma.head()); code != 0 {
		t.Errorf("%s does not hold alpha's merge %s: gamma did not start from alpha's merged code", gamma.head(), squash)
	}
	if remoteHas(h, f, alpha.head(), beta.file) || remoteHas(h, f, beta.head(), alpha.file) {
		t.Errorf("alpha's and beta's branches hold each other's file: their runs mixed")
	}
	if got := remoteGit(h, f, "show", Base+":"+gamma.file); got+"\n" != gamma.text() {
		t.Errorf("%s on %s is %q, want gamma's", gamma.file, Base, got)
	}
	if !remoteHas(h, f, Base, beta.file) {
		t.Errorf("%s is not on %s", beta.file, Base)
	}
	mainUnchanged(t, h, head)
}

// TestE2EV214FlowBranch: with --branch, flow/<name> is made from main and pushed; both plans (the second
// sharing a file with the first) run and land into it, and at the end one pull request from it into main is
// opened, titled with the flow's name and plan count, listing each plan, with Copilot requested, and never
// landed; main stays as it was (SPEC F3 step 5, F5).
func TestE2EV214FlowBranch(t *testing.T) {
	fullSet(t)
	t.Parallel()
	delta := flowPlan{name: "delta", prefix: "fd", title: "Plan delta", pkg: "2.1", file: "shared/d.txt"}
	epsilon := flowPlan{name: "epsilon", prefix: "fe", title: "Plan epsilon", pkg: "2.2", file: "shared/d.txt"}
	h, f := flowHarness(t, nil, delta, epsilon)
	head := h.Git("rev-parse", "HEAD")
	mainAt := f.RemoteHead(Base)
	const target = "flow/nightly"

	res := createFlow(t, h, delta.name, epsilon.name, "--branch", "--name", "nightly")
	if res.Target != target {
		t.Errorf("flow create aims at %q, want %s", res.Target, target)
	}
	if got := f.RemoteHead(target); got != mainAt {
		t.Errorf("%s on the remote is at %q, want %s's %s", target, got, Base, mainAt)
	}
	st := waitFlow(t, h, res.Flow, "the flow finished", func(st flow.State) bool { return st.Status == flow.FlowFinished })
	if !planIs(flow.PlanMerged, delta.name, epsilon.name)(st) || st.PRURL == "" {
		t.Fatalf("the finished flow: %+v, pull request %q\n%s", st.Plans, st.PRURL, flowDump(t, h, res.Flow))
	}

	var closing GHChange
	for _, c := range changesOf(f.Changes(), "create") {
		if strings.HasSuffix(st.PRURL, fmt.Sprintf("/pull/%d", c.Number)) {
			closing = c
		}
	}
	if closing.Number == 0 {
		t.Fatalf("no pull request of fakegh is the flow's %s", st.PRURL)
	}
	cp := f.ReadPR(closing.Number)
	if cp.Head != target || cp.Base != Base || cp.Title != "Flow nightly: 2 plans" || cp.State == "merged" {
		t.Errorf("the closing pull request: %+v; want %s into %s, titled \"Flow nightly: 2 plans\", open", cp, target, Base)
	}
	for _, p := range []flowPlan{delta, epsilon} {
		if line := p.title + " (" + p.name + "): " + planOf(st, p.name).PRURL + ": merged"; !strings.Contains(cp.Body, line) {
			t.Errorf("the closing pull request's body lacks %q:\n%s", line, cp.Body)
		}
	}
	copilot := false
	for _, c := range changesOf(f.Changes(), "request_review") {
		copilot = copilot || (c.Number == closing.Number && c.Login == "@copilot")
	}
	if !copilot {
		t.Errorf("no Copilot review was requested on the closing pull request #%d: %+v", closing.Number, changesOf(f.Changes(), "request_review"))
	}
	for _, c := range changesOf(f.Changes(), "merge") {
		if c.Number == closing.Number {
			t.Errorf("the flow merged its closing pull request #%d", c.Number)
		}
	}

	// Each plan's pull request aimed at the flow branch and merged into it; main did not move.
	for _, p := range []flowPlan{delta, epsilon} {
		got := f.ReadPR(planOf(st, p.name).PR)
		if got.Head != p.head() || got.Base != target || got.State != "merged" {
			t.Errorf("%s's pull request: %+v; want %s into %s, merged", p.name, got, p.head(), target)
		}
	}
	if got := remoteGit(h, f, "show", target+":"+epsilon.file); got+"\n" != epsilon.text() {
		t.Errorf("%s on %s is %q, want epsilon's", epsilon.file, target, got)
	}
	if got := f.RemoteHead(Base); got != mainAt {
		t.Errorf("%s on the remote moved from %s to %s: the flow lands only into %s", Base, mainAt, got, target)
	}
	mainUnchanged(t, h, head)
}
