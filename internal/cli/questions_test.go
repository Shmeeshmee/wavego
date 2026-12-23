package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/questions"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// inboxWorld is a home with a stopped run whose package 1.1 asked, and a fake Exec.
type inboxWorld struct {
	home  string
	run   string
	dir   string
	execs [][]string
	// dirs are the repositories the execs were given; refuse, when set, is what every exec fails with.
	dirs   []string
	refuse string
}

func newInboxWorld(t *testing.T) *inboxWorld {
	t.Helper()
	w := &inboxWorld{home: t.TempDir()}
	t.Setenv("WAVEGO_HOME", w.home)
	t.Setenv("WAVEGO_CONFIG", filepath.Join(w.home, "config.toml"))
	st, err := store.OpenWith(w.home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	r, err := st.CreateRun(core.RunMeta{Repo: "/r/app", PlanDir: "docs/x", Prefix: "x", Feature: "feat/x"})
	if err != nil {
		t.Fatal(err)
	}
	w.run, w.dir = r.ID(), r.Dir()
	emit := func(typ string, batch int, pkg core.PackageID, data any) {
		e := core.NewEvent(typ, data)
		e.Batch, e.Pkg = batch, pkg
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	emit(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: "app", Repo: "/r/app", Prefix: "x",
		Batches: [][]core.PackageID{{"1.1"}}})
	emit(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: []core.PackageID{"1.1"}})
	emit(core.EvPkgQueued, 1, "1.1", nil)
	emit(core.EvPkgAdmitted, 1, "1.1", nil)
	emit(core.EvPkgQuestion, 1, "1.1", core.PkgQuestionData{Questions: []string{"1. Keep the old flag?"}, Default: "keep it", Session: "s"})
	emit(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunStopped, Reason: "waiting on a question"})
	st.Close()

	old := questionsEnv
	questionsEnv = func(cmd *cobra.Command) (questions.Env, func(), error) {
		st, err := store.OpenWith(w.home, store.Options{NoSync: true})
		if err != nil {
			return questions.Env{}, nil, err
		}
		cfg := config.Default()
		e := questions.NewEnv(cfg, st, "/bin/wavego")
		e.Exec = func(ctx context.Context, args ...string) error {
			w.execs, w.dirs = append(w.execs, args), append(w.dirs, questions.RunRepo(ctx))
			if w.refuse != "" {
				return errors.New(w.refuse)
			}
			return nil
		}
		return e, func() { st.Close() }, nil
	}
	t.Cleanup(func() { questionsEnv = old })
	return w
}

// inboxRun runs wavego with args and stdin in the world's home.
func inboxRun(t *testing.T, stdin string, args ...string) (string, string, int) {
	t.Helper()
	root := NewRoot("test")
	root.SetArgs(Normalize(root, args))
	var o, e bytes.Buffer
	root.SetOut(&o)
	root.SetErr(&e)
	root.SetIn(strings.NewReader(stdin))
	root.SilenceErrors, root.SilenceUsage = true, true
	err := root.ExecuteContext(context.Background())
	if err != nil {
		e.WriteString(err.Error())
	}
	return o.String(), e.String(), core.ExitCode(err)
}

// TestQuestionsCommandsRegistered: answer takes an id and refuses --confirm with --overrule.
func TestQuestionsCommandsRegistered(t *testing.T) {
	if _, errOut, code := run(t, "answer"); code != core.ExitUsage || !strings.Contains(errOut, "at least 1") {
		t.Fatalf("answer with no id: %d %q", code, errOut)
	}
	if _, errOut, code := run(t, "answer", "d:r:1.1:1", "--confirm", "--overrule"); code == 0 ||
		!strings.Contains(errOut, "confirm") {
		t.Fatalf("--confirm with --overrule: %d %q", code, errOut)
	}
}

// TestQuestionsListsAndAnswers: questions lists in groups and as JSON; answer - reads stdin, records and
// resumes the run; the question then leaves the list and --all shows it closed.
func TestQuestionsListsAndAnswers(t *testing.T) {
	w := newInboxWorld(t)
	pid, sid := questions.PackageID(w.run, "1.1"), questions.StoppedID(w.run)

	out, errOut, code := inboxRun(t, "", "questions")
	if code != 0 || !strings.Contains(out, "Waiting on you (2)") || !strings.Contains(out, pid) ||
		!strings.Contains(out, "1. Keep the old flag?") || !strings.Contains(out, "default: keep it") ||
		!strings.Contains(out, sid) || strings.Contains(out, "To review") {
		t.Fatalf("questions: %d %q %q", code, out, errOut)
	}
	out, _, code = inboxRun(t, "", "questions", "--json")
	var got []questions.Listed
	if code != 0 || json.Unmarshal([]byte(out), &got) != nil || len(got) != 2 || !slices.Contains([]string{got[0].ID, got[1].ID}, sid) ||
		!slices.Contains([]string{got[0].ID, got[1].ID}, pid) || got[0].Kind == got[1].Kind {
		t.Fatalf("questions --json: %d %q", code, out)
	}

	out, errOut, code = inboxRun(t, "drop it\nand rename\n", "answer", pid, "-")
	if code != 0 || strings.TrimSpace(out) != "recorded; the run resumes with it" {
		t.Fatalf("answer -: %d %q %q", code, out, errOut)
	}
	if b, _ := os.ReadFile(questions.AnswerPath(w.dir, "1.1")); string(b) != "drop it\nand rename\n" {
		t.Fatalf("answer file %q", b)
	}
	if len(w.execs) != 1 || !slices.Equal(w.execs[0], []string{"resume", w.run, "--detach"}) {
		t.Fatalf("execs %v", w.execs)
	}
	recs, _ := questions.ReadAnswers(w.dir)
	if len(recs) != 1 || recs[0].By != core.AnsweredByCLI {
		t.Fatalf("records %+v", recs)
	}
	out, _, _ = inboxRun(t, "", "questions")
	if strings.Contains(out, pid) {
		t.Fatalf("answered question still listed: %q", out)
	}
	out, _, _ = inboxRun(t, "", "questions", "--all")
	if !strings.Contains(out, pid+"  package app "+w.run+" 1.1") || !strings.Contains(out, "(closed)") {
		t.Fatalf("questions --all: %q", out)
	}
}

// TestAnswerRefusesOnTheCommandLine: a refusal is an error with Q4's words; --confirm with a text is a
// usage error; nothing starts.
func TestAnswerRefusesOnTheCommandLine(t *testing.T) {
	w := newInboxWorld(t)
	if _, errOut, code := inboxRun(t, "", "answer", "p:"+w.run+":9.9", "x"); code == 0 || !strings.Contains(errOut, "no package 9.9") {
		t.Fatalf("unknown package: %d %q", code, errOut)
	}
	if _, errOut, code := inboxRun(t, "", "answer", "p:"+w.run+":1.1"); code == 0 || !strings.Contains(errOut, "needs a text") {
		t.Fatalf("no text: %d %q", code, errOut)
	}
	if _, errOut, code := inboxRun(t, "", "answer", "d:"+w.run+":1.1:1", "--confirm", "fine"); code != core.ExitUsage ||
		!strings.Contains(errOut, "--confirm takes no text") {
		t.Fatalf("confirm with text: %d %q", code, errOut)
	}
	if _, errOut, code := inboxRun(t, "", "answer", "p:"+w.run+":1.1", "--overrule", "x"); code == 0 ||
		!strings.Contains(errOut, "for defaults") {
		t.Fatalf("overrule a package: %d %q", code, errOut)
	}
	if len(w.execs) != 0 {
		t.Fatalf("execs %v", w.execs)
	}
}
