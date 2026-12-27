package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// ticketBaseRunner runs git for real and records it; the start of wavego is only recorded.
type ticketBaseRunner struct {
	mu          sync.Mutex // the fetch runs in a goroutine of its own
	git, starts [][]string
	hangFetch   bool // git fetch never returns, whatever its context says
}

func (r *ticketBaseRunner) Run(ctx context.Context, dir, name string, args ...string) (string, string, int, error) {
	if name != "git" {
		r.starts = append(r.starts, args)
		return "started i7-20261201-090000 (detached)\n", "", 0, nil
	}
	r.mu.Lock()
	r.git = append(r.git, args)
	r.mu.Unlock()
	if r.hangFetch && args[0] == "fetch" {
		select {}
	}
	return core.ExecRunner{}.Run(ctx, dir, name, args...)
}

// ticketBaseEnv is a repository with a bare remote and the stored plan issue-7.
type ticketBaseEnv struct {
	t                  *testing.T
	cfg                config.Config
	repo, remote, away string // away is another clone, which moves the remote on
	run                *ticketBaseRunner
	log                *bytes.Buffer
}

func newTicketBaseEnv(t *testing.T, planBase string) *ticketBaseEnv {
	t.Helper()
	dir, home := t.TempDir(), t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	t.Setenv("LC_ALL", "C") // a test reads what git says
	e := &ticketBaseEnv{t: t, cfg: config.Config{Home: home}, repo: filepath.Join(dir, "example-app"),
		remote: filepath.Join(dir, "remote.git"), away: filepath.Join(dir, "away"),
		run: &ticketBaseRunner{}, log: &bytes.Buffer{}}
	e.git(dir, "init", "-q", "-b", "main", e.repo)
	e.commit(e.repo, "first")
	e.git(dir, "clone", "-q", "--bare", e.repo, e.remote)
	e.git(e.repo, "remote", "add", "origin", e.remote)
	e.git(dir, "clone", "-q", e.remote, e.away)

	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	project, err := st.ProjectName(e.repo)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	tsv := "# prefix: i7\n"
	if planBase != "" {
		tsv += "# base: " + planBase + "\n"
	}
	files := map[string][]byte{"RUN.tsv": []byte(tsv + "# batch: 1.1\n1.1\t-\tOne\t\n"),
		"IMPLEMENTATION_PLAN.md": []byte("### 1.1 One\n")}
	if _, probs, err := planstore.Open(home).Put(project, "issue-7", files, nil); err != nil || len(probs) > 0 {
		t.Fatal(probs, err)
	}

	oldRunner, oldLog := ticketRunner, ticketBaseLog
	t.Cleanup(func() { ticketRunner, ticketBaseLog = oldRunner, oldLog })
	ticketRunner, ticketBaseLog = e.run, e.log
	return e
}

func (e *ticketBaseEnv) git(dir string, args ...string) string {
	e.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		e.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (e *ticketBaseEnv) commit(dir, name string) string {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	e.git(dir, "add", name)
	e.git(dir, "commit", "-q", "-m", name)
	return e.git(dir, "rev-parse", "HEAD")
}

// moveRemote puts a commit and a tag on branch of the remote that the repository does not have.
func (e *ticketBaseEnv) moveRemote(branch string) string {
	e.t.Helper()
	e.git(e.away, "checkout", "-q", "-B", branch)
	c := e.commit(e.away, "merged-on-"+branch)
	e.git(e.away, "tag", "tag-"+branch)
	e.git(e.away, "push", "-q", "--tags", "origin", branch)
	return c
}

// start starts the ticket's plan and returns the arguments of wavego.
func (e *ticketBaseEnv) start(after string) []string {
	e.t.Helper()
	id, err := startTicket(context.Background(), e.cfg, e.repo, "issue-7", after)
	if err != nil || id != "i7-20261201-090000" || len(e.run.starts) != 1 {
		e.t.Fatalf("start: %q %v, starts %q", id, err, e.run.starts)
	}
	return e.run.starts[0]
}

func (e *ticketBaseEnv) wantLog(parts ...string) {
	e.t.Helper()
	l := e.log.String()
	if strings.Count(l, "\n") != 1 || !strings.HasPrefix(l, "wavego: example-app: ") {
		e.t.Errorf("want one log line, got %q", l)
	}
	for _, p := range parts {
		if !strings.Contains(l, p) {
			e.t.Errorf("the log %q lacks %q", l, p)
		}
	}
}

// fromArgs is the start with --from commit; "" is the start as it was before v2.36.
func fromArgs(commit string) []string {
	args := []string{"run", "store:issue-7", "--all"}
	if commit != "" {
		args = append(args, "--from", commit)
	}
	return append(args, "--detach", "--prepare")
}

// TestTicketBaseFromRemote: a local base that is behind does not matter, and nothing of the owner's moves.
func TestTicketBaseFromRemote(t *testing.T) {
	e := newTicketBaseEnv(t, "")
	want := e.moveRemote("main")
	e.git(e.repo, "checkout", "-q", "-b", "mine")
	for name, text := range map[string]string{"first": "changed\n", "untracked": "new\n"} {
		if err := os.WriteFile(filepath.Join(e.repo, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	seen := func() string {
		return e.git(e.repo, "for-each-ref", "refs/heads", "refs/tags") + "\n" + e.git(e.repo, "symbolic-ref", "HEAD") +
			"\n" + e.git(e.repo, "status", "--porcelain") + "\n" + e.git(e.repo, "diff")
	}
	before := seen()
	if got := e.start(""); !slices.Equal(got, fromArgs(want)) {
		t.Errorf("args %q, want --from %s", got, want)
	}
	if after := seen(); after != before {
		t.Errorf("the repository changed:\n%s\nwas:\n%s", after, before)
	}
	if got := e.git(e.repo, "rev-parse", "refs/remotes/origin/main"); got != want {
		t.Errorf("origin/main is %s, want %s", got, want)
	}
	if e.log.Len() != 0 {
		t.Errorf("log %q", e.log)
	}
}

func TestTicketBaseAfter(t *testing.T) {
	e := newTicketBaseEnv(t, "")
	e.moveRemote("main")
	want := []string{"run", "store:issue-7", "--all", "--after", "i6-20261201-080000", "--detach", "--prepare"}
	if got := e.start("i6-20261201-080000"); !slices.Equal(got, want) {
		t.Errorf("args %q", got)
	}
	if len(e.run.git) != 0 || e.log.Len() != 0 {
		t.Errorf("git ran: %q, log %q", e.run.git, e.log)
	}
}

// TestTicketBaseLocal: what keeps the remote's base away starts from the local base, with one line saying why.
func TestTicketBaseLocal(t *testing.T) {
	t.Run("no remote", func(t *testing.T) {
		e := newTicketBaseEnv(t, "")
		e.git(e.repo, "remote", "remove", "origin")
		if got := e.start(""); !slices.Equal(got, fromArgs("")) {
			t.Errorf("args %q", got)
		}
		e.wantLog("local main", "no remote")
	})
	t.Run("the fetch fails", func(t *testing.T) {
		e := newTicketBaseEnv(t, "")
		e.git(e.repo, "fetch", "-q", "origin") // an old origin/main must not be used
		if err := os.RemoveAll(e.remote); err != nil {
			t.Fatal(err)
		}
		if got := e.start(""); !slices.Equal(got, fromArgs("")) {
			t.Errorf("args %q", got)
		}
		e.wantLog("local main", "git fetch origin main")
	})
	t.Run("the remote lacks the base", func(t *testing.T) {
		e := newTicketBaseEnv(t, "develop")
		e.git(e.repo, "branch", "develop")
		if got := e.start(""); !slices.Equal(got, fromArgs("")) {
			t.Errorf("args %q", got)
		}
		e.wantLog("local develop", "git fetch origin develop", "couldn't find remote ref")
	})
	t.Run("the fetch hangs", func(t *testing.T) {
		e := newTicketBaseEnv(t, "")
		old := ticketFetchWait
		t.Cleanup(func() { ticketFetchWait = old })
		ticketFetchWait = 10 * time.Millisecond
		e.run.hangFetch = true
		if got := e.start(""); !slices.Equal(got, fromArgs("")) {
			t.Errorf("args %q", got)
		}
		e.wantLog("local main", "no answer within 10ms")
	})
}

// TestTicketBaseLocalCommits: commits only the local base has are left out, and the log says how many.
func TestTicketBaseLocalCommits(t *testing.T) {
	e := newTicketBaseEnv(t, "")
	want := e.moveRemote("main")
	e.commit(e.repo, "local-1")
	e.commit(e.repo, "local-2")
	if got := e.start(""); !slices.Equal(got, fromArgs(want)) {
		t.Errorf("args %q, want --from %s", got, want)
	}
	e.wantLog("local main has 2 commit(s)", "origin")
}

// TestTicketBaseOtherBranch: the plan's own base is fetched, also without a local branch of that name, and
// from the first remote when none is called origin.
func TestTicketBaseOtherBranch(t *testing.T) {
	e := newTicketBaseEnv(t, "develop")
	e.moveRemote("main")
	want := e.moveRemote("develop")
	e.git(e.repo, "remote", "rename", "origin", "upstream")
	if got := e.start(""); !slices.Equal(got, fromArgs(want)) {
		t.Errorf("args %q, want --from %s", got, want)
	}
	if e.log.Len() != 0 {
		t.Errorf("log %q", e.log)
	}
}
