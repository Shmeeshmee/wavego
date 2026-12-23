package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	bg "github.com/Shmeeshmee/wavego/internal/detach"
)

// TestResumeByIDFromAnyFolder (v2.31 SPEC S2): `wavego resume <run-id>` started outside a repository, or inside
// another one, resumes the run in its own repository and leaves the working folder as it was; without a run id
// the repository is still the working folder's.
func TestResumeByIDFromAnyFolder(t *testing.T) {
	gitAway(t)
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	t.Setenv("WAVEGO_CONFIG", filepath.Join(home, "config.toml"))
	repo, other := doctorRepoDir(t, "feat/x"), doctorRepoDir(t, "feat/x")
	for name, from := range map[string]string{"outside a repository": t.TempDir(), "in another repository": other} {
		t.Run(name, func(t *testing.T) {
			got := fakeDetach(t, bg.HowUnit, "", nil)
			prefix := strings.ReplaceAll(name[:2], " ", "")
			_, id := seedRunCheckout(t, home, repo, prefix, core.RunStopped, false)
			t.Chdir(from)
			before, _ := os.Getwd()
			out, errOut, code := inboxRun(t, "", "resume", id, "--detach", "--note", "go on")
			if code != 0 || !strings.Contains(out, "run "+id+" started in the background") {
				t.Fatalf("exit %d\n%s%s", code, out, errOut)
			}
			if len(*got) != 1 || !sameDir(t, (*got)[0].Dir, repo) {
				t.Fatalf("the supervisor was started as %+v, want in %s", *got, repo)
			}
			if after, _ := os.Getwd(); after != before {
				t.Errorf("the working folder is %s now, was %s", after, before)
			}
		})
	}
	t.Chdir(t.TempDir())
	for _, args := range [][]string{{"resume", "--detach"}, {"resume", "docs/x", "--detach"}} {
		if _, errOut, code := inboxRun(t, "", args...); code != core.ExitUsage || !strings.Contains(errOut, "not inside a git work tree") {
			t.Errorf("%v outside a repository: exit %d %s", args, code, errOut)
		}
	}
}

func sameDir(t *testing.T, a, b string) bool {
	t.Helper()
	x, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	y, err := os.Stat(b)
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(x, y)
}

// TestAnswerShowsTheResumesRefusal: the command line prints why the resume was refused and exits with an error;
// the question stays listed, and answering again works.
func TestAnswerShowsTheResumesRefusal(t *testing.T) {
	w := newInboxWorld(t)
	w.refuse = "wavego: the feature branch feat/x no longer exists"
	sid := "s:" + w.run
	if out, errOut, code := inboxRun(t, "", "answer", sid, "go on"); code == 0 || !strings.Contains(errOut, w.refuse) {
		t.Fatalf("refused: exit %d %q %q", code, out, errOut)
	}
	if out, _, _ := inboxRun(t, "", "questions"); !strings.Contains(out, sid) {
		t.Fatalf("the question is not listed after the refusal:\n%s", out)
	}
	w.refuse = ""
	if out, errOut, code := inboxRun(t, "", "answer", sid, "go on"); code != 0 {
		t.Fatalf("again: exit %d %q %q", code, out, errOut)
	}
	if out, _, _ := inboxRun(t, "", "questions"); strings.Contains(out, sid) {
		t.Fatalf("still listed after the second try:\n%s", out)
	}
	if len(w.dirs) != 2 || w.dirs[0] != "/r/app" || w.dirs[1] != "/r/app" {
		t.Errorf("resumed in %v, want the run's repository", w.dirs)
	}
}
