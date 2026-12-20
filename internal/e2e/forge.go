package e2e

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Login is the GitHub login fakegh is signed in as, and Reviewer another reviewer.
const (
	Login    = "octo-user"
	Reviewer = "octo-reviewer"
)

// Forge is the fake GitHub of a harness: a bare repository as the remote origin, and cmd/fakegh first on
// PATH as gh, answering from the JSON files in Dir.
type Forge struct {
	h      *Harness
	Dir    string // FAKEGH_DIR: user.json, repo.json, pr-<n>.json, calls.jsonl, changes.jsonl
	Remote string // the bare repository, origin of the main checkout
}

// GHPR is a pull request as fakegh reads it from pr-<n>.json (cmd/fakegh, PR).
type GHPR struct {
	Number         int               `json:"number"`
	Title          string            `json:"title"`
	Body           string            `json:"body,omitempty"`
	Author         string            `json:"author"`
	Head           string            `json:"head"`
	Base           string            `json:"base"`
	Fork           bool              `json:"fork,omitempty"`
	Draft          bool              `json:"draft,omitempty"`
	Mergeable      string            `json:"mergeable,omitempty"`
	State          string            `json:"state,omitempty"`
	PushedAt       time.Time         `json:"pushed_at"`
	Reviews        []GHReview        `json:"reviews,omitempty"`
	Comments       []GHComment       `json:"comments,omitempty"`
	Checks         []GHCheck         `json:"checks,omitempty"`
	Logs           map[string]string `json:"logs,omitempty"`
	UpdateConflict bool              `json:"update_conflict,omitempty"`
	// Requested are the logins still requested to review it; Copilot is a Copilot review still to come
	// (fakegh's CopilotLater).
	Requested []string        `json:"requested,omitempty"`
	Copilot   *GHCopilotLater `json:"copilot,omitempty"`
}

// GHCopilotLater is the Copilot review fakegh adds on read After of the requested reviewers (cmd/fakegh,
// CopilotLater): the author defaults to Copilot's login and the time to the read's.
type GHCopilotLater struct {
	After    int         `json:"after"`
	Review   GHReview    `json:"review"`
	Comments []GHComment `json:"comments,omitempty"`
}

// GHReview is a submitted review; State is APPROVED, CHANGES_REQUESTED, COMMENTED or DISMISSED.
type GHReview struct {
	Author string    `json:"author"`
	Bot    bool      `json:"bot,omitempty"`
	State  string    `json:"state"`
	Body   string    `json:"body,omitempty"`
	At     time.Time `json:"at"`
}

// GHComment is a conversation comment (no Thread) or a review comment in a thread.
type GHComment struct {
	ID       int64     `json:"id"`
	Thread   string    `json:"thread,omitempty"`
	Author   string    `json:"author"`
	Bot      bool      `json:"bot,omitempty"`
	Path     string    `json:"path,omitempty"`
	Line     int       `json:"line,omitempty"`
	Body     string    `json:"body"`
	At       time.Time `json:"at"`
	Resolved bool      `json:"resolved,omitempty"`
}

// GHCheck is a check of the head commit; State is pass, fail, pending or skipped. Blocked makes it a check
// that never started, with the forge's annotation as its words (cmd/fakegh, Check); it needs a RunID.
type GHCheck struct {
	Name    string `json:"name"`
	State   string `json:"state"`
	RunID   string `json:"run_id,omitempty"`
	Blocked string `json:"blocked,omitempty"`
}

// GHChange is one change fakegh was asked for: Op is reply, resolve, request_review, update_branch, set_base,
// merge or comment.
type GHChange struct {
	Op     string `json:"op"`
	Number int    `json:"number,omitempty"`
	Thread string `json:"thread,omitempty"`
	Body   string `json:"body,omitempty"`
	Login  string `json:"login,omitempty"`
	Method string `json:"method,omitempty"`
	Delete bool   `json:"delete_branch,omitempty"`
}

// Forge gives the harness a remote and a fake GitHub signed in as Login: a bare repository becomes origin
// with Base and Feature pushed to it, and fakegh comes first on PATH for every command the harness runs.
func (h *Harness) Forge() *Forge {
	h.T.Helper()
	f := &Forge{h: h, Dir: filepath.Join(h.Root, "fakegh"), Remote: filepath.Join(h.Root, "remote.git")}
	if err := os.MkdirAll(f.Dir, 0o755); err != nil {
		h.T.Fatal(err)
	}
	h.GitIn(h.Root, "init", "-q", "--bare", "-b", Base, f.Remote)
	h.Git("remote", "add", "origin", f.Remote)
	h.Git("push", "-q", "origin", Base, Feature)
	f.write("user.json", map[string]any{"login": Login})
	f.write("repo.json", map[string]any{"name_with_owner": Login + "/example-app"})
	for i, kv := range h.Env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			h.Env[i] = "PATH=" + filepath.Dir(h.Fakegh) + string(os.PathListSeparator) + v
		}
	}
	h.Env = append(h.Env, "FAKEGH_DIR="+f.Dir, "FAKEGH_REMOTE="+f.Remote)
	return f
}

func (f *Forge) write(name string, v any) {
	f.h.T.Helper()
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		f.h.T.Fatal(err)
	}
	f.h.write(filepath.Join(f.Dir, name), string(b))
}

// SignOut makes gh answer every call as when nobody is signed in.
func (f *Forge) SignOut() { f.write("user.json", map[string]any{"login": Login, "signed_out": true}) }

// Branch makes branch from from with one commit that writes file, pushes it to the remote and deletes the
// local branch, as a pull request's branch someone else pushed.
func (f *Forge) Branch(branch, from, file string) {
	f.h.T.Helper()
	dir := filepath.Join(f.h.Root, "tmp-"+strings.ReplaceAll(branch, "/", "-"))
	f.h.Git("worktree", "add", "-q", "-b", branch, dir, from)
	f.h.write(filepath.Join(dir, file), "change on "+branch+"\n")
	f.h.GitIn(dir, "add", "-A")
	f.h.GitIn(dir, "commit", "-q", "-m", "change on "+branch)
	f.h.GitIn(dir, "push", "-q", "origin", branch)
	f.h.Git("worktree", "remove", "--force", dir)
	f.h.Git("branch", "-q", "-D", branch)
}

// PR writes pull request p for fakegh.
func (f *Forge) PR(p GHPR) { f.write(fmt.Sprintf("pr-%d.json", p.Number), p) }

// ReadPR reads pull request n as fakegh has it now.
func (f *Forge) ReadPR(n int) GHPR {
	f.h.T.Helper()
	var p GHPR
	b, err := os.ReadFile(filepath.Join(f.Dir, fmt.Sprintf("pr-%d.json", n)))
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	if err != nil {
		f.h.T.Fatal(err)
	}
	return p
}

// Changes returns every change fakegh was asked for, oldest first.
func (f *Forge) Changes() []GHChange {
	f.h.T.Helper()
	var out []GHChange
	f.lines("changes.jsonl", func(b []byte) {
		var c GHChange
		if err := json.Unmarshal(b, &c); err != nil {
			f.h.T.Fatalf("e2e: changes.jsonl: %v", err)
		}
		out = append(out, c)
	})
	return out
}

// Calls returns the argv of every gh call, oldest first.
func (f *Forge) Calls() [][]string {
	f.h.T.Helper()
	var out [][]string
	f.lines("calls.jsonl", func(b []byte) {
		var c struct {
			Argv []string `json:"argv"`
		}
		if err := json.Unmarshal(b, &c); err != nil {
			f.h.T.Fatalf("e2e: calls.jsonl: %v", err)
		}
		out = append(out, c.Argv)
	})
	return out
}

func (f *Forge) lines(name string, each func([]byte)) {
	file, err := os.Open(filepath.Join(f.Dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		f.h.T.Fatal(err)
	}
	defer file.Close()
	sc := bufio.NewScanner(file)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		each(sc.Bytes())
	}
}

// RemoteHead returns the commit of branch on the remote, "" when the remote has no such branch.
func (f *Forge) RemoteHead(branch string) string {
	f.h.T.Helper()
	out := f.h.GitIn(f.h.Root, "--git-dir", f.Remote, "for-each-ref", "--format=%(objectname)", "refs/heads/"+branch)
	return strings.TrimSpace(out)
}
