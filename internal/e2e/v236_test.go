package e2e

// The end-to-end scenarios of the v2.36 SPEC, with the real binary, fakeclaude, and GitHub as cmd/fakegh behind
// the issue fake: a blocked ticket follows its run again once a person resumed it, up to its land (S1); a
// ticket's run starts from the base as the remote has it, in a clone that is behind (S2); and the chat's server
// says when a newer wavego is installed, while a run it started outlives both that install and the server (S4).

import (
	"bufio"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/e2e/fakeissues"
)

// holdV236 is a claude whose session of package <pkg> waits before it starts for as long as the file
// $FAKECLAUDE_DIR/hold-<pkg> is there, two minutes at most, and then goes on as the claude it stands before. The
// file held-<pkg> says that it waits: a session that prints nothing yet has no session.started event.
const holdV236 = `#!/bin/sh
i=0
while [ -n "$WAVEGO_PKG" ] && [ -e "$FAKECLAUDE_DIR/hold-$WAVEGO_PKG" ] && [ $i -lt 1200 ]; do
	: > "$FAKECLAUDE_DIR/held-$WAVEGO_PKG"
	sleep 0.1
	i=$((i+1))
done
exec '@CLAUDE@' "$@"
`

// holdSessionV236 makes the sessions of pkg wait until release is called, so that a test acts while the run
// works, however slow the machine is. held waits until such a session has started.
func holdSessionV236(t *testing.T, h *Harness, pkg string) (held, release func()) {
	t.Helper()
	for i, kv := range h.Env {
		if v, ok := strings.CutPrefix(kv, "WAVE_CLAUDE="); ok {
			wrapper := filepath.Join(h.Root, "claude-hold")
			h.WriteExecutable(wrapper, []byte(strings.Replace(holdV236, "@CLAUDE@", v, 1)))
			h.Env[i] = "WAVE_CLAUDE=" + wrapper
		}
	}
	h.EditConfig(`timeout = "30s"`, `timeout = "3m"`)
	h.EditConfig(`stall_timeout = "10s"`, `stall_timeout = "3m"`)
	file := filepath.Join(h.FakeDir, "hold-"+pkg)
	h.write(file, "")
	release = func() { _ = os.Remove(file) }
	t.Cleanup(release)
	held = func() {
		t.Helper()
		for deadline := time.Now().Add(runWait); ; time.Sleep(20 * time.Millisecond) {
			if _, err := os.Stat(filepath.Join(h.FakeDir, "held-"+pkg)); err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("no session of %s started\n%s", pkg, dump(t, h))
			}
		}
	}
	return held, release
}

// ticketDoneV236 is the script of the one package of issue 1's plan when it goes well.
func ticketDoneV236() []Step {
	return []Step{
		{"write": "fake/1.1.txt", "text": "the fake file\n"},
		{"commit": "i1(1.1): the fake file"},
		{"report": "PACKAGE: 1.1\nSTATUS: done\n"},
	}
}

// ticketRunV236 opens an issue labelled wavego, plans it and starts its run with two polls, and returns its
// number and the run.
func ticketRunV236(t *testing.T, h *Harness, f *Forge) (n int, run string) {
	t.Helper()
	n = openIssue(t, f, "Add the fake file", "Write fake/1.1.txt.", Login, "wavego")
	readyPlan(h, n, "Add the fake file of package 1.1.")
	poll(t, h)
	poll(t, h)
	tk := ticketOf(t, h, n)
	if tk.State != core.TicketRunning || tk.Run == "" {
		t.Fatalf("after two polls the ticket is %+v, want running\n%s", tk, h.Stderr)
	}
	return n, tk.Run
}

// TestE2EV236BlockedTicketFollowsItsRun: a ticket's run stops, so the ticket is blocked, and a poll that finds
// nothing new writes nothing. `wavego resume` finishes the run; the ticket goes to review, seen by a poll while
// the resumed run works (running again, with no comment) or only once it has finished. The merge label then
// starts its land (SPEC S1).
func TestE2EV236BlockedTicketFollowsItsRun(t *testing.T) {
	fullSet(t)
	t.Parallel()
	for _, c := range []struct {
		name string
		seen bool // a poll comes while the resumed run works
	}{{"finished between two polls", false}, {"seen while it runs", true}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h, f := ticketHarness(t)
			waitSupervisors(t, h)
			h.Script("1.1", []Step{{"report": "PACKAGE: 1.1\nSTATUS: stopped\nSTOP REASON: needs a person\n"}})
			n, run := ticketRunV236(t, h, f)
			for _, pid := range pidsOf(waitRun(t, h, run, "the ticket's run to stop", finishedRuns(1))) {
				waitGonePID(t, pid)
			}

			poll(t, h)
			if tk := ticketOf(t, h, n); tk.State != core.TicketBlocked || tk.Run != run || tk.Reason == "" {
				t.Fatalf("after its run stopped the ticket is %+v, want blocked with a reason", tk)
			}
			before := issueState(t, f)
			if iss := before.Issue(n); !iss.Has("wavego:blocked") || len(iss.Comments) != 2 {
				t.Fatalf("the blocked issue has labels %v and comments %+v, want wavego:blocked and two comments", iss.Labels, iss.Comments)
			}
			poll(t, h)
			after := issueState(t, f)
			if tk := ticketOf(t, h, n); tk.State != core.TicketBlocked || len(after.Changes) != len(before.Changes) {
				t.Errorf("a poll with nothing new left the ticket %s and made the changes %+v", tk.State, after.Changes[len(before.Changes):])
			}

			h.Script("1.1", ticketDoneV236())
			h.Script("1.1.resume", ticketDoneV236())
			if c.seen {
				held, release := holdSessionV236(t, h, "1.1")
				mustRun(t, h, 0, "resume", run, "--detach")
				held()
				poll(t, h)
				tk, s := ticketOf(t, h, n), issueState(t, f)
				if tk.State != core.TicketRunning || tk.Run != run || tk.Reason != "" {
					t.Errorf("while the resumed run works the ticket is %+v, want running with no reason", tk)
				}
				if iss := s.Issue(n); iss.Has("wavego:blocked") || len(iss.Comments) != 2 {
					t.Errorf("while the resumed run works the issue has labels %v and %d comments, want no wavego:blocked and no new comment", iss.Labels, len(iss.Comments))
				}
				release()
			} else {
				mustRun(t, h, 0, "resume", run)
			}
			waitRun(t, h, run, "the resumed run to finish", finishedRuns(2))

			poll(t, h)
			tk := ticketOf(t, h, n)
			if tk.State != core.TicketReview || tk.PR == 0 || tk.Run != run || tk.Reason != "" {
				t.Fatalf("after the resumed run finished the ticket is %+v, want review with its pull request and no reason\n%s", tk, dump(t, h))
			}
			s := issueState(t, f)
			iss := s.Issue(n)
			if iss.Has("wavego:blocked") || !iss.Has("wavego:review") {
				t.Errorf("the issue in review has labels %v, want wavego:review and no wavego:blocked", iss.Labels)
			}
			if len(iss.Comments) != 3 || !strings.HasPrefix(iss.Comments[2].Body, "wavego: the run finished and opened pull request #"+strconv.Itoa(tk.PR)) {
				t.Errorf("comments %+v, want the review comment as the third", iss.Comments)
			}

			if err := fakeissues.Update(f.Dir, func(s *fakeissues.State) error {
				s.AddLabel(s.Issue(n), "wavego:merge", Login)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			poll(t, h)
			tk = ticketOf(t, h, n)
			if tk.State != core.TicketMerging || tk.Run == run || tk.Run == "" {
				t.Fatalf("after the merge label the ticket is %+v, want merging with the land's run\n%s", tk, dump(t, h))
			}
			waitRun(t, h, tk.Run, "the end of the land", finishedRuns(1))
			if pr := f.ReadPR(tk.PR); pr.State != "merged" {
				t.Errorf("pull request #%d is %q after the land, want merged", tk.PR, pr.State)
			}
		})
	}
}

// TestE2EV236TicketStartsFromRemoteBase: somebody else pushed to the base since the clone last fetched. The
// ticket's run is cut from the remote's commit, with no upstream on its branch; its pull request goes into the
// base by name; the owner's base branch and checkout stay as they were (SPEC S2).
func TestE2EV236TicketStartsFromRemoteBase(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := ticketHarness(t)
	waitSupervisors(t, h)
	local := h.Git("rev-parse", Base)
	other := filepath.Join(h.Root, "other-clone")
	h.GitIn(h.Root, "clone", "-q", f.Remote, other)
	h.write(filepath.Join(other, "ahead.txt"), "merged by somebody else\n")
	h.GitIn(other, "add", "-A")
	h.GitIn(other, "commit", "-q", "-m", "somebody else's work")
	h.GitIn(other, "push", "-q", "origin", Base)
	ahead := h.GitIn(other, "rev-parse", "HEAD")
	if got := h.Git("rev-parse", "origin/"+Base); got != local || ahead == local {
		t.Fatalf("origin/%s is at %s, the local base at %s, the remote's at %s: the clone is not behind", Base, got, local, ahead)
	}

	h.Script("1.1", ticketDoneV236())
	held, release := holdSessionV236(t, h, "1.1")
	n, run := ticketRunV236(t, h, f)
	if strings.Contains(h.Stderr, "starts from the local") {
		t.Errorf("the poll says the run starts from the local base:\n%s", h.Stderr)
	}
	held()
	const branch = "feat/i1"
	if got := h.Git("rev-parse", branch); got != ahead {
		t.Errorf("%s starts at %s, want the remote's %s (the local base is %s)", branch, got, ahead, local)
	}
	if up := h.Git("for-each-ref", "--format=%(upstream)", "refs/heads/"+branch); up != "" {
		t.Errorf("%s has the upstream %s, want none", branch, up)
	}
	release()
	waitRun(t, h, run, "the end of the ticket's run", finishedRuns(1))

	poll(t, h)
	tk := ticketOf(t, h, n)
	if tk.State != core.TicketReview || tk.PR == 0 {
		t.Fatalf("after the run the ticket is %+v, want review\n%s", tk, dump(t, h))
	}
	if pr := f.ReadPR(tk.PR); pr.Base != Base || pr.Head != branch {
		t.Errorf("pull request #%d is %s into %s, want %s into %s", pr.Number, pr.Head, pr.Base, branch, Base)
	}
	if got := h.Git("rev-parse", Base); got != local {
		t.Errorf("the local %s moved from %s to %s", Base, local, got)
	}
	if got := h.Git("rev-parse", "--abbrev-ref", "HEAD"); got != Base {
		t.Errorf("the owner's checkout is on %s, want %s", got, Base)
	}
	if st := h.Git("status", "--porcelain"); st != "" {
		t.Errorf("the owner's checkout is not clean:\n%s", st)
	}
}

// startServerV236 starts `wavego mcp` as the leader of a process group of its own. The returned function kills
// the whole group, as the end of the chat's app may, and waits for the server.
func startServerV236(t *testing.T, h *Harness) (c *mcpClient, end func()) {
	t.Helper()
	cmd := exec.Command(h.Wavego, "mcp")
	cmd.Dir, cmd.Env = h.Root, h.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := false
	end = func() {
		if !ended {
			ended = true
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Wait()
		}
	}
	t.Cleanup(end)
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	c = &mcpClient{t: t, in: in, out: sc}
	c.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "e2e", "version": "1"}})
	c.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return c, end
}

// blocksV236 calls a tool and returns the text of each block of its answer.
func blocksV236(c *mcpClient, name string, args map[string]any) []string {
	c.t.Helper()
	var r struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(c.call("tools/call", map[string]any{"name": name, "arguments": args}), &r); err != nil {
		c.t.Fatal(err)
	}
	var out []string
	for _, x := range r.Content {
		out = append(out, x.Text)
	}
	if r.IsError || len(out) == 0 {
		c.t.Fatalf("%s answered an error or nothing: %q", name, out)
	}
	return out
}

// TestE2EV236ServerOutlivedByRun: the chat's server starts a run; then another version of wavego is installed
// over the binary. The next look of wave_status at the file, at most 30 seconds after the last, adds the note as
// a block of its own, and wave_projects names the installed version. The server is killed with its whole
// process group while the run's first session works, and the run finishes (SPEC S4).
func TestE2EV236ServerOutlivedByRun(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	fake := withFakeSystemd(t, h)
	held, release := holdSessionV236(t, h, "1.1")

	// The harness's binary is shared by every test: this one installs over a copy of its own.
	b, err := os.ReadFile(h.Wavego)
	if err != nil {
		t.Fatal(err)
	}
	h.Wavego = filepath.Join(h.Root, "app", "wavego")
	h.WriteExecutable(h.Wavego, b)
	version := func() string {
		return strings.TrimPrefix(strings.TrimSpace(mustRun(t, h, 0, "--version")), "wavego version ")
	}
	const newVersion = "9.9.9-e2e"
	next := filepath.Join(h.Root, "app", ".wavego.next")
	build := exec.Command(goCommand(), "build", "-ldflags", "-X main.version="+newVersion, "-o", next, "./cmd/wavego")
	build.Dir = moduleRoot()
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the next wavego: %v\n%s", err, out)
	}
	oldVersion := version()
	mustRun(t, h, 0, "allow")

	c, end := startServerV236(t, h)
	started := blocksV236(c, "wave_start", map[string]any{"repo": h.Repo, "plan": Plan})
	var s struct {
		Run string `json:"run"`
	}
	if err := json.Unmarshal([]byte(started[0]), &s); err != nil || s.Run == "" || len(started) != 1 {
		t.Fatalf("wave_start answered %q (%v), want one block with the run and no note", started, err)
	}
	held()

	if err := install(next, h.Wavego); err != nil {
		t.Fatal(err)
	}
	if got := version(); got != newVersion {
		t.Fatalf("the installed wavego is %s, want %s", got, newVersion)
	}
	// wave_start looked at the file just now, and the server looks again only after 30 seconds.
	var status []string
	for deadline := time.Now().Add(75 * time.Second); len(status) < 2; time.Sleep(500 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("wave_status never said that another wavego is installed: %q", status)
		}
		status = blocksV236(c, "wave_status", map[string]any{"run": s.Run})
	}
	note := "note: this chat still uses wavego " + oldVersion + "; " + newVersion + " is installed. " +
		"Quit the Claude app completely and open it again to use it. Runs are not affected."
	if len(status) != 2 || status[1] != note {
		t.Errorf("wave_status answered the blocks %q, want the answer and %q", status, note)
	}
	if strings.Contains(status[0], "this chat still uses") || !strings.Contains(status[0], s.Run) {
		t.Errorf("wave_status's own block is not its plain answer:\n%s", status[0])
	}
	if p := blocksV236(c, "wave_projects", map[string]any{}); !strings.Contains(p[0], `"wavego_installed":"`+newVersion+`"`) {
		t.Errorf("wave_projects does not name the installed version:\n%s", p[0])
	}

	end()
	if evs := readEvents(t, onlyRun(t, h)); count(evs, core.EvRunFinished, "") != 0 || len(callsOf(h, "1.1")) != 0 {
		t.Fatalf("the run was over before the server ended; the test proves nothing\n%s", dump(t, h))
	}
	pids := startedPIDs(t, h)
	if len(pids) != 1 || syscall.Kill(pids[0], 0) != nil {
		t.Fatalf("supervisor pids %v after the server ended, want one that is alive\n%s", pids, dump(t, h))
	}
	release()

	evs := waitFor(t, h, "the run to end", finishedRuns(1))
	assertFinished(t, h)
	if n := count(evs, core.EvRunStopping, "") + count(evs, core.EvRunStarted, "") - 1; n != 0 {
		t.Errorf("the run was stopped or started again:\n%s", dump(t, h))
	}
	if calls := fakeCalls(t, fake, "run"); len(calls) != 1 {
		t.Errorf("%d systemd-run calls, want 1", len(calls))
	}
	assertNoFallback(t, evs)
	waitSupervisorsGone(t, h)
}
