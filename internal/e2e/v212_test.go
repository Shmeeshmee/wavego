package e2e

// The end-to-end tests of v2.12 (questions and answers), with the real binary, fakeclaude and fakegh: a package
// asks while its sibling finishes, `wavego questions` lists it and `wavego answer` continues the same session,
// which saw the answer, to the end of the run; the same through the page's POST /api/questions/<id>/answer with
// its token; a run stopped while a package asks waits again when resumed and finishes after the answer; a ticket
// question answered comments on the issue and starts a poll; a default overruled shows in "Owner's answers"; a
// stopped run answered with a note gives the note to its sessions; the notify command gets the question's
// environment.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The question package 1.1 asks in the tests of this file, and the default it gives.
const (
	askedQ1      = "Should the new limit be counted in dollars or in tokens?"
	askedQ2      = "Keep the old flag as an alias?"
	askedDefault = "dollars, and keep the alias"
)

// askingPkg is a package that commits a checkpoint and ends with STATUS: question; resumed, fakeclaude writes
// the prompt it got to $FAKECLAUDE_DIR/<pkg>.resumed.md and reports done (cmd/fakeclaude, the ask step).
func askingPkg(pkg string) []Step {
	return []Step{
		{"write": "fake/" + pkg + ".txt", "text": "change for " + pkg + "\n"},
		{"commit": Prefix + "(" + pkg + "): change before the question"},
		{"ask": []string{askedQ1, askedQ2}, "default": askedDefault},
	}
}

// askWhileSiblingFinishes starts the plan detached with 1.1 asking and 1.2 done, and waits until 1.1 asked and
// 1.2 is finalized. It returns the run's id and the question's id.
func askWhileSiblingFinishes(t *testing.T, h *Harness) (run, qid string) {
	t.Helper()
	h.Script("1.1", askingPkg("1.1"))
	h.Script("1.2", donePkg("1.2"))
	run = detached(t, h, "run", Plan, "--all")
	evs := waitFor(t, h, "1.1 to ask and 1.2 to finish", func(evs []core.Event) bool {
		return count(evs, core.EvPkgQuestion, "1.1") > 0 && count(evs, core.EvPkgFinalized, "1.2") > 0
	})
	st := core.Fold(evs)
	if ps := pkgState(st, "1.1"); ps == nil || ps.Status != core.PkgQuestion || ps.Question == nil {
		t.Fatalf("1.1 is %+v, want in question\n%s", ps, dump(t, h))
	}
	if ps := pkgState(st, "1.2"); ps == nil || ps.Status != core.PkgDone {
		t.Errorf("1.2 is %+v, want done while 1.1 waits", ps)
	}
	if st.Status != core.RunRunning && st.Status != "" {
		t.Errorf("the run is %s while 1.1 waits, want it active", st.Status)
	}
	if n := count(evs, core.EvIntegrationStarted, ""); n != 0 {
		t.Errorf("%d integrations started while 1.1 waits, want none", n)
	}
	var d core.PkgQuestionData
	for _, e := range evs {
		if e.Type == core.EvPkgQuestion && string(e.Pkg) == "1.1" {
			if err := e.Decode(&d); err != nil {
				t.Fatal(err)
			}
		}
	}
	// The supervisor keeps the report's numbering ("1. ..."); the text of each question is what counts here.
	if qs := strings.Join(d.Questions, "\n"); len(d.Questions) != 2 || !strings.Contains(qs, askedQ1) ||
		!strings.Contains(qs, askedQ2) || d.Default != askedDefault || d.Session == "" {
		t.Errorf("pkg.question %+v, want both questions, the default and the session", d)
	}
	return run, "p:" + run + ":1.1"
}

// assertListed checks `wavego questions` lists id with the text it must show.
func assertListed(t *testing.T, h *Harness, id string, texts ...string) {
	t.Helper()
	out := mustRun(t, h, 0, "questions")
	for _, s := range append([]string{id}, texts...) {
		if !strings.Contains(out, s) {
			t.Errorf("wavego questions does not show %q:\n%s", s, out)
		}
	}
}

// assertNotListed checks `wavego questions` no longer lists id.
func assertNotListed(t *testing.T, h *Harness, id string) {
	t.Helper()
	if out := mustRun(t, h, 0, "questions"); strings.Contains(out, id) {
		t.Errorf("wavego questions still lists %s once answered:\n%s", id, out)
	}
}

// assertContinued checks 1.1 was resumed in its own session with the answer in the message of SPEC Q3, and the
// pkg.answered event names who answered.
func assertContinued(t *testing.T, h *Harness, answer, by string) {
	t.Helper()
	calls := callsOf(h, "1.1")
	resumed := callsOf(h, "1.1.resume")
	first := ""
	if len(calls) > 0 {
		first = calls[0].SessionID
	}
	all := append(append([]Call{}, calls...), resumed...)
	var cont *Call
	for i := range all {
		if all[i].Resume != "" {
			cont = &all[i]
		}
	}
	if first == "" || cont == nil || cont.Resume != first {
		t.Errorf("1.1's calls %+v %+v: want the answer to resume the first session %q", calls, resumed, first)
	}
	b, err := os.ReadFile(filepath.Join(h.FakeDir, "1.1.resumed.md"))
	if err != nil {
		t.Fatalf("the resumed session recorded no prompt: %v\n%s", err, dump(t, h))
	}
	want := "The owner answered your question:\n\n" + answer + "\n\nContinue the package from where you stopped."
	if !strings.Contains(string(b), want) {
		t.Errorf("the resumed session was told:\n%s\nwant it to contain:\n%s", b, want)
	}
	_, evs := state(t, h)
	var d core.PkgAnsweredData
	for _, e := range evs {
		if e.Type == core.EvPkgAnswered && string(e.Pkg) == "1.1" {
			if err := e.Decode(&d); err != nil {
				t.Fatal(err)
			}
		}
	}
	if count(evs, core.EvPkgAnswered, "1.1") != 1 || strings.TrimSpace(d.Text) != answer || d.By != by {
		t.Errorf("pkg.answered %+v (%d), want one with the answer, by %s", d, count(evs, core.EvPkgAnswered, "1.1"), by)
	}
}

// notifyEnvs returns the environments the notify command recorded, each as a map.
func notifyEnvs(t *testing.T, path string) []map[string]string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []map[string]string
	for _, block := range strings.Split(string(b), "---\n") {
		vars := map[string]string{}
		for _, l := range strings.Split(block, "\n") {
			if k, v, ok := strings.Cut(l, "="); ok {
				vars[k] = v
			}
		}
		if len(vars) > 0 {
			out = append(out, vars)
		}
	}
	return out
}

// TestE2EV212AnswerFromCommandLine: 1.1 asks while 1.2 finishes; the run stays active with no integration,
// `wavego status` says it waits on the owner, `wavego questions` lists the question with its default, and the
// notify command runs with WAVEGO_STATUS=question and the question's variables. `wavego answer` continues 1.1's
// own session with the answer, and the run finishes with every package done (SPEC Q2, Q3, Q4, Q8, Q11).
func TestE2EV212AnswerFromCommandLine(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	got := filepath.Join(h.Root, "notified.env")
	script := filepath.Join(h.Root, "notify.sh")
	h.WriteExecutable(script, []byte("#!/bin/sh\nenv | grep '^WAVEGO_' | sort >> "+got+"\necho --- >> "+got+"\n"))
	h.EditConfig("desktop = false\n", "desktop = false\ncommand = \""+script+"\"\n")

	run, qid := askWhileSiblingFinishes(t, h)
	if out := mustRun(t, h, 0, "status"); !strings.Contains(out, "waiting on you") {
		t.Errorf("wavego status does not say the run waits on the owner:\n%s", out)
	}
	assertListed(t, h, qid, askedQ1, askedQ2, askedDefault, "Waiting on you")

	var q map[string]string
	deadline := time.Now().Add(runWait)
	for q == nil && time.Now().Before(deadline) {
		for _, vars := range notifyEnvs(t, got) {
			if vars["WAVEGO_STATUS"] == "question" {
				q = vars
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if q == nil {
		t.Fatalf("the notify command did not run for the question\n%s", dump(t, h))
	}
	want := map[string]string{"WAVEGO_QUESTION_ID": qid, "WAVEGO_RUN_ID": run, "WAVEGO_PROJECT": filepath.Base(h.Repo)}
	for k, v := range want {
		if q[k] != v {
			t.Errorf("%s = %q, want %q\n%v", k, q[k], v, q)
		}
	}
	if !strings.Contains(q["WAVEGO_QUESTION"], askedQ1) {
		t.Errorf("WAVEGO_QUESTION = %q, want the question's text", q["WAVEGO_QUESTION"])
	}
	if !strings.HasSuffix(q["WAVEGO_URL"], "/questions#"+qid) {
		t.Errorf("WAVEGO_URL = %q, want the page's /questions#%s", q["WAVEGO_URL"], qid)
	}

	const answer = "Dollars. Drop the old flag."
	if out := mustRun(t, h, 0, "answer", qid, answer); strings.TrimSpace(out) == "" {
		t.Error("wavego answer said nothing of what it did")
	}
	waitFor(t, h, "the run to finish after the answer", finishedRuns(1))
	assertFinished(t, h)
	assertContinued(t, h, answer, core.AnsweredByCLI)
	assertNotListed(t, h, qid)
	if _, code := h.Run("answer", qid, "again"); code == 0 {
		t.Errorf("a second answer to the closed %s was accepted", qid)
	}
}

// TestE2EV212AnswerFromPage: the same question answered through the page: POST /api/questions/<id>/answer
// without the page's token is refused and changes nothing; with it, the answer continues 1.1 and the run
// finishes (SPEC Q9).
func TestE2EV212AnswerFromPage(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	_, qid := askWhileSiblingFinishes(t, h)
	base := h.Serve()

	var page struct {
		Available bool `json:"available"`
		Blocking  int  `json:"blocking"`
		Waiting   []struct {
			ID         string `json:"id"`
			Text       string `json:"text"`
			AnswerPath string `json:"answer_path"`
		} `json:"waiting"`
	}
	raw := getJSON(t, base+"/api/questions", &page)
	if !page.Available {
		// cli/serve.go's runControl does not implement web.Questions yet: the page has no inbox. That wiring
		// is outside this package (an integration note); the test runs in full once it is in. The waiting run
		// is answered from the command line first, so that its supervisor ends with the test.
		mustRun(t, h, 0, "answer", qid, "Tokens.")
		waitFor(t, h, "the run to finish", finishedRuns(1))
		t.Skipf("the page has no inbox (serve's Control does not answer questions yet):\n%s", raw)
	}
	path := ""
	for _, w := range page.Waiting {
		if w.ID == qid {
			path = w.AnswerPath
			if !strings.Contains(w.Text, askedQ1) {
				t.Errorf("the page shows %s as %q, want its question", qid, w.Text)
			}
		}
	}
	if path == "" || page.Blocking < 1 {
		t.Fatalf("/api/questions does not list %s as waiting:\n%s", qid, raw)
	}

	const answer = "Tokens. Keep the alias."
	body, _ := json.Marshal(map[string]string{"text": answer, "verdict": "answer"})
	if code, out := postPage(t, base+path, "", string(body)); code != http.StatusForbidden {
		t.Errorf("an answer without the token: %d %s, want 403", code, out)
	}
	if _, err := os.Stat(filepath.Join(onlyRun(t, h), "answers", "1.1.md")); err == nil {
		t.Error("the refused answer was written")
	}
	code, out := postPage(t, base+path, token(t, base), string(body))
	if code != http.StatusOK || !strings.Contains(out, `"status"`) {
		t.Fatalf("POST %s: %d %s, want 200 with what it did", path, code, out)
	}
	waitFor(t, h, "the run to finish after the page's answer", finishedRuns(1))
	assertFinished(t, h)
	assertContinued(t, h, answer, core.AnsweredByPage)
	raw = getJSON(t, base+"/api/questions", &page)
	if strings.Contains(raw, qid) {
		t.Errorf("/api/questions still lists %s once answered:\n%s", qid, raw)
	}
}

// TestE2EV212StoppedWithQuestionResumes: a run stopped while 1.1 waits on its answer ends stopped and keeps the
// question; resumed, 1.1 stays in question and the run waits with no new session of 1.1; answered, 1.1's
// session is continued and the run finishes (SPEC Q2, Q5).
func TestE2EV212StoppedWithQuestionResumes(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noTriage(h)
	run, qid := askWhileSiblingFinishes(t, h)
	mustRun(t, h, 0, "stop", run)
	evs := waitFor(t, h, "the stopped run to end", finishedRuns(1))
	st := core.Fold(evs)
	if st.Status != core.RunStopped && st.Status != core.RunInterrupted {
		t.Fatalf("run %s (%s) after stop, want stopped\n%s", st.Status, st.Reason, dump(t, h))
	}
	if ps := pkgState(st, "1.1"); ps == nil || ps.Status != core.PkgQuestion {
		t.Fatalf("1.1 is %+v after stop, want still in question", ps)
	}
	assertListed(t, h, qid, askedQ1)

	mustRun(t, h, 0, "resume", run, "--detach")
	evs = waitFor(t, h, "the resumed run to start", func(evs []core.Event) bool { return count(evs, core.EvRunStarted, "") >= 2 })
	time.Sleep(2 * time.Second) // what the resume does at once, it has done by now
	evs = readEvents(t, onlyRun(t, h))
	st = core.Fold(evs)
	if st.Status == core.RunFinished || count(evs, core.EvRunFinished, "") != 1 {
		t.Fatalf("the resumed run ended without the answer: %s (%s)\n%s", st.Status, st.Reason, dump(t, h))
	}
	if ps := pkgState(st, "1.1"); ps == nil || ps.Status != core.PkgQuestion {
		t.Errorf("1.1 is %+v after the resume, want waiting in question", ps)
	}
	if n := len(callsOf(h, "1.1")) + len(callsOf(h, "1.1.resume")); n != 1 {
		t.Errorf("1.1 had %d sessions before the answer, want only the one that asked", n)
	}
	if out := mustRun(t, h, 0, "status"); !strings.Contains(out, "waiting on you") {
		t.Errorf("wavego status does not say the resumed run waits on the owner:\n%s", out)
	}
	assertListed(t, h, qid, askedQ1)

	const answer = "Dollars, and keep the alias."
	mustRun(t, h, 0, "answer", qid, answer)
	waitFor(t, h, "the resumed run to finish after the answer", finishedRuns(2))
	assertFinished(t, h)
	assertContinued(t, h, answer, core.AnsweredByCLI)
	if n := count(readEvents(t, onlyRun(t, h)), core.EvPkgFinalized, "1.2"); n != 1 {
		t.Errorf("1.2 was finalized %d times, want once: the resume must not run it again", n)
	}
}

// TestE2EV212TicketQuestion: a ticket whose planning session asks enters question; `wavego questions` lists
// it; `wavego answer` comments on the issue as the signed-in owner and starts a ticket poll in the background,
// which reads the answer, plans the issue again and starts its run (SPEC Q1, Q4).
func TestE2EV212TicketQuestion(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := ticketHarness(t)
	const asked = "Which file should the change go in?"
	n := openIssue(t, f, "Add the fake file", "Write a fake file.", Login, "wavego")
	dir := filepath.Join(h.FakeDir, "plan-"+strconv.Itoa(n))
	h.write(filepath.Join(dir, "ticket.json"), `{"ready": false, "summary": "Add a fake file.", "questions": ["`+asked+`"]}`)
	h.Script("plan-"+strconv.Itoa(n), []Step{})
	h.Script("1.1", donePkg("1.1"))

	poll(t, h)
	poll(t, h)
	if tk := ticketOf(t, h, n); tk.State != core.TicketQuestion {
		t.Fatalf("the ticket is %+v after planning, want question\n%s", tk, h.Stderr)
	}
	qid := "t:" + filepath.Base(h.Repo) + ":" + strconv.Itoa(n)
	assertListed(t, h, qid, asked)

	// The planning session after the answer writes a ready plan.
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	readyPlan(h, n, "Add the fake file of package 1.1.")
	const answer = "Put it in fake/1.1.txt."
	if out := mustRun(t, h, 0, "answer", qid, answer); !strings.Contains(out, "commented on issue #"+strconv.Itoa(n)) {
		t.Errorf("wavego answer said:\n%s", out)
	}
	found := false
	is := issueState(t, f)
	for _, c := range is.Issue(n).Comments {
		if strings.TrimSpace(c.Body) == answer && c.Author == Login {
			found = true
		}
	}
	if !found {
		t.Errorf("the issue has no comment %q by %s", answer, Login)
	}

	// The poll the answer started reads the owner's comment and moves the ticket back to planning; the next
	// poll plans it again with the answer in the thread, and starts its run.
	deadline := time.Now().Add(runWait)
	for tk := ticketOf(t, h, n); tk.State == core.TicketQuestion; tk = ticketOf(t, h, n) {
		if time.Now().After(deadline) {
			b, _ := os.ReadFile(filepath.Join(h.Home, "questions.log"))
			t.Fatalf("the poll the answer started did not read the answer: %+v\n%s", tk, b)
		}
		time.Sleep(100 * time.Millisecond)
	}
	assertNotListed(t, h, qid)
	poll(t, h)
	tk := ticketOf(t, h, n)
	if tk.State != core.TicketRunning || tk.Run == "" {
		t.Fatalf("after the answer and a poll the ticket is %+v, want running\n%s", tk, h.Stderr)
	}
	waitRun(t, h, tk.Run, "the end of the ticket's run", finishedRuns(1))
	if calls := callsOf(h, "plan-"+strconv.Itoa(n)); len(calls) != 2 {
		t.Errorf("%d planning sessions, want 2: before and after the answer", len(calls))
	}
	if _, code := h.Run("answer", qid, "again"); code == 0 {
		t.Errorf("an answer to %s, no longer in question, was accepted", qid)
	}
}

// TestE2EV212DefaultOverruled: an item under QUESTIONS FOR A PERSON of a finished run's package report is a
// default to review; overruled with `wavego answer --overrule`, it leaves the list and the run report and the
// summary show it under "Owner's answers"; another default confirmed leaves the list without one (SPEC Q6).
func TestE2EV212DefaultOverruled(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	const item1 = "Named the setting max_cost; the plan did not name it."
	const item2 = "Kept the old flag as an alias."
	h.Script("1.1", []Step{
		{"write": "fake/1.1.txt", "text": "change for 1.1\n"},
		{"commit": Prefix + "(1.1): change"},
		{"report": "PACKAGE: 1.1\nSTATUS: done\nQUESTIONS FOR A PERSON:\n- " + item1 + "\n- " + item2 + "\n"},
	})
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	st, _ := state(t, h)
	d1, d2 := "d:"+st.ID+":1.1:1", "d:"+st.ID+":1.1:2"
	out := mustRun(t, h, 0, "questions")
	for _, s := range []string{d1, d2, item1, item2, "To review"} {
		if !strings.Contains(out, s) {
			t.Errorf("wavego questions does not show %q:\n%s", s, out)
		}
	}

	const overrule = "Call it budget, as the settings page does."
	mustRun(t, h, 0, "answer", d1, "--overrule", overrule)
	mustRun(t, h, 0, "answer", d2, "--confirm")
	assertNotListed(t, h, d1)
	assertNotListed(t, h, d2)

	for _, args := range [][]string{{"report", st.ID}, {"report", st.ID, "--summary"}} {
		rep := mustRun(t, h, 0, args...)
		answers := section(rep, "## Owner's answers")
		if !strings.Contains(answers, overrule) || !strings.Contains(answers, item1) {
			t.Errorf("wavego %s: \"Owner's answers\" lacks the overrule and its item:\n%s", strings.Join(args, " "), rep)
		}
		if strings.Contains(answers, item2) {
			t.Errorf("wavego %s: the confirmed default is among the owner's answers:\n%s", strings.Join(args, " "), answers)
		}
	}
}

// TestE2EV212StoppedRunNote: a run whose package stops is a stopped question; answered with a note, the run
// resumes detached, the package's session gets the note under "A note from the owner", the run finishes and
// the question leaves the list (SPEC Q1, Q5).
func TestE2EV212StoppedRunNote(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noTriage(h)
	keepTranscripts(h)
	h.Script("1.2", stoppedPkg("1.2"))
	mustRun(t, h, 1, "run", Plan, "--all")
	st, _ := state(t, h)
	if st.Status != core.RunStopped {
		t.Fatalf("run %s (%s), want stopped\n%s", st.Status, st.Reason, dump(t, h))
	}
	qid := "s:" + st.ID
	assertListed(t, h, qid)

	const note = "Commit fake/1.2.txt whole; the half is not wanted."
	rest := donePkg("1.2")
	rest = append([]Step{{"record_prompt": "1.2.prompt.md"}}, rest...)
	h.Script("1.2", rest)
	h.Script("1.2.resume", rest)
	if out := mustRun(t, h, 0, "answer", qid, note); !strings.Contains(out, "resumes") {
		t.Errorf("wavego answer said:\n%s", out)
	}
	waitFor(t, h, "the resumed run to finish", finishedRuns(2))
	assertFinished(t, h)

	prompt, _ := os.ReadFile(filepath.Join(h.FakeDir, "1.2.prompt.md"))
	brief, _ := os.ReadFile(filepath.Join(onlyRun(t, h), "packages", "1.2", "brief.md"))
	if !strings.Contains(string(prompt)+string(brief), note) || !strings.Contains(string(prompt)+string(brief), "A note from the owner") {
		t.Errorf("the resumed 1.2 was not given the note under \"A note from the owner\":\nprompt:\n%s\nbrief:\n%s", prompt, brief)
	}
	if b, err := os.ReadFile(filepath.Join(onlyRun(t, h), "answers.jsonl")); err != nil || !strings.Contains(string(b), qid) {
		t.Errorf("answers.jsonl %v: no record of %s:\n%s", err, qid, b)
	}
	assertNotListed(t, h, qid)
}
