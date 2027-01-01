package report

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// WriteStatus prints the status of one run: a header and the table of its batches and packages.
func (v *View) WriteStatus(w io.Writer, now time.Time) error {
	s := v.State
	switch {
	case v.IsTest():
		t := v.Test()
		fmt.Fprintf(w, "run %s  %s  test of %s on %s %s\n", v.ID, s.Project, dash(short(t.Commit)), dash(t.Where), dash(t.BaseURL))
	case v.IsLand():
		fmt.Fprintf(w, "run %s  %s  land of %d pull requests\n", v.ID, s.Project, len(v.LandRows()))
	default:
		fmt.Fprintf(w, "run %s  %s  %s  %s\n", v.ID, s.Project, s.Plan, s.Feature)
	}
	status := statusText(s, s.Reason)
	tookLabel := "took"
	if v.Active() {
		tookLabel = "running for"
	}
	fmt.Fprintf(w, "status %s  started %s  %s %s\n", status, stamp(v.Started), tookLabel, Dur(v.Took(now)))
	if n := s.Questions; n > 0 && !v.IsLand() && v.Active() {
		// v2.12 SPEC Q11: an active run with questions says so, and one waiting only on them has no forecast.
		fmt.Fprintf(w, "%s; `wavego questions` lists %s, `wavego answer <id>` answers\n", QuestionsText(n), plural(n, "it", "them"))
		if reason, ok := QuestionsForecast(s); ok {
			fmt.Fprintf(w, "forecast: none; %s\n", reason)
		}
	}
	if s.After != "" {
		verb := "waited for"
		if s.Status == core.RunWaiting {
			verb = "waits for"
		}
		fmt.Fprintf(w, "%s run %s, then branch %s\n", verb, s.After, dash(s.AfterBranch))
	}
	u := s.Usage()
	fmt.Fprintf(w, "tokens in %s  out %s  cache read %s  cache write %s  cost %s\n",
		Tokens(u.Input), Tokens(u.Output), Tokens(u.CacheRead), Tokens(u.CacheWrite), costOfCap(u.CostUSD, s.Budget)+partialOf(v.PartialCount()))
	if v.PR != nil {
		fmt.Fprintf(w, "pull request %s\n", v.PR.URL)
	}
	if m := MergedText(s); m != "" {
		fmt.Fprintln(w, m)
	}
	if c := v.containersLine(now); c != "" && !v.IsLand() {
		fmt.Fprintln(w, c)
	}
	if c := v.sharedLine(now); c != "" {
		fmt.Fprintln(w, c)
	}
	fmt.Fprintln(w)
	if v.IsLand() {
		return v.writeLandStatus(w)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "BATCH\tPACKAGE\tSTATUS\tMODEL\tEFFORT\tTIME\tWAIT\tTOKENS\tCOST\tPEAK\tNOTE")
	holds := HoldsUp(s)
	for _, b := range s.Batches {
		for _, p := range b.Packages {
			note := v.pkgNote(p)
			if g := GraphNote(s, p, holds); g != "" && note != "" {
				note = g + ", " + note
			} else if g != "" {
				note = g
			}
			if c := ContainersNote(p, now); c != "" && v.Active() {
				note = strings.TrimSuffix(c+", "+note, ", ")
			}
			wait := "-"
			if d, ok := v.Waits[p.ID]; ok {
				wait = Dur(d)
				if d == 0 {
					wait = "0s"
				}
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", b.N, p.ID, p.Status, dash(p.Session.Model),
				dash(p.Session.Effort), Dur(pkgTime(p, now)), wait, Tokens(p.Session.Usage.Total()),
				UsageCost(p.Session.Usage), Peak(p.Session), dash(note))
		}
		if v.IsTest() {
			continue // a test run never integrates (v2.24 X3)
		}
		for _, j := range b.Joins {
			note, ss := JoinWhy(j.Why), j.Session
			if f := joinFailed(j); f != "" {
				note += "; failed: " + f
			} else if j.Head != "" {
				note += ", " + short(j.Head)
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t-\t%s\t%s\t%s\t%s\n", b.N, joinName(j.K), JoinResult(j, v.Active()), dash(ss.Model),
				dash(ss.Effort), Dur(ss.Total(now)), Tokens(ss.Usage.Total()), UsageCost(ss.Usage), Peak(ss), note)
		}
		name := SessionName(s, core.IntegrationPkg(b.N))
		status, note := v.integrationResult(b), ""
		if f, ok := v.IntFail[b.N]; ok {
			note = failedAt(f.Stage, f.Reason)
		} else if b.Head != "" {
			note = short(b.Head)
		}
		if b.Integration == nil {
			fmt.Fprintf(tw, "%d\t%s\t%s\t-\t-\t-\t-\t-\t-\t-\t%s\n", b.N, name, status, dash(note))
			continue
		}
		in := b.Integration
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t-\t%s\t%s\t%s\t%s\n", b.N, name, status, dash(in.Model),
			dash(in.Effort), Dur(in.Duration), Tokens(in.Usage.Total()), UsageCost(in.Usage), Peak(*in), dash(note))
	}
	return tw.Flush()
}

// costOfCap is the cost, against the run's budget when it has one: "$3.20 of $25.00 cap".
func costOfCap(cost, budget float64) string {
	if budget <= 0 {
		return Cost(cost)
	}
	return Cost(cost) + " of " + Cost(budget) + " cap"
}

// pkgNote is the NOTE of a package (noteOf), marked "uncapped" when its last session ran without a
// memory-capped scope.
func (v *View) pkgNote(p core.PkgState) string {
	note := noteOf(p)
	if p.Status == core.PkgQuestion {
		note = v.questionNote(p)
	}
	if !v.Uncapped[p.ID] {
		return note
	}
	if note == "" {
		return "uncapped"
	}
	return note + ", uncapped"
}

// questionNote is the NOTE of a package in question: the question's id and its first line.
func (v *View) questionNote(p core.PkgState) string {
	note := QuestionID(v.ID, p.ID)
	if p.Question != nil && len(p.Question.Questions) > 0 {
		note += ": " + clip(p.Question.Questions[0], 60)
	}
	return note
}

// QuestionID is the id of a package's question in the owner's inbox (v2.12 SPEC Q1): p:<run>:<pkg>.
func QuestionID(run string, pkg core.PackageID) string { return "p:" + run + ":" + string(pkg) }

// QuestionsText is what a run with packages in question says (v2.12 SPEC Q11): "waiting on you: 2 questions".
func QuestionsText(n int) string {
	return fmt.Sprintf("waiting on you: %d %s", n, plural(n, "question", "questions"))
}

// WaitingOnQuestions reports whether an active plan run waits only on the owner's answers: it has packages in
// question and nothing under way: no package running or queued and no integration running. Packages not
// started yet wait behind the questions too, except in a graph run (graphGoesOn).
func WaitingOnQuestions(s core.RunState) bool {
	if s.Questions == 0 || isLandState(s) || (s.Status != core.RunRunning && s.Status != core.RunDraining) {
		return false
	}
	for _, b := range s.Batches {
		if b.Status == core.BatchIntegrating {
			return false
		}
		for _, p := range b.Packages {
			if p.Status == core.PkgRunning || p.Status == core.PkgQueued {
				return false
			}
		}
	}
	return !graphGoesOn(s)
}

// QuestionsForecast is why a run waiting only on the owner's answers has no forecast (v2.12 SPEC Q11), said
// instead of a finish time: "the run waits only on your answer to 1 question"; ok is false for any other run.
func QuestionsForecast(s core.RunState) (reason string, ok bool) {
	if !WaitingOnQuestions(s) {
		return "", false
	}
	return fmt.Sprintf("the run waits only on your %s to %d %s", plural(s.Questions, "answer", "answers"), s.Questions,
		plural(s.Questions, "question", "questions")), true
}

// noteOf is where a package failed, else that it waits out a rate limit, else its commit.
func noteOf(p core.PkgState) string {
	if note := failedAt(p.Stage, p.Reason); note != "" {
		return note
	}
	if p.RateLimited > 0 && p.Status == core.PkgQueued {
		return "rate limited, resumes after the pause"
	}
	return short(p.Commit)
}

// WritePause prints the line of a paused queue: until when and why.
func WritePause(w io.Writer, until time.Time, reason string, now time.Time) error {
	line := "queue paused until " + stamp(until)
	if until.After(now) {
		line += " (" + Dur(until.Sub(now)) + " from now)"
	}
	if reason != "" {
		line += ": " + reason
	}
	_, err := fmt.Fprintln(w, line)
	return err
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// StatusDoc is the --json form of one run's status.
type StatusDoc struct {
	ID      string     `json:"id"`
	Kind    string     `json:"kind"` // "plan" | "land" | "test"
	Project string     `json:"project"`
	Repo    string     `json:"repo"`
	Plan    string     `json:"plan"`
	Prefix  string     `json:"prefix"`
	Feature string     `json:"feature"`
	Status  string     `json:"status"`
	Reason  string     `json:"reason,omitempty"`
	After   string     `json:"after,omitempty"`  // the run it waits (or waited) for
	Branch  string     `json:"branch,omitempty"` // the branch it runs on after that run
	Started time.Time  `json:"started"`
	Ended   *time.Time `json:"ended,omitempty"`
	TookMS  int64      `json:"took_ms"`
	Usage   core.Usage `json:"usage"`
	PR      string     `json:"pr,omitempty"`
	Budget  float64    `json:"budget,omitempty"` // dollars; absent: no cap
	// Questions counts the packages in question, waiting on the owner's answer (v2.12 SPEC Q11).
	Questions int        `json:"questions,omitempty"`
	Batches   []BatchDoc `json:"batches"`
	// Shared is absent for a run without shared services (v2.35 SPEC H5).
	Shared *SharedDoc `json:"shared_services,omitempty"`
	// PullRequests is a land run's table: one row per pull request (absent for a plan run).
	PullRequests []LandRow `json:"pull_requests,omitempty"`
	// Test is a test run's header and outcome (v2.24 X3; absent for any other run).
	Test *TestInfo `json:"test,omitempty"`
}

// BatchDoc is one batch in a StatusDoc.
type BatchDoc struct {
	N           int         `json:"n"`
	Status      string      `json:"status"`
	PreHead     string      `json:"pre_head,omitempty"`
	Head        string      `json:"head,omitempty"`
	Packages    []PkgDoc    `json:"packages"`
	Integration *SessionDoc `json:"integration,omitempty"`
	Joins       []JoinDoc   `json:"joins,omitempty"` // a graph run's join sessions (v2.33)
}

// PkgDoc is one package in a StatusDoc.
type PkgDoc struct {
	ID       core.PackageID `json:"id"`
	Status   string         `json:"status"`
	Stage    string         `json:"stage,omitempty"`
	Reason   string         `json:"reason,omitempty"`
	Commit   string         `json:"commit,omitempty"`
	WaitedMS int64          `json:"waited_ms"`
	TookMS   int64          `json:"took_ms"`
	Session  SessionDoc     `json:"session"`
	// RateLimited counts the package's sessions that ended on a rate limit.
	RateLimited int `json:"rate_limited,omitempty"`
	// Resumes counts its resumed sessions; Uncapped is set when its last session ran without a memory cap.
	Resumes  int  `json:"resumes,omitempty"`
	Uncapped bool `json:"uncapped,omitempty"`
	// Question is what a package in question asked, with its id in the owner's inbox (v2.12 SPEC Q11).
	Question *QuestionDoc `json:"question,omitempty"`
	// A graph run's package (v2.33 SPEC G5): what it still waits on, how many wait on it, directly or not, and
	// whether and when it was merged.
	WaitsOn  []core.PackageID `json:"waits_on,omitempty"`
	HoldsUp  int              `json:"holds_up,omitempty"`
	Merged   bool             `json:"merged,omitempty"`
	MergedAt *time.Time       `json:"merged_at,omitempty"`
	// Containers is absent for a package that had none (v2.34 SPEC C6).
	Containers *ContainersDoc `json:"containers,omitempty"`
}

// QuestionDoc is the open question of a package in a PkgDoc.
type QuestionDoc struct {
	ID        string   `json:"id"`
	Questions []string `json:"questions"`
	Default   string   `json:"default,omitempty"`
}

// SessionDoc is a session in a StatusDoc.
type SessionDoc struct {
	SessionID  string     `json:"session_id,omitempty"`
	Model      string     `json:"model,omitempty"`
	Effort     string     `json:"effort,omitempty"`
	Exit       int        `json:"exit"`
	Signal     string     `json:"signal,omitempty"`
	OOM        bool       `json:"oom"`
	Timeout    string     `json:"timeout,omitempty"`
	DurationMS int64      `json:"duration_ms"`
	Usage      core.Usage `json:"usage"`
	PeakBytes  int64      `json:"peak_bytes"`
	PeakCapped bool       `json:"peak_capped,omitempty"` // it hit its memory cap: the peak is at least peak_bytes
}

func sessionDoc(s core.SessionState) SessionDoc {
	return SessionDoc{SessionID: s.SessionID, Model: s.Model, Effort: s.Effort, Exit: s.Exit, Signal: s.Signal, OOM: s.OOM,
		Timeout: s.Timeout, DurationMS: s.Duration.Milliseconds(), Usage: s.Usage, PeakBytes: s.PeakBytes, PeakCapped: s.PeakCapped}
}

// Doc returns the run's status as a StatusDoc.
func (v *View) Doc(now time.Time) StatusDoc {
	s := v.State
	d := StatusDoc{ID: v.ID, Kind: core.RunKindPlan, Project: s.Project, Repo: s.Repo, Plan: s.Plan, Prefix: s.Prefix, Feature: s.Feature,
		Status: s.Status, Reason: s.Reason, After: s.After, Branch: s.AfterBranch, Started: v.Started, TookMS: v.Took(now).Milliseconds(), Usage: s.Usage(),
		Budget: s.Budget, Questions: s.Questions, Batches: []BatchDoc{}, Shared: v.sharedDoc(now)}
	if !v.Ended.IsZero() {
		e := v.Ended
		d.Ended = &e
	}
	if v.PR != nil {
		d.PR = v.PR.URL
	}
	if v.IsLand() {
		d.Kind, d.PullRequests = core.RunKindLand, v.LandRows()
	}
	if v.IsTest() {
		t := v.Test()
		d.Kind, d.Test = core.RunKindTest, &t
	}
	holds, times := HoldsUp(s), v.containerTimes(now)
	for _, b := range s.Batches {
		bd := BatchDoc{N: b.N, Status: b.Status, PreHead: b.PreHead, Head: b.Head, Packages: []PkgDoc{}}
		for _, p := range b.Packages {
			pd := PkgDoc{ID: p.ID, Status: p.Status, Stage: p.Stage, Reason: p.Reason,
				Commit: p.Commit, WaitedMS: v.Waits[p.ID].Milliseconds(), TookMS: pkgTime(p, now).Milliseconds(),
				Session: sessionDoc(p.Session), RateLimited: p.RateLimited, Resumes: v.Resumes[p.ID], Uncapped: v.Uncapped[p.ID],
				WaitsOn: WaitsOn(s, p), HoldsUp: holds[p.ID], Merged: p.Merged, Containers: v.containersDoc(p, times)}
			if !p.MergedAt.IsZero() {
				at := p.MergedAt
				pd.MergedAt = &at
			}
			if p.Status == core.PkgQuestion && p.Question != nil {
				pd.Question = &QuestionDoc{ID: QuestionID(v.ID, p.ID), Questions: p.Question.Questions, Default: p.Question.Default}
			}
			bd.Packages = append(bd.Packages, pd)
		}
		if b.Integration != nil {
			sd := sessionDoc(*b.Integration)
			bd.Integration = &sd
		}
		bd.Joins = v.joinDocs(b.Joins)
		d.Batches = append(d.Batches, bd)
	}
	return d
}

// RunDoc is one row of `status --all --json`.
type RunDoc struct {
	ID       string     `json:"id"`
	Kind     string     `json:"kind"` // "plan" | "land"
	Project  string     `json:"project"`
	Repo     string     `json:"repo"`
	Plan     string     `json:"plan"`
	Prefix   string     `json:"prefix"`
	Feature  string     `json:"feature"`
	Status   string     `json:"status"`
	Reason   string     `json:"reason,omitempty"`
	After    string     `json:"after,omitempty"` // the run a waiting (or cancelled) run waits for
	Started  time.Time  `json:"started"`
	Ended    *time.Time `json:"ended,omitempty"`
	Read     bool       `json:"read"`
	Packages int        `json:"packages"`
	Done     int        `json:"done"`
	Failed   int        `json:"failed"`
	Usage    core.Usage `json:"usage"`
	Budget   float64    `json:"budget,omitempty"` // dollars; absent: no cap
	Outcome  OutcomeDoc `json:"outcome"`
}

// OutcomeDoc is a run's core.Outcome in a RunDoc.
type OutcomeDoc struct {
	Resumes            int    `json:"resumes"`
	FailedIntegrations int    `json:"failed_integrations"`
	RateLimitPauses    int    `json:"rate_limit_pauses"`
	PressureStops      int    `json:"pressure_stops"`
	Uncapped           int    `json:"uncapped"`
	PR                 string `json:"pr,omitempty"`
	PRMerged           bool   `json:"pr_merged"`
}

func outcomeDoc(o core.Outcome) OutcomeDoc {
	return OutcomeDoc{Resumes: o.Resumes, FailedIntegrations: o.FailedIntegrations, RateLimitPauses: o.RateLimitPauses,
		PressureStops: o.PressureStops, Uncapped: o.Uncapped, PR: o.PRURL, PRMerged: o.PRMerged}
}

// afterOf is the run a waiting or cancelled run waits for (core.RunSummary.After); "" for any other run.
func afterOf(r core.RunSummary) string {
	if r.Status != core.RunWaiting && r.Status != core.RunCancelled {
		return ""
	}
	return r.After
}

// kindOf is a run's kind: its Kind, else the kind of its prefix.
func kindOf(r core.RunSummary) string {
	if r.Kind != "" {
		return r.Kind
	}
	return core.RunKind(r.Prefix)
}

// RunDocs turns run summaries into their --json rows; waiting and cancelled runs name the run they wait for.
func RunDocs(runs []core.RunSummary) []RunDoc {
	out := make([]RunDoc, 0, len(runs))
	for _, r := range runs {
		d := RunDoc{ID: r.ID, Kind: kindOf(r), Project: r.Project, Repo: r.Repo, Plan: r.Plan, Prefix: r.Prefix, Feature: r.Feature,
			Status: r.Status, Reason: r.Reason, After: afterOf(r), Started: r.Started, Read: r.Read, Packages: r.Packages, Done: r.Done,
			Failed: r.Failed, Usage: r.Usage, Budget: r.Budget, Outcome: outcomeDoc(r.Outcome)}
		if !r.Ended.IsZero() {
			e := r.Ended
			d.Ended = &e
		}
		out = append(out, d)
	}
	return out
}

// WriteList prints one line per run: id, project, status, start, duration, packages and cost. A waiting run's
// status names the run it waits for.
func WriteList(w io.Writer, runs []core.RunSummary, now time.Time) error {
	if len(runs) == 0 {
		_, err := fmt.Fprintln(w, "no runs; start one with `wavego run <plan> --all`")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RUN\tPROJECT\tSTATUS\tSTARTED\tTOOK\tPACKAGES\tTOKENS\tCOST\tREAD")
	for _, r := range runs {
		end := r.Ended
		if end.IsZero() {
			end = now
		}
		read := "no"
		if r.Read {
			read = "yes"
		}
		status := r.Status
		if a := afterOf(r); a != "" && r.Status == core.RunWaiting {
			status += " for " + a
		}
		if r.Reason != "" {
			status += " (" + r.Reason + ")"
		}
		pk := fmt.Sprintf("%d/%d done", r.Done, r.Packages)
		if kindOf(r) == core.RunKindLand {
			pk = fmt.Sprintf("land: %d/%d merged", r.Done, r.Packages)
		}
		if r.Failed > 0 {
			pk += fmt.Sprintf(", %d failed", r.Failed)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.ID, r.Project, status, stamp(r.Started),
			Dur(end.Sub(r.Started)), pk, Tokens(r.Usage.Total()), costOfCap(r.Usage.CostUSD, r.Budget), read)
	}
	return tw.Flush()
}

// JSON marshals v indented, with a final newline.
func JSON(v any) ([]byte, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// TotalsCost is the cost of a total row: "$41.20", or "$41.20 (2 partial)" when it counts partial figures
// (v2.4 SPEC §2).
func TotalsCost(t core.Totals) string {
	if t.Partial == 0 {
		return Cost(t.Cost)
	}
	return fmt.Sprintf("%s (%d partial)", Cost(t.Cost), t.Partial)
}

// ActiveTotalsLine is the one line that ends `wavego status` and wave_status with no argument (v2.4 SPEC §2):
// the totals of the active runs (core.Query.ActiveTotals) and the sessions running now (Running). questions,
// when given, is how many packages of the active runs are in question (the sum of RunState.Questions); the line
// then adds "questions <n>" when any (v2.12 SPEC Q11).
func ActiveTotalsLine(t core.Totals, running int, questions ...int) string {
	all := t.Done + t.NotDone + t.Held + t.Waiting
	mem := Bytes(t.EstimateSum)
	if t.EstimateSum <= 0 {
		mem = "0"
	}
	line := fmt.Sprintf("total: %d active %s, cost %s, tokens %s, %d %s running, %d of %d packages done, memory in use %s",
		t.Rows, plural(t.Rows, "run", "runs"), TotalsCost(t), Tokens(t.Tokens.Total()), running,
		plural(running, "session", "sessions"), t.Done, all, mem)
	q := 0
	for _, n := range questions {
		q += n
	}
	if q > 0 {
		line += fmt.Sprintf(", questions %d", q)
	}
	return line
}

// Running is how many sessions of a run are running now: its packages running and its integrations and joins under way.
func Running(s core.RunState) int {
	n := 0
	for _, b := range s.Batches {
		for _, p := range b.Packages {
			if p.Status == core.PkgRunning {
				n++
			}
		}
		if b.Status == core.BatchIntegrating {
			n++
		}
		for _, j := range b.Joins {
			if j.Status == core.JoinRunning {
				n++
			}
		}
	}
	return n
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
