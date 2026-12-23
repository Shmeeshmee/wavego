package e2e

// The end-to-end tests of v2.31 (a resume from an answer starts in the right repository and never fails
// silently), with the real binary and fakeclaude: the page is served from outside the repository.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// serveOutside starts `wavego serve` with a working folder outside any repository.
func serveOutside(t *testing.T, h *Harness) string {
	t.Helper()
	out := *h
	out.Repo = filepath.Join(h.Root, "outside")
	if err := os.MkdirAll(out.Repo, 0o755); err != nil {
		t.Fatal(err)
	}
	return out.Serve()
}

// answerOnPage posts text as the page's box of question id does.
func answerOnPage(t *testing.T, base, id, text string) (int, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"text": text, "verdict": "answer"})
	return postPage(t, base+"/api/questions/"+id+"/answer", token(t, base), string(body))
}

// stoppedRun runs the plan until 1.2 stops, then scripts 1.2 to finish and record its prompt.
func stoppedRun(t *testing.T, h *Harness) (run string) {
	t.Helper()
	noTriage(h)
	keepTranscripts(h)
	h.Script("1.2", stoppedPkg("1.2"))
	mustRun(t, h, 1, "run", Plan, "--all")
	st, _ := state(t, h)
	if st.Status != core.RunStopped {
		t.Fatalf("run %s (%s), want stopped\n%s", st.Status, st.Reason, dump(t, h))
	}
	rest := append([]Step{{"record_prompt": "1.2.prompt.md"}}, donePkg("1.2")...)
	h.Script("1.2", rest)
	h.Script("1.2.resume", rest)
	return st.ID
}

// assertNoted checks the resumed session of 1.2 got the note.
func assertNoted(t *testing.T, h *Harness, note string) {
	t.Helper()
	prompt, _ := os.ReadFile(filepath.Join(h.FakeDir, "1.2.prompt.md"))
	brief, _ := os.ReadFile(filepath.Join(onlyRun(t, h), "packages", "1.2", "brief.md"))
	if all := string(prompt) + string(brief); !strings.Contains(all, note) || !strings.Contains(all, "A note from the owner") {
		t.Errorf("the resumed 1.2 was not given the note:\nprompt:\n%s\nbrief:\n%s", prompt, brief)
	}
}

// TestE2EV231AnswerOnPageServedOutside: a stopped run answered on a page served from outside the repository
// resumes, its sessions get the note, and the question leaves the list (SPEC S1, S2).
func TestE2EV231AnswerOnPageServedOutside(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	run := stoppedRun(t, h)
	base := serveOutside(t, h)
	const note = "Commit fake/1.2.txt whole; the half is not wanted."
	if code, out := answerOnPage(t, base, "s:"+run, note); code != http.StatusOK || !strings.Contains(out, "resumes with this note") {
		t.Fatalf("the answer: %d %s", code, out)
	}
	waitFor(t, h, "the resumed run to finish", finishedRuns(2))
	assertFinished(t, h)
	assertNoted(t, h, note)
	assertNotListed(t, h, "s:"+run)
}

// TestE2EV231RefusedThenSentAgain: a resume that is refused (the feature branch is gone) says why on the page
// and leaves the question open; once the cause is away, the same answer resumes the run (SPEC S2).
func TestE2EV231RefusedThenSentAgain(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	run := stoppedRun(t, h)
	base := serveOutside(t, h)
	const note = "Take the whole file."
	h.Git("branch", "-m", Feature, "elsewhere")
	code, out := answerOnPage(t, base, "s:"+run, note)
	if code != http.StatusBadRequest || !strings.Contains(out, "the feature branch "+Feature+" of run "+run+" no longer exists") {
		t.Fatalf("the refused answer: %d %s", code, out)
	}
	assertListed(t, h, "s:"+run)
	if b, _ := os.ReadFile(filepath.Join(onlyRun(t, h), "answers.jsonl")); !strings.Contains(string(b), note) {
		t.Errorf("the refused text was not kept:\n%s", b)
	}

	h.Git("branch", "-m", "elsewhere", Feature)
	if code, out := answerOnPage(t, base, "s:"+run, note); code != http.StatusOK {
		t.Fatalf("the second try: %d %s", code, out)
	}
	waitFor(t, h, "the resumed run to finish", finishedRuns(2))
	assertFinished(t, h)
	assertNoted(t, h, note)
	assertNotListed(t, h, "s:"+run)
}
