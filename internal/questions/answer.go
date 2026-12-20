package questions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// Answer answers one question (verdict answer, confirm or overrule) and says what it did.
//
// A flow question (v2.14 SPEC F4) takes every verdict: overrule, or the text "skip", skips the plan; confirm
// (the default, retry) or any other answer queues its land again.
//
// It refuses an unknown or closed id, empty text where text is needed, a verdict that does not fit the kind,
// and a ticket whose state is no longer question (SPEC Q4). Every answer is appended to the run's
// answers.jsonl, or to the ticket's own answers file.
func Answer(ctx context.Context, e Env, r core.AnswerRequest) (core.AnswerResult, error) {
	ref, ok := parseID(r.ID)
	if !ok {
		return core.AnswerResult{}, fmt.Errorf("refused: %q is not a question id (p:<run>:<pkg>, t:<project>:<issue>, "+
			"d:<run>:<pkg>:<n>, s:<run> or f:<flow>:<plan>); `wavego questions` lists them", r.ID)
	}
	id := strings.TrimSpace(r.ID)
	verdict := strings.TrimSpace(r.Verdict)
	if verdict == "" {
		verdict = core.AnswerVerdict
	}
	text := strings.TrimSpace(r.Text)
	switch verdict {
	case core.AnswerVerdict, core.ConfirmVerdict, core.OverruleVerdict:
	default:
		return core.AnswerResult{}, fmt.Errorf("refused: verdict %q: use answer, confirm or overrule", r.Verdict)
	}
	if ref.kind == core.QuestionDefault {
		if verdict == core.AnswerVerdict {
			return core.AnswerResult{}, fmt.Errorf("refused: %s is a default: confirm it, or overrule it with your text", id)
		}
	} else if ref.kind != core.QuestionFlow && verdict != core.AnswerVerdict {
		return core.AnswerResult{}, fmt.Errorf("refused: %s is a %s question: answer it with your text; confirm and "+
			"overrule are for defaults", id, ref.kind)
	}
	if text == "" && verdict != core.ConfirmVerdict && !(ref.kind == core.QuestionFlow && verdict == core.OverruleVerdict) {
		return core.AnswerResult{}, fmt.Errorf("refused: %s needs a text", id)
	}
	rec := Record{Time: e.now(), ID: id, Kind: string(ref.kind), By: r.By, Verdict: verdict, Text: text}
	if verdict == core.ConfirmVerdict {
		rec.Text = ""
	}
	switch ref.kind {
	case core.QuestionTicket:
		return e.answerTicket(ctx, ref, rec)
	case core.QuestionFlow:
		return e.answerFlow(ctx, ref, rec)
	}
	if e.Store == nil {
		return core.AnswerResult{}, errors.New("questions: no run store")
	}
	run, err := e.Store.OpenRun(ref.run)
	if err != nil {
		return core.AnswerResult{}, fmt.Errorf("refused: %s: no run %s", id, ref.run)
	}
	st, err := run.State()
	if err != nil {
		return core.AnswerResult{}, err
	}
	rec.Run, rec.Pkg = ref.run, string(ref.pkg)
	switch ref.kind {
	case core.QuestionPackage:
		return e.answerPackage(ctx, run, st, ref, rec)
	case core.QuestionStopped:
		return e.answerStopped(ctx, run, st, rec)
	default:
		return e.answerDefault(run, st, ref, rec)
	}
}

func closedErr(id, why string) error { return fmt.Errorf("refused: %s is closed: %s", id, why) }

// answerPackage writes the answer file; a live supervisor picks it up, else the run is resumed detached.
func (e Env) answerPackage(ctx context.Context, run core.Run, st core.RunState, ref ref, rec Record) (core.AnswerResult, error) {
	p := st.Pkg(ref.pkg)
	if p == nil {
		return core.AnswerResult{}, fmt.Errorf("refused: %s: run %s has no package %s", rec.ID, ref.run, ref.pkg)
	}
	if p.Status != core.PkgQuestion || p.Question == nil {
		return core.AnswerResult{}, closedErr(rec.ID, "package "+string(ref.pkg)+" is "+p.Status+", not waiting on an answer")
	}
	rec.Question, rec.Asked = strings.Join(p.Question.Questions, "\n"), p.EndedAt
	// A second answer before the supervisor picks it up replaces the first (SPEC Q3).
	if err := writeAtomic(AnswerPath(run.Dir(), string(ref.pkg)), []byte(rec.Text+"\n")); err != nil {
		return core.AnswerResult{}, fmt.Errorf("questions: write the answer of %s: %w", rec.ID, err)
	}
	if err := appendRecord(runAnswers(run), rec); err != nil {
		return core.AnswerResult{}, err
	}
	res := core.AnswerResult{ID: rec.ID}
	if supervised(run, st) {
		res.Did = "recorded; the run's supervisor continues package " + string(ref.pkg) + " with it"
		return res, nil
	}
	res.Did = "recorded; the run resumes with it"
	if err := e.exec(ctx, "resume", ref.run, "--detach"); err != nil {
		res.Did = "recorded, but the run did not resume: " + err.Error() + "; `wavego resume " + ref.run + "` continues it with the answer"
		return res, fmt.Errorf("%s", res.Did)
	}
	return res, nil
}

// answerStopped records the note and resumes the run detached with it (SPEC Q5).
func (e Env) answerStopped(ctx context.Context, run core.Run, st core.RunState, rec Record) (core.AnswerResult, error) {
	if !stoppedOpen(st) {
		why := "run " + rec.Run + " is " + st.Status
		if st.StopBy == "budget" {
			why = "run " + rec.Run + " stopped at its budget"
		}
		return core.AnswerResult{}, closedErr(rec.ID, why)
	}
	asked := runEnded(run)
	recs, err := ReadAnswers(run.Dir())
	if err != nil {
		return core.AnswerResult{}, err
	}
	if answeredSince(lastByID(recs), rec.ID, asked) {
		return core.AnswerResult{}, closedErr(rec.ID, "it was answered and the run is resuming")
	}
	rec.Question, rec.Asked = stoppedText(st), asked
	if err := appendRecord(runAnswers(run), rec); err != nil {
		return core.AnswerResult{}, err
	}
	res := core.AnswerResult{ID: rec.ID, Did: "recorded; the run resumes with this note"}
	if err := e.exec(ctx, "resume", rec.Run, "--detach", "--note", rec.Text); err != nil {
		res.Did = "recorded, but the run did not resume: " + err.Error()
		return res, fmt.Errorf("%s", res.Did)
	}
	return res, nil
}

// answerDefault confirms or overrules one item under QUESTIONS FOR A PERSON (SPEC Q6).
func (e Env) answerDefault(run core.Run, st core.RunState, ref ref, rec Record) (core.AnswerResult, error) {
	known := core.IntegrationBatch(ref.pkg) > 0 && core.IntegrationBatch(ref.pkg) <= len(st.Batches)
	if !known {
		known = st.Pkg(ref.pkg) != nil
	}
	path := reportPath(run.Dir(), ref.pkg)
	body, err := os.ReadFile(path)
	if !known || err != nil {
		return core.AnswerResult{}, fmt.Errorf("refused: %s: run %s has no report of %s", rec.ID, ref.run, ref.pkg)
	}
	items := defaults(string(body))
	if ref.n > len(items) {
		return core.AnswerResult{}, fmt.Errorf("refused: %s: the report of %s has %d item(s) under QUESTIONS FOR A PERSON",
			rec.ID, ref.pkg, len(items))
	}
	recs, err := ReadAnswers(run.Dir())
	if err != nil {
		return core.AnswerResult{}, err
	}
	if r, ok := lastByID(recs)[rec.ID]; ok {
		return core.AnswerResult{}, closedErr(rec.ID, "it was "+r.Verdict+"ed")
	}
	rec.Question = items[ref.n-1]
	if fi, err := os.Stat(path); err == nil {
		rec.Asked = fi.ModTime()
	}
	if err := appendRecord(runAnswers(run), rec); err != nil {
		return core.AnswerResult{}, err
	}
	did := "confirmed: " + rec.Question
	if rec.Verdict == core.OverruleVerdict {
		did = "overruled: " + rec.Question + "; recorded for the run report"
	}
	return core.AnswerResult{ID: rec.ID, Did: did}, nil
}

// answerTicket comments on the issue, records the answer and starts a ticket poll of the repository.
func (e Env) answerTicket(ctx context.Context, ref ref, rec Record) (core.AnswerResult, error) {
	if e.Tickets == nil {
		return core.AnswerResult{}, errors.New("questions: no tickets store")
	}
	repo, t, found := "", core.Ticket{}, false
	for _, r := range e.ticketRepos() {
		project, err := projectName(e.Store, r)
		if err != nil {
			return core.AnswerResult{}, err
		}
		if project != ref.project {
			continue
		}
		ts, err := e.Tickets(r)
		if err != nil {
			return core.AnswerResult{}, fmt.Errorf("the tickets of %s: %w", r, err)
		}
		for _, x := range ts {
			if x.Number == ref.n {
				repo, t, found = r, x, true
			}
		}
	}
	if !found {
		return core.AnswerResult{}, fmt.Errorf("refused: %s: project %s has no ticket #%d in tickets.repos", rec.ID, ref.project, ref.n)
	}
	if t.State != core.TicketQuestion {
		return core.AnswerResult{}, closedErr(rec.ID, "ticket #"+strconv.Itoa(ref.n)+" is "+string(t.State)+" now, no longer question")
	}
	var comment func(n int, body string) error
	if e.Cfg.Tickets.JiraProject(repo) != "" {
		// A Jira ticket's number is the Jira issue's id: the answer goes on the Jira issue, never on GitHub.
		if e.JiraForge == nil {
			return core.AnswerResult{}, errors.New("questions: Jira is not available here")
		}
		f, err := e.JiraForge(repo)
		if err != nil {
			return core.AnswerResult{}, err
		}
		comment = f.CommentIssue
	} else {
		if e.Forge == nil {
			return core.AnswerResult{}, errors.New("questions: GitHub is not available here")
		}
		f, err := e.Forge(repo)
		if err != nil {
			return core.AnswerResult{}, err
		}
		comment = func(n int, body string) error { return commentIssue(f, n, body) }
	}
	if err := comment(ref.n, rec.Text); err != nil {
		return core.AnswerResult{}, fmt.Errorf("comment on issue %s of %s: %w; nothing was recorded", t.Ref(), repo, err)
	}
	rec.Issue, rec.Question, rec.Asked = ref.n, strings.Join(t.Questions, "\n"), t.AskedAt
	if err := appendRecord(ticketAnswersPath(e.Cfg.Home, ref.project, ref.n), rec); err != nil {
		return core.AnswerResult{}, err
	}
	res := core.AnswerResult{ID: rec.ID, Did: "commented on issue " + t.Ref() + "; a ticket poll of the repository started"}
	if err := e.exec(ctx, "tickets", "poll", "--repo", repo); err != nil {
		res.Did = "commented on issue " + t.Ref() + ", but the ticket poll did not start: " + err.Error() +
			"; the next poll reads the answer"
		return res, fmt.Errorf("%s", res.Did)
	}
	return res, nil
}

// commentIssue posts an issue comment: through CommentIssue when the forge has it (internal/forge's does),
// else through Comment, GitHub's conversation comment.
func commentIssue(f core.Forge, n int, body string) error {
	if c, ok := f.(interface{ CommentIssue(int, string) error }); ok {
		return c.CommentIssue(n, body)
	}
	return f.Comment(n, body)
}

func (e Env) exec(ctx context.Context, args ...string) error {
	if e.Exec == nil {
		return errors.New("no way to start wavego here")
	}
	return e.Exec(ctx, args...)
}

func runAnswers(run core.Run) string { return filepath.Join(run.Dir(), AnswersFile) }

// runEnded is the time of the run's last run.finished; zero when it has none.
func runEnded(run core.Run) time.Time {
	events, err := run.Events()
	if err != nil {
		return time.Time{}
	}
	var at time.Time
	for _, ev := range events {
		if ev.Type == core.EvRunFinished {
			at = ev.Time
		}
	}
	return at
}
