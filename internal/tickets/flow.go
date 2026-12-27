package tickets

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/ticketmerge"
)

// PlanResult is what planning a ticket gives: the fields of ticketplan.Result, which the wiring copies over,
// and the packages of the stored plan when it is ready ("<id> <title>", for the comment of F1).
type PlanResult struct {
	Ready     bool
	Summary   string
	Questions []string
	Files     []string
	Size      string
	PlanName  string
	Problems  []string
	Packages  []string
	CostUSD   float64
}

// RunInfo is how a run stands, as the flow needs it (F4, F6).
type RunInfo struct {
	Status  string  // a core run status: waiting, running, draining, finished, stopped, interrupted, cancelled
	PR      int     // the pull request the run opened; 0: none (yet)
	CostUSD float64 // what the run cost so far
	Reason  string  // why the run ended as it did, from its state
	// Merged is whether a land merged its pull request.
	Merged bool
	// TriageRunning is true while the triage of a stopped run is still looking for the cause.
	TriageRunning bool
	Cause, Next   string   // the triage's cause and next step, when it finished
	Notes         []string // the "how to try" and "what to look at" notes of the run's reports
	// StopBy is who stopped or drained the run since its last start (core.RunState.StopBy): "signal", "stop",
	// "budget", or "" when nobody did.
	StopBy string
	// PRURL is the web address of the pull request, linked on a Jira ticket when it enters review (v2.15 J3).
	PRURL string
}

// Deps is everything Advance needs, as functions the wiring fills and tests replace.
type Deps struct {
	Forge  func(repo string) (core.IssueForge, error) // the forge of a repository
	Home   string                                     // $WAVEGO_HOME, where the store is
	Config config.Tickets
	Now    func() time.Time
	// Plan plans the issue of a ticket in repo.
	Plan func(ctx context.Context, repo string, issue core.Issue) (PlanResult, error)
	// Start starts the stored plan in repo, after the run after when it is not ""; it returns the run's id.
	Start func(ctx context.Context, repo, plan, after string) (run string, err error)
	// RunState says how a run stands: its status, its pull request, its cost so far, its triage and notes.
	RunState func(repo, run string) (RunInfo, error)
	// Resume resumes the run of repo in the background (wavego resume <run> --detach); an error says it was
	// refused or did not start.
	Resume func(ctx context.Context, repo, run string) error
	// Guard says whether the pull request may be merged without a person; reason says why not.
	Guard func(f core.IssueForge, pr int, maxLines int, sensitive []string) (ok bool, reason string, err error)
	// Land starts a detached land of the reviewed pull request and returns its run.
	Land func(ctx context.Context, repo string, pr int) (detachedRun string, err error)
	// Notify tells the owner of the question a ticket asks when it enters question (v2.12 SPEC Q8): the
	// wiring's notify.Question; nil sends nothing. Its error is only logged.
	Notify func(q core.Question) error
}

// logOut is where the flow logs what it does not stop for; tests replace it.
var logOut io.Writer = os.Stderr

// The comments wavego writes on an issue (F7): each starts with "wavego:", says what happened and what the
// owner can do, and ends with the run id (footer).
const (
	CommentQuestion = "wavego: this issue needs answers before it can be planned.\n\n%s\n\n" +
		"Answer in a comment here; the next poll plans the issue again with the whole thread."
	CommentRunning = "wavego: the plan is ready and its run has started.\n\n%s\n\n" +
		"The pull request is linked here when the run ends. Remove the label %s to stop it being followed."
	CommentRunningAfter = "The run waits for run %s to finish first, because both change the same files."
	CommentReview       = "wavego: the run finished and opened pull request #%d; it cost $%.2f.\n\n%s" +
		"Review the pull request and merge it, or add the label %s to let wavego land it."
	CommentNotes       = "To try or to look at:\n%s\n\n"
	CommentBlockedPlan = "wavego: planning this issue failed, so no run was started.\n\n%s\n\n" +
		"Edit the issue if it needs it, then comment " + RetryWord + " on a line of its own to plan it again with " +
		"the whole thread, or remove the label %s and add it again to plan it afresh."
	CommentBlockedRun = "wavego: the run stopped without a pull request.\n\n%s\n\n" +
		"Nothing is retried on its own: resume the run or start it again, comment " + RetryWord + " on a line of " +
		"its own to plan the issue again with the whole thread, or remove the label %s to drop the ticket."
	CommentBlockedStart = "wavego: the plan is stored, but its run did not start, and the polls have stopped trying.\n\n%s\n\n" +
		"Fix the cause, then comment " + RetryWord + " on a line of its own to start the stored plan again, or remove " +
		"the label %s and add it again to plan the issue afresh."
	CommentGuard = "wavego: pull request #%d needs a person before it is merged. %s\n\n" +
		"Review and merge it yourself; wavego will not land it."
	CommentMerging = "wavego: pull request #%d passed the merge guard, and a land with your say-so has started.\n\n" +
		"The issue closes when the pull request merges."
	CommentLandFailed = "wavego: the land of pull request #%d ended without a merge: %s\n\n" +
		"The pull request is back in review. Remove the label %s and add it again to land it once more, " +
		"or merge it yourself."
	CommentMerged = "wavego: pull request #%d is merged, and this issue closes with it. Nothing more is needed here."
	// CommentFooter ends every comment with the run id; CommentNoRun when no run has started.
	CommentFooter = "\n\nwavego run: %s"
	CommentNoRun  = "none yet"
)

// The texts that differ on a Jira ticket (v2.15 J5). The footer names the ticket's key after the run.
const (
	CommentFooterJira      = "\n\nwavego run: %s, ticket %s"
	CommentMergingJira     = "wavego: pull request #%d passed the merge guard, and a land with your say-so has started.\n\n%s"
	CommentMergingMoves    = "The ticket moves to %s when the pull request merges."
	CommentMergingStays    = "The ticket stays as it is; move it when you are ready."
	CommentMergedMoved     = "wavego: pull request #%d is merged and the ticket moved to %s. Nothing more is needed here."
	CommentMergedNotMoved  = "wavego: pull request #%d is merged. Move the ticket when you are ready."
	CommentNotMovedWhy     = "\n\nThe ticket could not be moved: %s"
	CommentNotLinked       = "The pull request could not be linked on the ticket: %s\n\n"
	jiraDoneStatusFallback = "a Done status"
)

// The Reason of a Jira ticket after its pull request was linked or its transition tried (v2.15 J3, J5): the
// status it moved to, or a warning; neither blocks the ticket.
const (
	reasonMoved     = "moved to "
	reasonNotMoved  = "warning: the ticket was not moved: "
	reasonNotLinked = "warning: the pull request was not linked on the ticket: "
)

// isJira says whether the ticket comes from a Jira project.
func isJira(t core.Ticket) bool { return t.Source == core.TicketSourceJira || t.Key != "" }

// The prefixes of a review ticket's Reason: the guard said no (commented once), or a land ended without a
// merge (no land again until merge_label is taken off and put back).
const (
	reasonGuard      = "the merge guard: "
	reasonLandFailed = "the land ended without a merge: "
)

// ReasonNoPlace is the Reason of a ticket that stays picked because the machine's queue had no free place for
// its planning session (v2.9 SPEC Q2); the next poll plans it.
const ReasonNoPlace = "waiting for a free place in the memory queue"

// RetryWord, alone on a line of a comment by a trusted login written after the ticket was blocked, moves a
// blocked ticket back to picked, and it is planned again with the whole thread.
const RetryWord = "/retry"

// StageStart is the Stage of a blocked ticket whose plan is stored but whose run did not start (v2.11 R6):
// each later poll starts the stored plan again, at most tickets.start_retries times, with no new planning.
const StageStart = "start"

// notStarted is in the Reason of a ticket whose stored plan's run did not start; a ticket blocked before
// v2.11 with it in its Reason is read as StageStart with no tries used.
const notStarted = " is stored, but its run did not start"

// ReasonRetry is the Reason of a ticket that a /retry moved back to picked; the next poll plans it.
const ReasonRetry = "a " + RetryWord + " comment asked to plan it again"

// noPlace reports whether err says the queue had no place for the planning session: an error with a NoPlace
// method that says so (ticketplan.ErrNoPlace, which this package cannot import).
func noPlace(err error) bool {
	var np interface{ NoPlace() bool }
	return errors.As(err, &np) && np.NoPlace()
}

// Advance moves a ticket one step on (SPEC §4), as a state machine over its state: one step per call. A
// state change writes its labels and at most one comment (F7); a step whose function Deps lacks leaves the
// ticket where it is; when that fails, the ticket is still moved on
// and the next call writes them before anything else. A call that finds nothing new writes nothing on GitHub.
func Advance(ctx context.Context, d Deps, t core.Ticket) (core.Ticket, error) {
	switch t.State {
	case core.TicketDropped, core.TicketIgnored, "":
		return t, nil
	}
	if t.Repo == "" || d.Forge == nil {
		return t, nil
	}
	f, err := d.Forge(t.Repo)
	if err != nil {
		return t, err
	}
	if pending(t) {
		return d.announce(f, t)
	}
	switch t.State {
	case core.TicketPicked:
		if t.Reason == ReasonNoPlace || t.Reason == ReasonRetry {
			// It found no place in the queue, or a /retry asked for it: it goes to planning and is planned in
			// this one step.
			nt, err := d.pick(t)
			if err != nil || nt.State != core.TicketPlanning {
				return nt, err
			}
			return d.plan(ctx, f, nt)
		}
		return d.pick(t)
	case core.TicketPlanning:
		return d.plan(ctx, f, t)
	case core.TicketQuestion:
		return d.answered(f, t)
	case core.TicketRunning:
		return d.follow(ctx, f, t)
	case core.TicketReview:
		return d.review(ctx, f, t)
	case core.TicketMerging:
		return d.merging(f, t)
	case core.TicketBlocked:
		return d.blocked(ctx, f, t)
	}
	return t, nil
}

func (d Deps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// announced are the states whose entry writes labels and a comment.
var announced = []core.TicketState{core.TicketQuestion, core.TicketRunning, core.TicketReview, core.TicketBlocked,
	core.TicketMerging, core.TicketMerged}

// pending says whether the ticket's state change has not been written on GitHub yet.
func pending(t core.Ticket) bool {
	return slices.Contains(announced, t.State) && t.Commented != t.State
}

// emit records a ticket event in the machine's events.jsonl. It runs after GitHub was written, so a failure
// cannot undo anything: it is left out rather than stop the step.
func (d Deps) emit(typ string, t core.Ticket) {
	if d.Home == "" {
		return
	}
	e := core.NewEvent(typ, core.TicketEventData{Repo: t.Repo, Number: t.Number, State: t.State, Run: t.Run, PR: t.PR, Reason: t.Reason})
	e.Time = t.Updated
	_ = AppendEvent(d.Home, e)
}

// enter moves t into state s, records the event and writes the labels and the comment of s. A failed write
// is tried again on the next call (pending).
// packages are the plan's packages, for the running comment.
func (d Deps) enter(f core.IssueForge, t core.Ticket, s core.TicketState, event string, packages ...string) core.Ticket {
	t.State, t.Updated = s, d.now()
	if s == core.TicketBlocked {
		t.BlockedAt = t.Updated
	}
	if event != "" {
		d.emit(event, t)
	}
	if nt, err := d.write(f, t, packages); err == nil {
		t = nt
	}
	return t
}

// notify tells the owner of the question ticket t asks; a failure is only logged.
func (d Deps) notify(t core.Ticket) {
	if d.Notify == nil {
		return
	}
	q := QuestionOf(t)
	if err := d.Notify(q); err != nil {
		fmt.Fprintf(logOut, "wavego: the notification of question %s failed: %v\n", q.ID, err)
	}
}

// QuestionOf is the open question of a ticket in state question (v2.12 SPEC Q1): id t:<project>:<issue>,
// its questions as numbered lines.
func QuestionOf(t core.Ticket) core.Question {
	project := filepath.Base(t.Repo)
	lines := make([]string, len(t.Questions))
	for i, l := range t.Questions {
		lines[i] = strconv.Itoa(i+1) + ". " + strings.TrimSpace(l)
	}
	return core.Question{ID: "t:" + project + ":" + strconv.Itoa(t.Number), Kind: core.QuestionTicket, Blocking: true,
		Project: project, Repo: t.Repo, Issue: t.Number, URL: t.URL, Text: strings.Join(lines, "\n"), Asked: t.AskedAt}
}

// announce writes the labels and the comment of the ticket's state, and marks it written. Written again after
// a failure, the running comment goes without the packages, which only the planning call knows.
func (d Deps) announce(f core.IssueForge, t core.Ticket) (core.Ticket, error) {
	return d.write(f, t, nil)
}

func (d Deps) write(f core.IssueForge, t core.Ticket, packages []string) (core.Ticket, error) {
	n := t.Number
	switch t.State {
	case core.TicketQuestion:
		if err := f.AddLabels(n, LabelQuestion); err != nil {
			return t, err
		}
	case core.TicketReview:
		if err := f.AddLabels(n, LabelReview); err != nil {
			return t, err
		}
	case core.TicketBlocked:
		if err := f.AddLabels(n, LabelBlocked); err != nil {
			return t, err
		}
		if t.Stage == StageStart && !d.startExhausted(t) {
			// The next polls start it again; only the last failed try writes the comment.
			t.Commented = t.State
			return t, nil
		}
	case core.TicketRunning:
		if t.Stage == StageStart {
			// Started again after it was blocked at the start stage: the blocked label goes.
			if err := f.RemoveLabel(n, LabelBlocked); err != nil {
				return t, err
			}
		}
	case core.TicketMerged:
		for _, l := range []string{LabelWorking, LabelQuestion, LabelReview, LabelBlocked} {
			if err := f.RemoveLabel(n, l); err != nil {
				return t, err
			}
		}
		if err := f.AddLabels(n, LabelMerged); err != nil {
			return t, err
		}
	}
	if err := f.CommentIssue(n, d.comment(t, packages)); err != nil {
		return t, err
	}
	t.Commented = t.State
	if t.State == core.TicketRunning {
		t.Stage, t.StartTries = "", 0
	}
	return t, nil
}

// Footer is the end of every comment: the ticket's run, or none yet.
func Footer(run string) string {
	if run == "" {
		run = CommentNoRun
	}
	return fmt.Sprintf(CommentFooter, run)
}

// footer is the end of the ticket's comments: Footer, with the key on a Jira ticket.
func footer(t core.Ticket) string {
	if !isJira(t) {
		return Footer(t.Run)
	}
	run := t.Run
	if run == "" {
		run = CommentNoRun
	}
	return fmt.Sprintf(CommentFooterJira, run, t.Ref())
}

// comment is the text of the comment for the ticket's state; packages go in the running comment.
func (d Deps) comment(t core.Ticket, packages []string) string {
	cfg := d.Config
	var s string
	switch t.State {
	case core.TicketQuestion:
		s = fmt.Sprintf(CommentQuestion, bullets(t.Questions))
	case core.TicketRunning:
		s = fmt.Sprintf(CommentRunning, runDetails(t, packages), cfg.Label)
	case core.TicketReview:
		if strings.HasPrefix(t.Reason, reasonLandFailed) {
			s = fmt.Sprintf(CommentLandFailed, t.PR, strings.TrimPrefix(t.Reason, reasonLandFailed), cfg.MergeLabel)
			break
		}
		notes := ""
		if d.RunState != nil {
			if info, err := d.RunState(t.Repo, t.Run); err == nil && len(info.Notes) > 0 {
				notes = fmt.Sprintf(CommentNotes, bullets(info.Notes))
			}
		}
		if why, ok := strings.CutPrefix(t.Reason, reasonNotLinked); ok {
			notes += fmt.Sprintf(CommentNotLinked, why)
		}
		s = fmt.Sprintf(CommentReview, t.PR, t.CostUSD, notes, cfg.MergeLabel)
	case core.TicketBlocked:
		if t.Stage == StageStart {
			s = fmt.Sprintf(CommentBlockedStart, t.Reason, cfg.Label)
		} else if t.Run == "" {
			s = fmt.Sprintf(CommentBlockedPlan, t.Reason, cfg.Label)
		} else {
			s = fmt.Sprintf(CommentBlockedRun, t.Reason, cfg.Label)
		}
	case core.TicketMerging:
		if !isJira(t) {
			s = fmt.Sprintf(CommentMerging, t.PR)
			break
		}
		next := CommentMergingStays
		if cfg.JiraDone != config.JiraDoneOff {
			status := cfg.JiraDone
			if status == "" {
				status = jiraDoneStatusFallback
			}
			next = fmt.Sprintf(CommentMergingMoves, status)
		}
		s = fmt.Sprintf(CommentMergingJira, t.PR, next)
	case core.TicketMerged:
		if !isJira(t) {
			s = fmt.Sprintf(CommentMerged, t.PR)
			break
		}
		if status, ok := strings.CutPrefix(t.Reason, reasonMoved); ok {
			s = fmt.Sprintf(CommentMergedMoved, t.PR, status)
			break
		}
		s = fmt.Sprintf(CommentMergedNotMoved, t.PR)
		if why, ok := strings.CutPrefix(t.Reason, reasonNotMoved); ok {
			s += fmt.Sprintf(CommentNotMovedWhy, why)
		}
	}
	return s + footer(t)
}

// runDetails is the body of the running comment: the summary, the packages, the files and the wait.
func runDetails(t core.Ticket, packages []string) string {
	var parts []string
	if s := strings.TrimSpace(t.Summary); s != "" {
		parts = append(parts, s)
	}
	if len(packages) > 0 {
		parts = append(parts, "Packages:\n"+bullets(packages))
	}
	if len(t.Files) > 0 {
		parts = append(parts, "Files:\n"+bullets(t.Files))
	}
	if t.After != "" {
		parts = append(parts, fmt.Sprintf(CommentRunningAfter, t.After))
	}
	if len(parts) == 0 {
		return "Plan " + t.Plan + "."
	}
	return strings.Join(parts, "\n\n")
}

func bullets(lines []string) string {
	var b strings.Builder
	for i, l := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("- " + strings.TrimSpace(l))
	}
	return b.String()
}

// others are the other tickets of t's repository in the store.
func (d Deps) others(t core.Ticket) ([]core.Ticket, error) {
	all, err := List(d.Home, filepath.Base(t.Repo))
	if err != nil {
		return nil, err
	}
	var out []core.Ticket
	for _, o := range all {
		if o.Number != t.Number && filepath.Clean(o.Repo) == filepath.Clean(t.Repo) {
			out = append(out, o)
		}
	}
	return out, nil
}

// pick moves a picked ticket to planning, unless max_runs ticket runs of its repository are going (F3).
func (d Deps) pick(t core.Ticket) (core.Ticket, error) {
	if d.Plan == nil {
		return t, nil // not wired: the ticket stays where it is
	}
	if max := d.Config.MaxRuns; max > 0 {
		others, err := d.others(t)
		if err != nil {
			return t, err
		}
		going := 0
		for _, o := range others {
			if o.State == core.TicketPlanning || o.State == core.TicketRunning {
				going++
			}
		}
		if going >= max {
			t.Reason = fmt.Sprintf("waiting: %d ticket runs of this repository are going, tickets.max_runs is %d", going, max)
			return t, nil
		}
	}
	t.State, t.Reason, t.Updated = core.TicketPlanning, "", d.now()
	return t, nil
}

// plan runs the planning session of a planning ticket: questions → question; a ready plan → its run starts,
// after an earlier ticket run that changes the same files (F1, F3); a failure → blocked.
func (d Deps) plan(ctx context.Context, f core.IssueForge, t core.Ticket) (core.Ticket, error) {
	if d.Plan == nil || d.Start == nil {
		return t, nil // not wired: the ticket stays where it is
	}
	iss, err := f.Issue(t.Number)
	if err != nil {
		return t, err
	}
	res, err := d.Plan(ctx, t.Repo, iss)
	switch {
	case err != nil && noPlace(err):
		// No place in the queue: back to picked, nothing written on GitHub; the next poll tries again.
		t.State, t.Reason = core.TicketPicked, ReasonNoPlace
		return t, nil
	case err != nil:
		t.Reason = "The planning session could not start: " + err.Error()
		return d.enter(f, t, core.TicketBlocked, core.EventTicketBlocked), nil
	case len(res.Problems) > 0:
		t.Reason = "The planning failed: " + strings.Join(res.Problems, "; ")
		return d.enter(f, t, core.TicketBlocked, core.EventTicketBlocked), nil
	case !res.Ready || res.PlanName == "":
		t.Summary, t.Questions, t.AskedAt = res.Summary, res.Questions, d.now()
		if len(t.Questions) == 0 {
			t.Questions = []string{"The plan is not ready, and the planning session asked nothing; say more about what is wanted."}
		}
		t = d.enter(f, t, core.TicketQuestion, core.EventTicketQuestion)
		d.notify(t)
		return t, nil
	}
	t.Summary, t.Questions, t.Files, t.Plan, t.Reason = res.Summary, nil, res.Files, res.PlanName, ""
	after, err := d.after(t)
	if err != nil {
		return t, err
	}
	t.Updated = d.now()
	d.emit(core.EventTicketPlanned, t)
	run, err := d.Start(ctx, t.Repo, res.PlanName, after)
	if err != nil {
		// Blocked at the start stage: the next polls start the stored plan again, and only the last failed try
		// writes a comment.
		t.Reason, t.Stage, t.StartTries = startReason(res.PlanName, err), StageStart, 0
		return d.enter(f, t, core.TicketBlocked, core.EventTicketBlocked), nil
	}
	t.Run, t.After = run, after
	return d.enter(f, t, core.TicketRunning, core.EventTicketStarted, res.Packages...), nil
}

// after is the run of the latest running ticket of the repository that changes the same files as t, which
// t's run waits for; "" when there is none.
func (d Deps) after(t core.Ticket) (string, error) {
	others, err := d.others(t)
	if err != nil {
		return "", err
	}
	after := ""
	var latest time.Time
	for _, o := range others {
		if o.State == core.TicketRunning && o.Run != "" && overlap(t.Files, o.Files) && !o.Updated.Before(latest) {
			after, latest = o.Run, o.Updated
		}
	}
	return after, nil
}

// startReason is the Reason of a ticket whose stored plan's run did not start.
func startReason(plan string, err error) string {
	return "The plan " + plan + notStarted + ": " + err.Error()
}

// startExhausted says whether a start-stage ticket has used its tries: it stays blocked, with its comment.
func (d Deps) startExhausted(t core.Ticket) bool {
	return t.StartTries >= d.Config.StartRetries
}

// blocked steps a blocked ticket. At the start stage (or blocked before v2.11 by a run that did not start), a
// /retry or a try left starts the stored plan again; any other blocked ticket is planned again by a /retry,
// else follows its run, which a person may have resumed (v2.36 S1).
func (d Deps) blocked(ctx context.Context, f core.IssueForge, t core.Ticket) (core.Ticket, error) {
	if t.Stage == "" && t.Run == "" && t.Plan != "" && strings.Contains(t.Reason, notStarted) {
		t.Stage, t.StartTries = StageStart, 0 // blocked before v2.11: no tries used
	}
	if t.Stage != StageStart {
		nt, err := d.retry(f, t)
		if err != nil || nt.State != core.TicketBlocked {
			return nt, err
		}
		return d.refollow(f, t)
	}
	asked, err := d.retried(f, t)
	if err != nil {
		return t, err
	}
	if asked {
		// The /retry is used: the tries start over, and a later /retry must come after this one.
		t.StartTries, t.BlockedAt = 0, d.now()
		return d.restart(ctx, f, t)
	}
	if d.startExhausted(t) {
		return t, nil
	}
	return d.restart(ctx, f, t)
}

// refollow looks at the run of a blocked ticket (v2.36 S1): finished with a pull request → review; at work
// again → running, with no comment, since the issue has one for this run. Anything else, a run that cannot be
// read included, leaves the ticket exactly as it is: it never resumes a run, and its updated time, from which a
// /retry counts when blocked_at is missing, stays. The blocked label goes first, so that a failure there leaves
// the ticket blocked and the next poll does the whole step again.
func (d Deps) refollow(f core.IssueForge, t core.Ticket) (core.Ticket, error) {
	if d.RunState == nil || t.Run == "" {
		return t, nil
	}
	info, err := d.RunState(t.Repo, t.Run)
	if err != nil {
		return t, nil // gc removed the run's folder, say: nobody is told at every poll
	}
	switch info.Status {
	case core.RunFinished:
		if info.PR <= 0 {
			return t, nil
		}
		if err := f.RemoveLabel(t.Number, LabelBlocked); err != nil {
			return t, err
		}
		return d.toReview(f, t, info), nil
	case core.RunWaiting, core.RunRunning, core.RunDraining:
		if err := f.RemoveLabel(t.Number, LabelBlocked); err != nil {
			return t, err
		}
		t.State, t.Reason, t.CostUSD, t.Updated = core.TicketRunning, "", info.CostUSD, d.now()
		t.Commented = t.State // or the next poll would write the running comment (pending)
		t.StartTries = 0      // a person resumed it: resumeSignalled has all its tries again
		d.emit(core.EventTicketStarted, t)
	}
	return t, nil
}

// restart starts a start-stage ticket's stored plan again, with no new planning: it runs, and the blocked label
// goes; or the try is counted, and the last one writes the comment.
func (d Deps) restart(ctx context.Context, f core.IssueForge, t core.Ticket) (core.Ticket, error) {
	if d.Start == nil {
		return t, nil // not wired: the ticket stays where it is
	}
	after, err := d.after(t)
	if err != nil {
		return t, err
	}
	run, err := d.Start(ctx, t.Repo, t.Plan, after)
	if err != nil {
		t.StartTries++
		t.Reason, t.Updated = startReason(t.Plan, err), d.now()
		if d.startExhausted(t) {
			return d.enter(f, t, core.TicketBlocked, core.EventTicketBlocked), nil
		}
		return t, nil
	}
	t.Run, t.After, t.Reason = run, after, ""
	return d.enter(f, t, core.TicketRunning, core.EventTicketStarted), nil
}

// overlap says whether two lists of files share one: the same path, one under the other's folder, or a glob
// of one that matches the other.
func overlap(a, b []string) bool {
	for _, x := range a {
		x = strings.TrimSuffix(filepath.ToSlash(filepath.Clean(x)), "/")
		for _, y := range b {
			y = strings.TrimSuffix(filepath.ToSlash(filepath.Clean(y)), "/")
			if x == y || strings.HasPrefix(y, x+"/") || strings.HasPrefix(x, y+"/") {
				return true
			}
			if ok, _ := ticketmerge.Match(x, y); ok {
				return true
			}
			if ok, _ := ticketmerge.Match(y, x); ok {
				return true
			}
		}
	}
	return false
}

// answered moves a question ticket back to planning once a trusted login commented after the questions (F2).
// wavego's own comments, which may come from the same login, do not count.
func (d Deps) answered(f core.IssueForge, t core.Ticket) (core.Ticket, error) {
	iss, err := f.Issue(t.Number)
	if err != nil {
		return t, err
	}
	trusted, err := TrustedFor(f, d.Config, t.Repo)
	if err != nil {
		return t, err
	}
	for _, c := range iss.Comments {
		if c.Bot || !c.At.After(t.AskedAt) || !IsTrusted(c.Author, trusted) ||
			strings.HasPrefix(strings.TrimSpace(c.Body), "wavego:") {
			continue
		}
		if err := f.RemoveLabel(t.Number, LabelQuestion); err != nil {
			return t, err
		}
		t.State, t.Reason, t.Updated = core.TicketPlanning, "", d.now()
		return t, nil
	}
	return t, nil
}

// retry moves a blocked ticket back to picked when a trusted login wrote a comment with RetryWord alone on a
// line after the ticket was blocked. wavego's own comments, which may come from the same login and name the
// word, do not count. The next poll plans the issue again with the whole thread; the earlier run and plan are
// forgotten, and a new failure blocks it again with a new comment.
func (d Deps) retry(f core.IssueForge, t core.Ticket) (core.Ticket, error) {
	asked, err := d.retried(f, t)
	if err != nil || !asked {
		return t, err
	}
	if err := f.RemoveLabel(t.Number, LabelBlocked); err != nil {
		return t, err
	}
	t.State, t.Reason, t.Updated = core.TicketPicked, ReasonRetry, d.now()
	t.Run, t.After, t.Plan, t.PR, t.Questions = "", "", "", 0, nil
	t.Stage, t.StartTries = "", 0
	d.emit(core.EventTicketPicked, t)
	return t, nil
}

// retried says whether a trusted login wrote RetryWord alone on a line of a comment after the ticket was
// blocked; wavego's own comments do not count.
func (d Deps) retried(f core.IssueForge, t core.Ticket) (bool, error) {
	since := t.BlockedAt
	if since.IsZero() {
		since = t.Updated // blocked before blocked_at was kept
	}
	iss, err := f.Issue(t.Number)
	if err != nil {
		return false, err
	}
	var trusted []string
	for _, c := range iss.Comments {
		if c.Bot || !c.At.After(since) || strings.HasPrefix(strings.TrimSpace(c.Body), "wavego:") || !HasRetry(c.Body) {
			continue
		}
		if trusted == nil {
			if trusted, err = TrustedFor(f, d.Config, t.Repo); err != nil {
				return false, err
			}
		}
		if IsTrusted(c.Author, trusted) {
			return true, nil
		}
	}
	return false, nil
}

// HasRetry reports whether a comment has RetryWord alone on one of its lines.
func HasRetry(body string) bool {
	for _, line := range strings.Split(body, "\n") {
		if strings.EqualFold(strings.TrimSpace(line), RetryWord) {
			return true
		}
	}
	return false
}

// follow looks at a running ticket's run (F4): finished with a pull request → review; stopped → blocked once
// its triage is done. A run a signal interrupted is resumed instead (v2.13 D4), see resumeSignalled.
func (d Deps) follow(ctx context.Context, f core.IssueForge, t core.Ticket) (core.Ticket, error) {
	if d.RunState == nil {
		return t, nil // not wired: the ticket stays where it is
	}
	info, err := d.RunState(t.Repo, t.Run)
	if err != nil {
		return t, err
	}
	switch info.Status {
	case core.RunFinished:
		if info.PR > 0 {
			return d.toReview(f, t, info), nil
		}
		t.CostUSD = info.CostUSD
		t.Reason = "The run finished without opening a pull request."
		if r := strings.TrimSpace(info.Reason); r != "" {
			t.Reason += " " + r
		}
		return d.enter(f, t, core.TicketBlocked, core.EventTicketBlocked), nil
	case core.RunStopped, core.RunInterrupted, core.RunCancelled:
		t.CostUSD = info.CostUSD
		if info.TriageRunning {
			return t, nil
		}
		if info.Status == core.RunInterrupted && info.StopBy == StopBySignal && d.Resume != nil {
			return d.resumeSignalled(ctx, f, t, info)
		}
		t.Reason = blockedReason(info)
		return d.enter(f, t, core.TicketBlocked, core.EventTicketBlocked), nil
	}
	t.CostUSD = info.CostUSD
	return t, nil
}

// toReview puts a ticket whose run finished with a pull request in review: its number, the cost, the link on a
// Jira ticket, the event, the label and the comment. The link's warning, or "", replaces the ticket's reason.
func (d Deps) toReview(f core.IssueForge, t core.Ticket, info RunInfo) core.Ticket {
	t.CostUSD, t.PR = info.CostUSD, info.PR
	t.Reason = d.linkPR(f, t, info.PRURL)
	return d.enter(f, t, core.TicketReview, core.EventTicketReview)
}

// StopBySignal is the StopBy of a run a signal interrupted (SIGTERM or SIGINT to its supervisor), not wavego
// stop, the page, the chat, the budget or a drain.
const StopBySignal = "signal"

// resumeSignalled resumes a running ticket's run that a signal interrupted (v2.13 D4). Each resume is a try of
// tickets.start_retries, the same count as the start retries of v2.11: the ticket stays running, nothing is
// written on GitHub. A resume that is refused, or a signal after the last try, blocks the ticket with the reason
// and one comment, as a stopped run does.
func (d Deps) resumeSignalled(ctx context.Context, f core.IssueForge, t core.Ticket, info RunInfo) (core.Ticket, error) {
	if d.startExhausted(t) {
		t.Reason = fmt.Sprintf("The run was interrupted by a signal, and tickets.start_retries (%d) is used up. ",
			d.Config.StartRetries) + blockedReason(info)
		return d.enter(f, t, core.TicketBlocked, core.EventTicketBlocked), nil
	}
	if err := d.Resume(ctx, t.Repo, t.Run); err != nil {
		t.Reason = "The run was interrupted by a signal, and its resume was refused: " + oneLine(err.Error()) +
			" Next step: read the run's report (wave_report) and resume the run or start it again."
		return d.enter(f, t, core.TicketBlocked, core.EventTicketBlocked), nil
	}
	t.StartTries++
	t.Reason = fmt.Sprintf("The run was interrupted by a signal and resumed (try %d of %d).", t.StartTries, d.Config.StartRetries)
	t.Updated = d.now()
	return t, nil
}

// blockedReason is the cause and the next step of a stopped run: the triage's, else the run's own reason.
func blockedReason(info RunInfo) string {
	cause := oneLine(info.Cause)
	if cause == "" {
		cause = oneLine(info.Reason)
	}
	if cause == "" {
		cause = "The run is " + info.Status + "."
	}
	next := oneLine(info.Next)
	if next == "" {
		next = "read the run's report (wave_report) and resume the run or start it again."
	}
	return "Cause: " + cause + " Next step: " + next
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// review lands a review ticket's pull request when merge_label still counts and the guard passes (F5, L4).
func (d Deps) review(ctx context.Context, f core.IssueForge, t core.Ticket) (core.Ticket, error) {
	if !t.Merge {
		// merge_label was taken off: a land that failed, or a guard that said no, may be asked for again. A
		// warning about the pull request's link stays.
		if strings.HasPrefix(t.Reason, reasonLandFailed) || strings.HasPrefix(t.Reason, reasonGuard) {
			t.Reason = ""
		}
		return t, nil
	}
	if strings.HasPrefix(t.Reason, reasonLandFailed) || t.PR <= 0 {
		return t, nil
	}
	if d.Guard == nil || d.Land == nil {
		return t, nil // not wired: the ticket stays where it is
	}
	trusted, err := TrustedFor(f, d.Config, t.Repo)
	if err != nil {
		return t, err
	}
	if _, ok, err := checkLabel(f, t.Number, t.Ref(), d.Config.MergeLabel, trusted); err != nil || !ok {
		return t, err // removed, or put there by someone else: the pull request waits for the owner
	}
	ok, why, err := d.Guard(f, t.PR, d.Config.MaxLines, d.Config.Sensitive)
	if err != nil {
		return t, err
	}
	if !ok {
		if t.Reason == reasonGuard+why {
			return t, nil
		}
		if err := f.CommentIssue(t.Number, fmt.Sprintf(CommentGuard, t.PR, why)+footer(t)); err != nil {
			return t, err
		}
		t.Reason = reasonGuard + why
		return t, nil
	}
	run, err := d.Land(ctx, t.Repo, t.PR)
	if err == nil && run == "" {
		err = errors.New("the land started but gave no run id; wave_status shows the repository's land")
	}
	if err != nil {
		t.Reason = reasonLandFailed + oneLine(err.Error())
		_ = f.CommentIssue(t.Number, fmt.Sprintf(CommentLandFailed, t.PR, oneLine(err.Error()), d.Config.MergeLabel)+footer(t))
		return t, nil
	}
	t.Run, t.Reason = run, ""
	return d.enter(f, t, core.TicketMerging, core.EventTicketMerging), nil
}

// merging follows a merging ticket's land (F6): merged → merged; ended without a merge → review with the
// land's reason.
func (d Deps) merging(f core.IssueForge, t core.Ticket) (core.Ticket, error) {
	if d.RunState == nil {
		return t, nil // not wired: the ticket stays where it is
	}
	info, err := d.RunState(t.Repo, t.Run)
	if err != nil {
		return t, err
	}
	switch info.Status {
	case core.RunWaiting, core.RunRunning, core.RunDraining:
		return t, nil
	}
	if info.Merged {
		t.Reason = d.closeDone(f, t)
		return d.enter(f, t, core.TicketMerged, core.EventTicketMerged), nil
	}
	why := oneLine(info.Reason)
	if why == "" {
		why = "the land is " + info.Status
	}
	t.Reason = reasonLandFailed + why
	return d.enter(f, t, core.TicketReview, core.EventTicketReview), nil
}

// linkPR links the pull request on a Jira ticket entering review (v2.15 J3), through core.PRLinker. It returns
// the ticket's Reason: "", or a warning when the link failed; a failure never blocks the ticket. A GitHub
// ticket, or a forge without PRLinker, links nothing.
func (d Deps) linkPR(f core.IssueForge, t core.Ticket, url string) string {
	if !isJira(t) {
		return ""
	}
	l, ok := f.(core.PRLinker)
	if !ok {
		return ""
	}
	var err error
	if url == "" {
		err = errors.New("the run gave no address of the pull request")
	} else {
		err = l.LinkPR(t.Number, url, fmt.Sprintf("Pull request #%d: %s", t.PR, t.Title))
	}
	if err == nil {
		return ""
	}
	why := oneLine(err.Error())
	fmt.Fprintf(logOut, "wavego: %s: linking pull request #%d on %s failed: %s\n", filepath.Base(t.Repo), t.PR, t.Ref(), why)
	return reasonNotLinked + why
}

// closeDone moves a Jira ticket entering merged on, through core.TicketCloser and tickets.jira_done (v2.15 J1,
// J5). It returns the ticket's Reason: the status it moved to, "" when jira_done is off, or a warning when the
// transition failed; a failure never blocks the ticket. A GitHub ticket is closed by its pull request.
func (d Deps) closeDone(f core.IssueForge, t core.Ticket) string {
	if !isJira(t) || d.Config.JiraDone == config.JiraDoneOff {
		return ""
	}
	c, ok := f.(core.TicketCloser)
	if !ok {
		return ""
	}
	status, err := c.CloseDone(t.Number)
	if err == nil && strings.TrimSpace(status) == "" {
		err = errors.New("Jira gave no status")
	}
	if err != nil {
		why := oneLine(err.Error())
		fmt.Fprintf(logOut, "wavego: %s: moving %s on failed: %s\n", filepath.Base(t.Repo), t.Ref(), why)
		return reasonNotMoved + why
	}
	return reasonMoved + strings.TrimSpace(status)
}
