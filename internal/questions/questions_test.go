package questions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/store"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// fakeDefaults reads "- " bullets after QUESTIONS FOR A PERSON: (report.Defaults is another package's).
func fakeDefaults(rep string) []string {
	_, after, ok := strings.Cut(rep, "QUESTIONS FOR A PERSON:")
	if !ok {
		return nil
	}
	var out []string
	for _, l := range strings.Split(after, "\n") {
		if s, ok := strings.CutPrefix(strings.TrimSpace(l), "- "); ok {
			out = append(out, s)
		}
	}
	return out
}

// issueForge is a core.Forge with CommentIssue, as internal/forge's is.
type issueForge struct {
	*forgetest.Fake
	comments map[int][]string
	err      error
}

func (f *issueForge) CommentIssue(n int, body string) error {
	if f.err != nil {
		return f.err
	}
	f.comments[n] = append(f.comments[n], body)
	return nil
}

type world struct {
	t      *testing.T
	home   string
	clk    *core.FakeClock
	st     *store.Store
	execs  [][]string
	tix    map[string][]core.Ticket
	forge  *issueForge
	alive  bool
	runs   map[string]core.Run
	execEr error
}

func newWorld(t *testing.T) *world {
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	clk := core.NewFakeClock(t0)
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	defaults = fakeDefaults
	w := &world{t: t, home: home, clk: clk, st: st, tix: map[string][]core.Ticket{}, runs: map[string]core.Run{},
		forge: &issueForge{Fake: forgetest.New("owner"), comments: map[int][]string{}}}
	alive = func(int, time.Time) bool { return w.alive }
	t.Cleanup(func() { alive = func(int, time.Time) bool { return false } })
	return w
}

func (w *world) env() Env {
	cfg := config.Default()
	cfg.Home = w.home
	cfg.Tickets.Repos = []string{"/r/tix"}
	return Env{
		Store: w.st, Cfg: cfg, Bin: "/bin/wavego",
		Exec: func(_ context.Context, args ...string) error {
			w.execs = append(w.execs, args)
			return w.execEr
		},
		Forge:   func(string) (core.Forge, error) { return w.forge, nil },
		Tickets: func(repo string) ([]core.Ticket, error) { return w.tix[repo], nil },
		Now:     w.clk.Now,
	}
}

// emit writes one event, one second after the last.
func (w *world) emit(r core.Run, typ string, batch int, pkg core.PackageID, data any) {
	w.t.Helper()
	e := core.NewEvent(typ, data)
	e.Batch, e.Pkg = batch, pkg
	if err := r.Emit(e); err != nil {
		w.t.Fatal(err)
	}
	w.clk.Advance(time.Second)
}

// newRun starts a plan run in repo with one batch of packages.
func (w *world) newRun(repo, prefix string, pkgs ...core.PackageID) core.Run {
	w.t.Helper()
	r, err := w.st.CreateRun(core.RunMeta{Repo: repo, PlanDir: "docs/" + prefix, Prefix: prefix, Feature: "feat/" + prefix})
	if err != nil {
		w.t.Fatal(err)
	}
	w.emit(r, core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: filepath.Base(repo), Repo: repo,
		Prefix: prefix, PID: 4242, Batches: [][]core.PackageID{pkgs}})
	w.emit(r, core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: pkgs})
	w.runs[prefix] = r
	return r
}

func (w *world) ask(r core.Run, pkg core.PackageID, q ...string) {
	w.emit(r, core.EvPkgQueued, 1, pkg, nil)
	w.emit(r, core.EvPkgAdmitted, 1, pkg, nil)
	w.emit(r, core.EvPkgQuestion, 1, pkg, core.PkgQuestionData{Questions: q, Default: "keep it", Session: "s-" + string(pkg)})
}

func (w *world) report(r core.Run, pkg core.PackageID, items ...string) {
	w.t.Helper()
	st, err := r.State()
	if err != nil {
		w.t.Fatal(err)
	}
	path := reportPath(r.Dir(), st, pkg)
	body := "PACKAGE: x\nSTATUS: done\nQUESTIONS FOR A PERSON:\n"
	for _, it := range items {
		body += "- " + it + "\n"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		w.t.Fatal(err)
	}
	at := w.clk.Now()
	_ = os.Chtimes(path, at, at)
	w.clk.Advance(time.Second)
}

func (w *world) finish(r core.Run, status, reason string) {
	w.emit(r, core.EvRunFinished, 0, "", core.RunFinishedData{Status: status, Reason: reason})
}

func ids(qs []core.Question) []string {
	var out []string
	for _, q := range qs {
		out = append(out, q.ID)
	}
	return out
}

func list(t *testing.T, e Env, all bool) []core.Question {
	t.Helper()
	qs, err := List(context.Background(), e, all)
	if err != nil {
		t.Fatal(err)
	}
	return qs
}

func answer(e Env, id, verdict, text string) (core.AnswerResult, error) {
	return Answer(context.Background(), e, core.AnswerRequest{ID: id, Text: text, Verdict: verdict, By: core.AnsweredByCLI})
}

// seed: run a (running) asks on 1.1 and has a default in 1.2's report; run b stopped with a triage; a ticket
// asks; run c stopped on its budget; run old finished long ago with a default.
func seed(w *world) {
	old := w.newRun("/r/old", "old", "1.1")
	w.report(old, "1.1", "an old default")
	w.finish(old, core.RunFinished, "")
	w.clk.Advance(30 * 24 * time.Hour)

	a := w.newRun("/r/a", "a", "1.1", "1.2")
	w.emit(a, core.EvPkgQueued, 1, "1.2", nil)
	w.emit(a, core.EvPkgAdmitted, 1, "1.2", nil)
	w.report(a, "1.2", "used the short name", "kept the flag")
	w.emit(a, core.EvPkgFinalized, 1, "1.2", core.PkgFinalizedData{Verdict: core.PkgDone})
	w.report(a, core.IntegrationPkg(1), "merged in order")

	b := w.newRun("/r/b", "b", "1.1")
	w.emit(b, core.EvTriageStarted, 0, "", core.TriageStartedData{Session: "t"})
	w.finish(b, core.RunStopped, "package 1.1 failed")
	w.emit(b, core.EvTriageFinished, 0, "", core.TriageFinishedData{Kind: "code error", Next: "fix the test", Finished: true})

	w.tix["/r/tix"] = []core.Ticket{
		{Repo: "/r/tix", Number: 7, URL: "https://example.invalid/issues/7", State: core.TicketQuestion,
			Questions: []string{"1. Which page?"}, AskedAt: w.clk.Now()},
		{Repo: "/r/tix", Number: 8, State: core.TicketRunning},
	}
	w.clk.Advance(time.Second)

	c := w.newRun("/r/c", "c", "1.1")
	w.emit(c, core.EvRunDraining, 0, "", core.ByData{By: "budget"})
	w.finish(c, core.RunStopped, "budget")

	w.ask(a, "1.1", "1. Keep the old flag?", "2. Which name?")
}

// TestListEveryKind: each kind is listed with what Q1 says, blocking first, oldest first; the budget stop,
// the finished run, a land and the old default are not.
func TestListEveryKind(t *testing.T) {
	w := newWorld(t)
	seed(w)
	e := w.env()
	qs := list(t, e, false)
	a, b := w.runs["a"].ID(), w.runs["b"].ID()
	want := []string{"s:" + b, "t:tix:7", "p:" + a + ":1.1", "d:" + a + ":1.2:1", "d:" + a + ":1.2:2", "d:" + a + ":batch-1:1"}
	if !slices.Equal(ids(qs), want) {
		t.Fatalf("ids %v\nwant %v", ids(qs), want)
	}
	for _, q := range qs[:3] {
		if !q.Blocking {
			t.Errorf("%s not blocking", q.ID)
		}
	}
	for _, q := range qs[3:] {
		if q.Blocking || q.Kind != core.QuestionDefault {
			t.Errorf("%s: %+v", q.ID, q)
		}
	}
	s, tk, p, d := qs[0], qs[1], qs[2], qs[3]
	if s.Kind != core.QuestionStopped || s.Cause != "code error" || s.NextStep != "fix the test" || s.Run != b ||
		!strings.Contains(s.Text, "package 1.1 failed") || s.Project != "b" || s.Repo != "/r/b" {
		t.Errorf("stopped %+v", s)
	}
	if tk.Kind != core.QuestionTicket || tk.Issue != 7 || tk.URL == "" || tk.Text != "1. Which page?" || tk.Repo != "/r/tix" {
		t.Errorf("ticket %+v", tk)
	}
	if p.Kind != core.QuestionPackage || p.Pkg != "1.1" || p.Text != "1. Keep the old flag?\n2. Which name?" ||
		p.Default != "keep it" || p.Asked.IsZero() {
		t.Errorf("package %+v", p)
	}
	if d.Text != "used the short name" || d.Pkg != "1.2" {
		t.Errorf("default %+v", d)
	}

	all := list(t, e, true)
	if !slices.Contains(ids(all), "d:"+w.runs["old"].ID()+":1.1:1") {
		t.Errorf("--all misses the old default: %v", ids(all))
	}
	if slices.Contains(ids(all), "s:"+w.runs["c"].ID()) {
		t.Errorf("a budget stop is a question: %v", ids(all))
	}
}

// TestAnswerPackageNoSupervisor: the answer file and answers.jsonl are written and the run resumes detached;
// the question leaves the list, and --all shows it closed.
func TestAnswerPackageNoSupervisor(t *testing.T) {
	w := newWorld(t)
	seed(w)
	e := w.env()
	a := w.runs["a"]
	id := PackageID(a.ID(), "1.1")
	res, err := answer(e, id, "", "keep it, call it --fast")
	if err != nil || res.ID != id || res.Did != "recorded; the run resumes with it" {
		t.Fatalf("%+v %v", res, err)
	}
	if b, err := os.ReadFile(filepath.Join(a.Dir(), "answers", "1.1.md")); err != nil || string(b) != "keep it, call it --fast\n" {
		t.Fatalf("answer file %q %v", b, err)
	}
	if len(w.execs) != 1 || !slices.Equal(w.execs[0], []string{"resume", a.ID(), "--detach"}) {
		t.Fatalf("execs %v", w.execs)
	}
	recs, _ := ReadAnswers(a.Dir())
	if len(recs) != 1 || recs[0].ID != id || recs[0].By != "cli" || recs[0].Verdict != "answer" ||
		recs[0].Text != "keep it, call it --fast" || !strings.Contains(recs[0].Question, "Which name?") || recs[0].Time.IsZero() {
		t.Fatalf("records %+v", recs)
	}
	if slices.Contains(ids(list(t, e, false)), id) {
		t.Fatal("an answered question is still listed")
	}
	items, _ := Inbox(context.Background(), e, true)
	found := false
	for _, it := range items {
		if it.ID == id {
			found = it.Closed
		}
	}
	if !found {
		t.Fatal("--all does not show the answered question closed")
	}
	// A second answer before the supervisor picks it up replaces the first.
	if _, err := answer(e, id, "answer", "no, drop it"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(AnswerPath(a.Dir(), "1.1")); string(b) != "no, drop it\n" {
		t.Fatalf("second answer %q", b)
	}
}

// TestAnswerPackageLiveSupervisor: with a live supervisor nothing is started; it picks the file up.
func TestAnswerPackageLiveSupervisor(t *testing.T) {
	w := newWorld(t)
	seed(w)
	w.alive = true
	a := w.runs["a"]
	res, err := answer(w.env(), PackageID(a.ID(), "1.1"), "answer", "yes")
	if err != nil || !strings.Contains(res.Did, "supervisor continues package 1.1") || len(w.execs) != 0 {
		t.Fatalf("%+v %v %v", res, err, w.execs)
	}
	if _, err := os.Stat(AnswerPath(a.Dir(), "1.1")); err != nil {
		t.Fatal(err)
	}
}

// TestAnswerTicket: the answer is a comment on the issue, recorded in the ticket's own file, and a detached
// tickets poll of the repository starts.
func TestAnswerTicket(t *testing.T) {
	w := newWorld(t)
	seed(w)
	e := w.env()
	res, err := answer(e, "t:tix:7", "", "the settings page")
	if err != nil || !strings.Contains(res.Did, "commented on issue #7") {
		t.Fatalf("%+v %v", res, err)
	}
	if got := w.forge.comments[7]; len(got) != 1 || got[0] != "the settings page" {
		t.Fatalf("comments %v", got)
	}
	if len(w.execs) != 1 || !slices.Equal(w.execs[0], []string{"tickets", "poll", "--repo", "/r/tix"}) {
		t.Fatalf("execs %v", w.execs)
	}
	recs, _ := readRecords(ticketAnswersPath(w.home, "tix", 7))
	if len(recs) != 1 || recs[0].Text != "the settings page" || recs[0].Issue != 7 {
		t.Fatalf("records %+v", recs)
	}
	// The poll moves the ticket on: answering again is refused, and --all shows it closed.
	w.tix["/r/tix"][0].State = core.TicketRunning
	if _, err := answer(e, "t:tix:7", "", "again"); err == nil || !strings.Contains(err.Error(), "no longer question") {
		t.Fatalf("answer a running ticket: %v", err)
	}
	if slices.Contains(ids(list(t, e, false)), "t:tix:7") || !slices.Contains(ids(list(t, e, true)), "t:tix:7") {
		t.Fatal("the answered ticket is listed, or --all misses it")
	}
	// A failed comment records nothing and starts nothing.
	w.tix["/r/tix"][0].State = core.TicketQuestion
	w.forge.err = errors.New("gh: offline")
	w.execs = nil
	if _, err := answer(e, "t:tix:7", "", "x"); err == nil || len(w.execs) != 0 {
		t.Fatalf("failed comment: %v %v", err, w.execs)
	}
}

// TestAnswerJiraTicket: on a repository of tickets.jira_projects the answer is a comment on the Jira issue,
// through JiraForge, and nothing goes to GitHub, whose issue numbers the Jira id does not name (v2.15).
func TestAnswerJiraTicket(t *testing.T) {
	w := newWorld(t)
	seed(w)
	w.tix["/r/tix"][0].Number, w.tix["/r/tix"][0].Key = 10001, "APP-1"
	e := w.env()
	e.Cfg.Tickets.JiraProjects = map[string]string{"/r/tix": "APP"}
	jf := forgetest.NewIssues("bot")
	jf.Add(core.Issue{Number: 10001, Title: "x"})
	e.JiraForge = func(repo string) (core.IssueForge, error) { return jf, nil }
	res, err := answer(e, "t:tix:10001", "", "the settings page")
	if err != nil || !strings.Contains(res.Did, "commented on issue APP-1") {
		t.Fatalf("%+v %v", res, err)
	}
	if iss, _ := jf.Issue(10001); len(iss.Comments) != 1 || iss.Comments[0].Body != "the settings page" {
		t.Fatalf("jira comments %+v", iss.Comments)
	}
	if len(w.forge.comments) != 0 {
		t.Fatalf("GitHub got comments %v", w.forge.comments)
	}
	// Without a Jira forge the answer is refused, not sent to GitHub.
	e.JiraForge = nil
	if _, err := answer(e, "t:tix:10001", "", "x"); err == nil || len(w.forge.comments) != 0 {
		t.Fatalf("no Jira forge: %v %v", err, w.forge.comments)
	}
}

// TestAnswerDefault: confirm dismisses, overrule records the text; both close the item.
func TestAnswerDefault(t *testing.T) {
	w := newWorld(t)
	seed(w)
	e := w.env()
	a := w.runs["a"].ID()
	d1, d2 := DefaultID(a, "1.2", 1), DefaultID(a, "batch-1", 1)
	if res, err := answer(e, d1, core.ConfirmVerdict, ""); err != nil || res.Did != "confirmed: used the short name" {
		t.Fatalf("confirm %+v %v", res, err)
	}
	if res, err := answer(e, d2, core.OverruleVerdict, "rebase instead"); err != nil || !strings.HasPrefix(res.Did, "overruled: merged in order") {
		t.Fatalf("overrule %+v %v", res, err)
	}
	recs, _ := ReadAnswers(w.runs["a"].Dir())
	if len(recs) != 2 || recs[1].Verdict != "overrule" || recs[1].Text != "rebase instead" || recs[1].Question != "merged in order" ||
		recs[0].Text != "" {
		t.Fatalf("records %+v", recs)
	}
	got := ids(list(t, e, false))
	if slices.Contains(got, d1) || slices.Contains(got, d2) || !slices.Contains(got, DefaultID(a, "1.2", 2)) {
		t.Fatalf("list %v", got)
	}
	if _, err := answer(e, d1, core.ConfirmVerdict, ""); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("confirm twice: %v", err)
	}
	if len(w.execs) != 0 {
		t.Fatalf("a default started %v", w.execs)
	}
}

// TestAnswerStopped: the note is recorded and the run resumes detached with it; the question then leaves the
// list, and a second note is refused.
func TestAnswerStopped(t *testing.T) {
	w := newWorld(t)
	seed(w)
	e := w.env()
	b := w.runs["b"].ID()
	res, err := answer(e, StoppedID(b), "", "the test is flaky; skip it")
	if err != nil || res.Did != "recorded; the run resumes with this note" {
		t.Fatalf("%+v %v", res, err)
	}
	if len(w.execs) != 1 || !slices.Equal(w.execs[0], []string{"resume", b, "--detach", "--note", "the test is flaky; skip it"}) {
		t.Fatalf("execs %v", w.execs)
	}
	if slices.Contains(ids(list(t, e, false)), StoppedID(b)) {
		t.Fatal("still listed")
	}
	if _, err := answer(e, StoppedID(b), "", "again"); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("second note: %v", err)
	}
	// A resume by any means closes it: the run runs again.
	w.emit(w.runs["b"], core.EvRunStarted, 0, "", core.RunStartedData{ID: b, Project: "b", Repo: "/r/b", Prefix: "b"})
	items, _ := Inbox(context.Background(), e, true)
	for _, it := range items {
		if it.ID == StoppedID(b) && !it.Closed {
			t.Fatal("a resumed run's question is open")
		}
	}
}

// TestAnswerRefusals: SPEC Q4's refusals.
func TestAnswerRefusals(t *testing.T) {
	w := newWorld(t)
	seed(w)
	e := w.env()
	a, c := w.runs["a"].ID(), w.runs["c"].ID()
	for _, tc := range []struct{ id, verdict, text, want string }{
		{"x:1", "", "t", "not a question id"},
		{"p:nope:1.1", "", "t", "no run nope"},
		{PackageID(a, "9.9"), "", "t", "no package 9.9"},
		{PackageID(a, "1.2"), "", "t", "closed"},
		{PackageID(a, "1.1"), "", "  ", "needs a text"},
		{PackageID(a, "1.1"), "confirm", "", "confirm and overrule are for defaults"},
		{PackageID(a, "1.1"), "maybe", "t", "use answer, confirm or overrule"},
		{DefaultID(a, "1.2", 1), "answer", "t", "is a default"},
		{DefaultID(a, "1.2", 1), "overrule", "", "needs a text"},
		{DefaultID(a, "1.2", 3), "confirm", "", "has 2 item(s)"},
		{DefaultID(a, "7.7", 1), "confirm", "", "no report of 7.7"},
		{StoppedID(c), "", "t", "budget"},
		{StoppedID(a), "", "t", "closed"},
		{"t:tix:8", "", "t", "no longer question"},
		{"t:tix:99", "", "t", "no ticket #99"},
		{"t:other:7", "", "t", "no ticket #7"},
	} {
		if _, err := answer(e, tc.id, tc.verdict, tc.text); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s %s %q: %v, want %q", tc.id, tc.verdict, tc.text, err, tc.want)
		}
	}
	if len(w.execs) != 0 || len(w.forge.comments) != 0 {
		t.Fatalf("a refusal did something: %v %v", w.execs, w.forge.comments)
	}
	if recs, _ := ReadAnswers(w.runs["a"].Dir()); len(recs) != 0 {
		t.Fatalf("a refusal recorded %+v", recs)
	}
}

// TestRetentionQuestions: defaults and stopped runs older than retention.questions are left out; a package
// question is listed whatever its age.
func TestRetentionQuestions(t *testing.T) {
	w := newWorld(t)
	seed(w)
	e := w.env()
	w.clk.Advance(20 * 24 * time.Hour)
	got := ids(list(t, e, false))
	a := w.runs["a"].ID()
	// a, still running, keeps its defaults: only ended runs age out.
	want := []string{"t:tix:7", PackageID(a, "1.1"), DefaultID(a, "1.2", 1), DefaultID(a, "1.2", 2), DefaultID(a, "batch-1", 1)}
	if !slices.Equal(got, want) {
		t.Fatalf("after 20 days: %v", got)
	}
	e.Cfg.Retention.Questions = 365 * 24 * time.Hour
	if got := ids(list(t, e, false)); !slices.Contains(got, StoppedID(w.runs["b"].ID())) {
		t.Fatalf("a longer retention: %v", got)
	}
}

// TestJoinDefaults: what a join session's report asks is listed and answerable; the report is in the join's folder
// (v2.33).
func TestJoinDefaults(t *testing.T) {
	w := newWorld(t)
	r := w.newRun("/r/g", "g", "1.1")
	w.emit(r, core.EvJoinStarted, 1, core.JoinPkg(1), core.JoinStartedData{K: 1, Why: core.JoinConflict})
	w.report(r, core.JoinPkg(1), "kept both lines")
	if _, err := os.Stat(filepath.Join(core.JoinDir(r.Dir(), 1), "report.md")); err != nil {
		t.Fatal(err)
	}
	e, id := w.env(), DefaultID(r.ID(), core.JoinPkg(1), 1)
	if got := ids(list(t, e, false)); !slices.Contains(got, id) {
		t.Fatalf("list %v, want %s", got, id)
	}
	if _, err := answer(e, id, core.ConfirmVerdict, ""); err != nil {
		t.Fatal(err)
	}
	if got := ids(list(t, e, false)); slices.Contains(got, id) {
		t.Fatalf("still listed: %v", got)
	}
}
