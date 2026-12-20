package tickets

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/ticketmerge"
)

var update = flag.Bool("update", false, "rewrite the golden files of internal/tickets/testdata")

// flowEnv is one repository's flow with fakes: the issue forge, the planning session, the runs and the land.
type flowEnv struct {
	t     *testing.T
	home  string
	cfg   config.Tickets
	f     *forgetest.Issues
	clock time.Time

	plans   map[int]PlanResult // what planning issue n gives
	starts  []string           // "plan after"
	runs    map[string]RunInfo // by run id
	lands   []int
	land    func(pr int) (string, error)
	full    bool // the machine's queue has no place for a planning session
	planned int  // planning sessions asked for
	// startFails is how many of the next starts fail.
	startFails int
	resumes    []string // the runs resumed, in order
	resumeErr  error    // what a resume gives
}

func newFlow(t *testing.T) *flowEnv {
	t.Helper()
	cfg := config.Default().Tickets
	cfg.Repos = []string{repoA}
	e := &flowEnv{t: t, home: t.TempDir(), cfg: cfg, f: forgetest.NewIssues("owner"), clock: t0,
		plans: map[int]PlanResult{}, runs: map[string]RunInfo{}}
	e.f.Now = func() time.Time { return e.clock }
	return e
}

// tick moves the clock on by a minute.
func (e *flowEnv) tick() { e.clock = e.clock.Add(time.Minute) }

func (e *flowEnv) deps() Deps {
	return Deps{
		Forge: func(repo string) (core.IssueForge, error) {
			if repo != repoA {
				return nil, errors.New("no forge for " + repo)
			}
			return e.f, nil
		},
		Home: e.home, Config: e.cfg, Now: func() time.Time { return e.clock },
		Plan: func(_ context.Context, repo string, iss core.Issue) (PlanResult, error) {
			e.planned++
			if e.full {
				return PlanResult{}, fmt.Errorf("ticketplan: %w", noPlaceErr{})
			}
			r, ok := e.plans[iss.Number]
			if !ok {
				return PlanResult{}, fmt.Errorf("no plan for #%d", iss.Number)
			}
			return r, nil
		},
		Start: func(_ context.Context, repo, plan, after string) (string, error) {
			e.starts = append(e.starts, strings.TrimSpace(plan+" "+after))
			if e.startFails > 0 {
				e.startFails--
				return "", errors.New("the machine queue is full")
			}
			return "run-" + plan, nil
		},
		RunState: func(repo, run string) (RunInfo, error) {
			r, ok := e.runs[run]
			if !ok {
				return RunInfo{}, errors.New("no run " + run)
			}
			return r, nil
		},
		Resume: func(_ context.Context, repo, run string) error {
			e.resumes = append(e.resumes, run)
			return e.resumeErr
		},
		Guard: ticketmerge.Guard,
		Land: func(_ context.Context, repo string, pr int) (string, error) {
			e.lands = append(e.lands, pr)
			if e.land != nil {
				return e.land(pr)
			}
			return fmt.Sprintf("land-%d", pr), nil
		},
	}
}

// poll runs one poll with the real Advance and moves the clock on.
func (e *flowEnv) poll() PollResult {
	e.t.Helper()
	res, err := Poll(context.Background(), PollDeps{Deps: e.deps()}, PollOptions{})
	if err != nil {
		e.t.Fatalf("poll: %v", err)
	}
	e.tick()
	return res
}

// quietPoll runs a poll and fails when it wrote anything on GitHub.
func (e *flowEnv) quietPoll() {
	e.t.Helper()
	before := len(writes(e.f))
	e.poll()
	if w := writes(e.f); len(w) != before {
		e.t.Errorf("a poll with nothing new wrote %v", w[before:])
	}
}

func (e *flowEnv) issue(n int, labels ...string) {
	e.f.Add(core.Issue{Number: n, Title: fmt.Sprintf("issue %d", n), Author: "someone"})
	for _, l := range labels {
		e.f.Label(n, l, "owner", e.clock)
	}
}

func (e *flowEnv) ticket(n int) core.Ticket {
	e.t.Helper()
	tk, found, err := Load(e.home, "alpha", n)
	if err != nil || !found {
		e.t.Fatalf("ticket #%d: found %v, %v", n, found, err)
	}
	return tk
}

func (e *flowEnv) save(tk core.Ticket) {
	e.t.Helper()
	if tk.Repo == "" {
		tk.Repo = repoA
	}
	if err := Save(e.home, "alpha", tk); err != nil {
		e.t.Fatal(err)
	}
}

// want fails unless ticket n is in state s.
func (e *flowEnv) want(n int, s core.TicketState) core.Ticket {
	e.t.Helper()
	tk := e.ticket(n)
	if tk.State != s {
		e.t.Fatalf("#%d is %s (reason %q), want %s", n, tk.State, tk.Reason, s)
	}
	return tk
}

// comments are the bodies of the comments wavego wrote on issue n.
func (e *flowEnv) comments(n int) []string {
	var out []string
	for _, c := range e.f.Commented {
		if c.Number == n {
			out = append(out, c.Body)
		}
	}
	return out
}

// lastComment checks that issue n has count comments, every one a wavego comment ending with a run, and
// returns the last one.
func (e *flowEnv) lastComment(n, count int) string {
	e.t.Helper()
	cs := e.comments(n)
	if len(cs) != count {
		e.t.Fatalf("#%d has %d comments, want %d: %q", n, len(cs), count, cs)
	}
	for _, c := range cs {
		if !strings.HasPrefix(c, "wavego:") || !strings.Contains(c, "\n\nwavego run: ") {
			e.t.Errorf("comment does not start with wavego: and end with the run: %q", c)
		}
	}
	return cs[len(cs)-1]
}

func has(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(s, p) {
			t.Errorf("%q lacks %q", s, p)
		}
	}
}

func (e *flowEnv) labels(n int, want ...string) {
	e.t.Helper()
	got := e.f.Labels(n)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		e.t.Errorf("#%d labels %v, want %v", n, got, want)
	}
}

// TestFlowQuestionThenRunThenReview: picked → planning → question → (owner comments) → planning → running →
// review, and a poll with nothing new writes nothing.
func TestFlowQuestionThenRunThenReview(t *testing.T) {
	e := newFlow(t)
	e.issue(7, "wavego")
	e.plans[7] = PlanResult{Summary: "Add a flag.", Questions: []string{"Which name should the flag have?"}}

	e.poll() // picked, and moved on to planning
	e.want(7, core.TicketPlanning)
	if len(e.comments(7)) != 0 {
		t.Errorf("planning wrote %q", e.comments(7))
	}

	e.poll()
	tk := e.want(7, core.TicketQuestion)
	has(t, e.lastComment(7, 1), "Which name should the flag have?", "wavego run: none yet")
	e.labels(7, "wavego", LabelWorking, LabelQuestion)
	e.quietPoll()
	e.want(7, core.TicketQuestion)

	// A stranger's comment does not count; the owner's does.
	e.f.Lock()
	iss := e.f.Issues[7]
	iss.Comments = append(iss.Comments,
		core.IssueComment{Author: "stranger", Body: "use --yolo", At: tk.AskedAt.Add(time.Minute)},
		core.IssueComment{Author: "helper-bot", Bot: true, Body: "ok", At: tk.AskedAt.Add(time.Minute)})
	e.f.Issues[7] = iss
	e.f.Unlock()
	e.quietPoll()
	e.want(7, core.TicketQuestion)
	e.f.Lock()
	iss = e.f.Issues[7]
	iss.Comments = append(iss.Comments, core.IssueComment{Author: "owner", Body: "Call it --fast.", At: tk.AskedAt.Add(2 * time.Minute)})
	e.f.Issues[7] = iss
	e.f.Unlock()

	e.plans[7] = PlanResult{Ready: true, Summary: "Add the --fast flag.", Files: []string{"internal/cli/run.go"},
		PlanName: "issue-7", Packages: []string{"1.1 The flag"}}
	e.poll()
	e.want(7, core.TicketPlanning)
	e.labels(7, "wavego", LabelWorking)

	e.poll()
	tk = e.want(7, core.TicketRunning)
	if tk.Run != "run-issue-7" || tk.Plan != "issue-7" || tk.After != "" || !slices.Equal(e.starts, []string{"issue-7"}) {
		t.Errorf("running %+v, starts %v", tk, e.starts)
	}
	has(t, e.lastComment(7, 2), "Add the --fast flag.", "1.1 The flag", "internal/cli/run.go", "wavego run: run-issue-7")

	e.runs["run-issue-7"] = RunInfo{Status: core.RunRunning, CostUSD: 1.2}
	e.quietPoll()
	if tk = e.want(7, core.TicketRunning); tk.CostUSD != 1.2 {
		t.Errorf("cost %v", tk.CostUSD)
	}

	e.runs["run-issue-7"] = RunInfo{Status: core.RunFinished, PR: 12, CostUSD: 3.4, Notes: []string{"run wavego run --fast"}}
	e.poll()
	tk = e.want(7, core.TicketReview)
	if tk.PR != 12 || tk.CostUSD != 3.4 {
		t.Errorf("review %+v", tk)
	}
	has(t, e.lastComment(7, 3), "#12", "$3.40", "run wavego run --fast", "wavego:merge", "wavego run: run-issue-7")
	e.labels(7, "wavego", LabelWorking, LabelReview)
	e.quietPoll()
	e.quietPoll()
	if len(e.starts) != 1 || len(e.lands) != 0 {
		t.Errorf("starts %v lands %v", e.starts, e.lands)
	}

	var types []string
	for _, ev := range e.eventTypes() {
		types = append(types, ev)
	}
	want := []string{core.EventTicketPicked, core.EventTicketQuestion, core.EventTicketPlanned, core.EventTicketStarted, core.EventTicketReview}
	if !slices.Equal(types, want) {
		t.Errorf("events %v, want %v", types, want)
	}
}

func (e *flowEnv) eventTypes() []string {
	var out []string
	for _, ev := range (&pollEnv{home: e.home}).events(e.t) {
		out = append(out, strings.Fields(ev)[0])
	}
	return out
}

// TestFlowRunningToBlocked: a stopped run waits for its triage, then the ticket is blocked with the cause and
// the next step; nothing is retried.
func TestFlowRunningToBlocked(t *testing.T) {
	e := newFlow(t)
	e.issue(7, "wavego", LabelWorking)
	e.save(core.Ticket{Number: 7, State: core.TicketRunning, Run: "r1", Commented: core.TicketRunning, LabeledBy: "owner", Title: "issue 7"})
	e.runs["r1"] = RunInfo{Status: core.RunStopped, TriageRunning: true, CostUSD: 2}
	e.quietPoll()
	e.want(7, core.TicketRunning)

	e.runs["r1"] = RunInfo{Status: core.RunStopped, CostUSD: 2.5, Cause: "The tests need a database.", Next: "Start it and resume the run."}
	e.poll()
	tk := e.want(7, core.TicketBlocked)
	has(t, tk.Reason, "The tests need a database.", "Start it and resume the run.")
	has(t, e.lastComment(7, 1), "The tests need a database.", "Start it and resume the run.", "Nothing is retried", "wavego run: r1")
	e.labels(7, "wavego", LabelWorking, LabelBlocked)
	e.quietPoll()
	e.want(7, core.TicketBlocked)
	if len(e.starts) != 0 {
		t.Errorf("retried: %v", e.starts)
	}
}

// TestFlowPlanningFails: a planning session that failed blocks the ticket with its problems.
func TestFlowPlanningFails(t *testing.T) {
	e := newFlow(t)
	e.issue(7, "wavego", LabelWorking)
	e.save(core.Ticket{Number: 7, State: core.TicketPlanning, Title: "issue 7"})
	e.plans[7] = PlanResult{Problems: []string{"the plan has 9 packages, more than 6"}}
	e.poll()
	tk := e.want(7, core.TicketBlocked)
	has(t, e.lastComment(7, 1), "planning this issue failed", "more than 6", "wavego run: none yet")
	if tk.Run != "" || len(e.starts) != 0 {
		t.Errorf("%+v %v", tk, e.starts)
	}
}

// reviewTicket saves issue 7 in review with pull request 12, labelled wavego and merge by owner.
func reviewTicket(e *flowEnv) {
	e.issue(7, "wavego", LabelWorking, LabelReview, "wavego:merge")
	e.save(core.Ticket{Number: 7, Title: "issue 7", LabeledBy: "owner", Merge: true, State: core.TicketReview, Run: "r1", PR: 12,
		Commented: core.TicketReview})
}

// TestFlowMergeLanded: review with the merge label → the guard passes → merging → merged.
func TestFlowMergeLanded(t *testing.T) {
	e := newFlow(t)
	reviewTicket(e)
	e.f.SetDiff(12, 40, "internal/cli/run.go")
	e.poll()
	tk := e.want(7, core.TicketMerging)
	if tk.Run != "land-12" || !slices.Equal(e.lands, []int{12}) {
		t.Errorf("merging %+v, lands %v", tk, e.lands)
	}
	has(t, e.lastComment(7, 1), "#12 passed the merge guard", "wavego run: land-12")

	e.runs["land-12"] = RunInfo{Status: core.RunRunning}
	e.quietPoll()
	e.want(7, core.TicketMerging)

	e.runs["land-12"] = RunInfo{Status: core.RunFinished, Merged: true}
	e.poll()
	e.want(7, core.TicketMerged)
	has(t, e.lastComment(7, 2), "#12 is merged", "wavego run: land-12")
	e.labels(7, "wavego", "wavego:merge", LabelMerged)
	e.quietPoll()
	if len(e.lands) != 1 {
		t.Errorf("lands %v", e.lands)
	}
}

// TestFlowLandWithoutMerge: a land that ends without a merge brings the ticket back to review with the
// reason, once, and does not land again until merge_label is put back.
func TestFlowLandWithoutMerge(t *testing.T) {
	e := newFlow(t)
	reviewTicket(e)
	e.poll()
	e.want(7, core.TicketMerging)
	e.runs["land-12"] = RunInfo{Status: core.RunFinished, Reason: "a review asked for changes"}
	e.poll()
	e.want(7, core.TicketReview)
	has(t, e.lastComment(7, 2), "ended without a merge: a review asked for changes", "wavego run: land-12")
	e.quietPoll()
	e.quietPoll()
	if len(e.lands) != 1 {
		t.Fatalf("landed again: %v", e.lands)
	}

	e.f.Unlabel(7, "wavego:merge", "owner", e.clock)
	e.f.Label(7, "wavego", "owner", e.clock) // the issue keeps its ticket label
	e.quietPoll()
	e.f.Label(7, "wavego:merge", "owner", e.clock)
	e.poll()
	e.want(7, core.TicketMerging)
	if len(e.lands) != 2 {
		t.Errorf("lands %v", e.lands)
	}
}

// TestFlowGuardFails: a pull request the guard refuses stays in review with one comment saying why, once.
func TestFlowGuardFails(t *testing.T) {
	e := newFlow(t)
	reviewTicket(e)
	e.f.SetDiff(12, 900, "go.mod")
	e.poll()
	tk := e.want(7, core.TicketReview)
	has(t, e.lastComment(7, 1), "#12 needs a person", "900 lines", "go.mod", "wavego run: r1")
	if len(e.lands) != 0 || tk.Reason == "" {
		t.Errorf("lands %v, %+v", e.lands, tk)
	}
	e.quietPoll()
	e.quietPoll()
	e.want(7, core.TicketReview)
}

// TestFlowMergeLabelBySomeoneElse: merge_label put there by someone else lands nothing, and so does a ticket
// whose merge flag is stale when the label check right before the land fails (L4).
func TestFlowMergeLabelBySomeoneElse(t *testing.T) {
	e := newFlow(t)
	e.issue(7, "wavego", LabelWorking, LabelReview)
	e.f.Label(7, "wavego:merge", "stranger", e.clock)
	e.save(core.Ticket{Number: 7, Title: "issue 7", LabeledBy: "owner", State: core.TicketReview, Run: "r1", PR: 12, Commented: core.TicketReview})
	e.quietPoll()
	e.want(7, core.TicketReview)

	tk := e.ticket(7)
	tk.Merge = true // as if the flag was read before the stranger labelled it again
	got, err := Advance(context.Background(), e.deps(), tk)
	if err != nil || got.State != core.TicketReview || len(e.lands) != 0 || len(e.comments(7)) != 0 {
		t.Errorf("Advance %+v %v, lands %v", got, err, e.lands)
	}
}

// TestFlowOverlappingFilesRunAfter: two tickets whose files overlap: the second run starts after the first.
// One whose files do not overlap starts on its own.
func TestFlowOverlappingFilesRunAfter(t *testing.T) {
	e := newFlow(t)
	for _, n := range []int{7, 8, 9} {
		e.issue(n, "wavego", LabelWorking)
		e.save(core.Ticket{Number: n, Title: fmt.Sprintf("issue %d", n), State: core.TicketPlanning})
		e.plans[n] = PlanResult{Ready: true, PlanName: fmt.Sprintf("issue-%d", n)}
	}
	e.plans[7] = PlanResult{Ready: true, PlanName: "issue-7", Files: []string{"internal/cli/run.go"}}
	e.plans[8] = PlanResult{Ready: true, PlanName: "issue-8", Files: []string{"internal/cli"}}
	e.plans[9] = PlanResult{Ready: true, PlanName: "issue-9", Files: []string{"docs/README.md"}}
	e.poll()
	if !slices.Equal(e.starts, []string{"issue-7", "issue-8 run-issue-7", "issue-9"}) {
		t.Errorf("starts %v", e.starts)
	}
	if tk := e.want(8, core.TicketRunning); tk.After != "run-issue-7" {
		t.Errorf("#8 %+v", tk)
	}
	has(t, e.lastComment(8, 1), "waits for run run-issue-7")
}

// TestFlowMaxRuns: with max_runs ticket runs going, the next ticket waits as picked, and starts once one ends.
func TestFlowMaxRuns(t *testing.T) {
	e := newFlow(t)
	e.cfg.MaxRuns = 1
	e.issue(7, "wavego", LabelWorking)
	e.save(core.Ticket{Number: 7, Title: "issue 7", State: core.TicketRunning, Run: "r1", Commented: core.TicketRunning})
	e.runs["r1"] = RunInfo{Status: core.RunRunning}
	e.issue(8, "wavego")
	e.poll()
	tk := e.want(8, core.TicketPicked)
	has(t, tk.Reason, "tickets.max_runs is 1")
	e.quietPoll()
	e.want(8, core.TicketPicked)

	e.runs["r1"] = RunInfo{Status: core.RunFinished, PR: 3}
	e.poll() // #7 goes to review before #8 is looked at
	e.want(7, core.TicketReview)
	if tk = e.want(8, core.TicketPlanning); tk.Reason != "" {
		t.Errorf("#8 %+v", tk)
	}
}

// TestFlowCommentFailureWrittenNextPoll: a state change whose comment fails is kept, and the comment is
// written on the next poll, once.
func TestFlowCommentFailureWrittenNextPoll(t *testing.T) {
	e := newFlow(t)
	e.issue(7, "wavego", LabelWorking)
	e.save(core.Ticket{Number: 7, Title: "issue 7", State: core.TicketRunning, Run: "r1", Commented: core.TicketRunning})
	e.runs["r1"] = RunInfo{Status: core.RunFinished, PR: 12}
	e.f.Errs["CommentIssue"] = errors.New("network down")
	e.poll()
	if tk := e.want(7, core.TicketReview); tk.Commented != core.TicketRunning {
		t.Errorf("commented %s", tk.Commented)
	}
	delete(e.f.Errs, "CommentIssue")
	e.poll()
	if tk := e.want(7, core.TicketReview); tk.Commented != core.TicketReview {
		t.Errorf("commented %s", tk.Commented)
	}
	e.lastComment(7, 1)
	e.quietPoll()
	e.lastComment(7, 1)
}

// TestAdvanceLeavesDoneTicketsAlone: dropped, ignored and merged tickets do not move, and ask nothing of
// GitHub.
func TestAdvanceLeavesDoneTicketsAlone(t *testing.T) {
	e := newFlow(t)
	for _, s := range []core.TicketState{core.TicketDropped, core.TicketIgnored} {
		tk := core.Ticket{Repo: repoA, Number: 1, State: s}
		got, err := Advance(context.Background(), e.deps(), tk)
		if err != nil || got.State != s {
			t.Errorf("%s: %+v %v", s, got, err)
		}
	}
	tk := core.Ticket{Repo: repoA, Number: 1, State: core.TicketMerged, Commented: core.TicketMerged}
	if got, err := Advance(context.Background(), e.deps(), tk); err != nil || got.State != core.TicketMerged {
		t.Errorf("merged: %+v %v", got, err)
	}
	if calls := e.f.CallLog(); len(calls) != 0 {
		t.Errorf("calls %v", calls)
	}
}

// TestCommentGolden: the text of every comment, against testdata/comments.golden.
func TestCommentGolden(t *testing.T) {
	cfg := config.Default().Tickets
	d := Deps{Config: cfg, RunState: func(repo, run string) (RunInfo, error) {
		return RunInfo{Notes: []string{"Run `wavego run --fast` in a repository.", "The new flag in `wavego run --help`."}}, nil
	}}
	base := core.Ticket{Repo: repoA, Number: 7, PR: 12, Run: "i7-20261201-090000", CostUSD: 3.456}
	cases := []struct {
		name     string
		edit     func(*core.Ticket)
		packages []string
	}{
		{"question", func(t *core.Ticket) {
			t.State, t.Run = core.TicketQuestion, ""
			t.Questions = []string{"Which name should the flag have?", "Should it be on by default?"}
		}, nil},
		{"running", func(t *core.Ticket) {
			t.State, t.Summary, t.Files = core.TicketRunning, "Add the --fast flag to wavego run.", []string{"internal/cli/run.go"}
		}, []string{"1.1 The flag", "1.2 The docs"}},
		{"running after", func(t *core.Ticket) {
			t.State, t.Summary, t.After = core.TicketRunning, "Add the --fast flag to wavego run.", "i5-20261201-080000"
		}, nil},
		{"review", func(t *core.Ticket) { t.State = core.TicketReview }, nil},
		{"blocked plan", func(t *core.Ticket) {
			t.State, t.Run, t.Reason = core.TicketBlocked, "", "The planning failed: the plan has 9 packages, more than 6."
		}, nil},
		{"blocked run", func(t *core.Ticket) {
			t.State, t.Reason = core.TicketBlocked, "Cause: The tests need a database. Next step: start it and resume the run."
		}, nil},
		{"merging", func(t *core.Ticket) { t.State, t.Run = core.TicketMerging, "land-20261201-100000" }, nil},
		{"land failed", func(t *core.Ticket) {
			t.State, t.Run, t.Reason = core.TicketReview, "land-20261201-100000", reasonLandFailed+"a review asked for changes"
		}, nil},
		{"merged", func(t *core.Ticket) { t.State, t.Run = core.TicketMerged, "land-20261201-100000" }, nil},
	}
	var b strings.Builder
	for _, c := range cases {
		tk := base
		c.edit(&tk)
		fmt.Fprintf(&b, "==== %s\n%s\n", c.name, d.comment(tk, c.packages))
	}
	fmt.Fprintf(&b, "==== guard\n%s\n", fmt.Sprintf(CommentGuard, 12,
		"The pull request changes 900 lines, more than the 400 a merge without a person may have.")+Footer("i7-20261201-090000"))
	path := filepath.Join("testdata", "comments.golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run the test with -update to write it)", err)
	}
	if b.String() != string(want) {
		t.Errorf("the comments changed; run with -update and review the diff:\n%s", b.String())
	}
}

func TestOverlap(t *testing.T) {
	for _, c := range []struct {
		a, b []string
		want bool
	}{
		{[]string{"a/b.go"}, []string{"a/b.go"}, true},
		{[]string{"a"}, []string{"a/b.go"}, true},
		{[]string{"a/b.go"}, []string{"a/"}, true},
		{[]string{"a/**"}, []string{"a/c/d.go"}, true},
		{[]string{"ab/c.go"}, []string{"a"}, false},
		{[]string{"x.go"}, []string{"y.go"}, false},
		{nil, []string{"y.go"}, false},
	} {
		if got := overlap(c.a, c.b); got != c.want {
			t.Errorf("overlap(%v, %v) = %v", c.a, c.b, got)
		}
	}
}
