package tickets

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

const repoA = "/src/alpha"

// pollEnv is one test's poll: a temporary home, one fake forge per repository, and the Advance calls.
type pollEnv struct {
	home     string
	forges   map[string]*forgetest.Issues
	cfg      config.Tickets
	advanced []int
	advance  func(t core.Ticket) (core.Ticket, error)
}

func newEnv(t *testing.T, login string, repos ...string) *pollEnv {
	t.Helper()
	if len(repos) == 0 {
		repos = []string{repoA}
	}
	cfg := config.Default().Tickets
	cfg.Repos = repos
	e := &pollEnv{home: t.TempDir(), forges: map[string]*forgetest.Issues{}, cfg: cfg}
	for _, r := range repos {
		f := forgetest.NewIssues(login)
		f.Now = func() time.Time { return t0.Add(time.Hour) }
		e.forges[r] = f
	}
	return e
}

func (e *pollEnv) deps() PollDeps {
	return PollDeps{
		Deps: Deps{
			Forge: func(repo string) (core.IssueForge, error) {
				f, ok := e.forges[repo]
				if !ok {
					return nil, errors.New("no forge for " + repo)
				}
				return f, nil
			},
			Home: e.home, Config: e.cfg, Now: func() time.Time { return t0.Add(2 * time.Hour) },
		},
		Advance: func(_ context.Context, _ Deps, t core.Ticket) (core.Ticket, error) {
			e.advanced = append(e.advanced, t.Number)
			if e.advance != nil {
				return e.advance(t)
			}
			return t, nil
		},
	}
}

func (e *pollEnv) poll(t *testing.T, o PollOptions) PollResult {
	t.Helper()
	res, err := Poll(context.Background(), e.deps(), o)
	if err != nil {
		t.Fatalf("poll: %v", err)
	}
	return res
}

// issue adds open issue n to the repository's fake, labelled label by by.
func (e *pollEnv) issue(repo string, n int, label, by string) {
	f := e.forges[repo]
	f.Add(core.Issue{Number: n, Title: "issue " + string(rune('A'+n)), Author: "someone"})
	if label != "" {
		f.Label(n, label, by, t0)
	}
}

func (e *pollEnv) ticket(t *testing.T, n int) core.Ticket {
	t.Helper()
	tk, found, err := Load(e.home, "alpha", n)
	if err != nil || !found {
		t.Fatalf("ticket #%d: found %v, %v", n, found, err)
	}
	return tk
}

// events returns the machine's events, each as "type #number state".
func (e *pollEnv) events(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(EventsPath(e.home))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var ev struct {
			Type string               `json:"type"`
			Data core.TicketEventData `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("event %q: %v", line, err)
		}
		out = append(out, ev.Type+" #"+strconv.Itoa(ev.Data.Number)+" "+string(ev.Data.State))
	}
	return out
}

// writes are the calls of the fake that change something on GitHub.
func writes(f *forgetest.Issues) []string {
	var out []string
	for _, c := range f.CallLog() {
		for _, m := range []string{"AddLabels", "RemoveLabel", "CommentIssue", "CreateIssue"} {
			if strings.HasPrefix(c, m+"(") {
				out = append(out, c)
			}
		}
	}
	return out
}

func TestPollClaimsOwnerLabel(t *testing.T) {
	e := newEnv(t, "owner")
	e.issue(repoA, 1, "wavego", "owner")
	res := e.poll(t, PollOptions{})
	f := e.forges[repoA]
	if !slices.Contains(f.Labels(1), LabelWorking) {
		t.Errorf("labels %v: no %s", f.Labels(1), LabelWorking)
	}
	tk := e.ticket(t, 1)
	if tk.State != core.TicketPicked || tk.LabeledBy != "owner" || tk.Repo != repoA || tk.Merge || tk.URL == "" || tk.Updated.IsZero() {
		t.Errorf("ticket %+v", tk)
	}
	if ev := e.events(t); !slices.Equal(ev, []string{"ticket.picked #1 picked"}) {
		t.Errorf("events %v", ev)
	}
	if len(res.Actions) != 1 || !strings.Contains(res.Actions[0].String(), "alpha #1: picked, labelled by owner") {
		t.Errorf("actions %v", res.Actions)
	}
	// A second poll claims nothing again.
	e.poll(t, PollOptions{})
	if ev := e.events(t); len(ev) != 1 {
		t.Errorf("second poll: events %v", ev)
	}
	if w := writes(f); len(w) != 1 {
		t.Errorf("writes %v", w)
	}
}

func TestPollIgnoresOthersOnce(t *testing.T) {
	e := newEnv(t, "owner")
	e.cfg.Trusted = []string{"owner"}
	e.issue(repoA, 2, "wavego", "stranger")
	e.poll(t, PollOptions{})
	f := e.forges[repoA]
	if w := writes(f); len(w) != 0 {
		t.Errorf("wrote on GitHub: %v", w)
	}
	tk := e.ticket(t, 2)
	if tk.State != core.TicketIgnored || tk.LabeledBy != "stranger" || !strings.Contains(tk.Reason, "stranger") {
		t.Errorf("ticket %+v", tk)
	}
	before, _ := os.ReadFile(Path(e.home, "alpha", 2))
	res := e.poll(t, PollOptions{})
	after, _ := os.ReadFile(Path(e.home, "alpha", 2))
	if string(before) != string(after) {
		t.Errorf("the second poll rewrote the ignored ticket:\n%s\n%s", before, after)
	}
	if ev := e.events(t); !slices.Equal(ev, []string{"ticket.ignored #2 ignored"}) {
		t.Errorf("events %v", ev)
	}
	if len(res.Actions) != 0 || len(writes(f)) != 0 {
		t.Errorf("second poll: actions %v, writes %v", res.Actions, writes(f))
	}
	// The owner labels it again: now it counts.
	f.Unlabel(2, "wavego", "owner", t0.Add(time.Minute))
	f.Label(2, "wavego", "owner", t0.Add(2*time.Minute))
	e.poll(t, PollOptions{})
	if tk := e.ticket(t, 2); tk.State != core.TicketPicked || tk.LabeledBy != "owner" {
		t.Errorf("relabelled by the owner: %+v", tk)
	}
}

func TestPollTrustedEmptyMeansMe(t *testing.T) {
	e := newEnv(t, "Me-Login")
	e.issue(repoA, 1, "wavego", "me-login") // logins do not depend on case
	e.issue(repoA, 2, "wavego", "owner")
	e.poll(t, PollOptions{})
	if tk := e.ticket(t, 1); tk.State != core.TicketPicked {
		t.Errorf("#1 by the signed-in login: %+v", tk)
	}
	if tk := e.ticket(t, 2); tk.State != core.TicketIgnored || !strings.Contains(tk.Reason, "signed in") {
		t.Errorf("#2 by another login: %+v", tk)
	}
	if !slices.Contains(e.forges[repoA].CallLog(), "Me()") {
		t.Error("Me was not asked")
	}
	// With trusted set, Me is not asked and only the listed logins count.
	e2 := newEnv(t, "me-login")
	e2.cfg.Trusted = []string{"owner"}
	e2.issue(repoA, 1, "wavego", "me-login")
	e2.issue(repoA, 2, "wavego", "owner")
	e2.poll(t, PollOptions{})
	if e2.ticket(t, 1).State != core.TicketIgnored || e2.ticket(t, 2).State != core.TicketPicked {
		t.Errorf("trusted owner: #1 %s, #2 %s", e2.ticket(t, 1).State, e2.ticket(t, 2).State)
	}
	if slices.Contains(e2.forges[repoA].CallLog(), "Me()") {
		t.Error("Me was asked with tickets.trusted set")
	}
}

func TestPollMergeLabel(t *testing.T) {
	e := newEnv(t, "owner")
	e.issue(repoA, 1, "wavego:merge", "owner") // merge_label alone implies label
	e.issue(repoA, 2, "wavego", "owner")
	e.forges[repoA].Label(2, "wavego:merge", "stranger", t0)
	e.issue(repoA, 3, "wavego", "owner")
	e.poll(t, PollOptions{})
	if tk := e.ticket(t, 1); tk.State != core.TicketPicked || !tk.Merge {
		t.Errorf("#1 %+v", tk)
	}
	if tk := e.ticket(t, 2); tk.State != core.TicketPicked || tk.Merge {
		t.Errorf("#2 merge label by a stranger: %+v", tk)
	}
	// The owner adds the merge label later, and takes it off #1.
	e.forges[repoA].Label(3, "wavego:merge", "owner", t0.Add(time.Minute))
	e.forges[repoA].Label(1, "wavego", "owner", t0.Add(time.Minute))
	e.forges[repoA].Unlabel(1, "wavego:merge", "owner", t0.Add(time.Minute))
	e.poll(t, PollOptions{})
	if !e.ticket(t, 3).Merge || e.ticket(t, 1).Merge {
		t.Errorf("merge: #3 %v, #1 %v", e.ticket(t, 3).Merge, e.ticket(t, 1).Merge)
	}
}

func TestPollDropsClosedAndUnlabelled(t *testing.T) {
	e := newEnv(t, "owner")
	for n := 1; n <= 4; n++ {
		e.issue(repoA, n, "wavego", "owner")
	}
	e.poll(t, PollOptions{})
	f := e.forges[repoA]
	f.Lock()
	iss := f.Issues[1]
	iss.State = core.IssueClosed
	f.Issues[1] = iss
	f.Unlock()
	f.Unlabel(2, "wavego", "owner", t0.Add(time.Minute))
	// #4 is merged already: its issue closing does not drop it.
	tk := e.ticket(t, 4)
	tk.State = core.TicketMerged
	if err := Save(e.home, "alpha", tk); err != nil {
		t.Fatal(err)
	}
	f.Lock()
	iss = f.Issues[4]
	iss.State = core.IssueClosed
	f.Issues[4] = iss
	f.Unlock()
	e.poll(t, PollOptions{})
	if tk := e.ticket(t, 1); tk.State != core.TicketDropped || tk.Reason != "the issue was closed" {
		t.Errorf("#1 %+v", tk)
	}
	if tk := e.ticket(t, 2); tk.State != core.TicketDropped || !strings.Contains(tk.Reason, "label wavego was removed") {
		t.Errorf("#2 %+v", tk)
	}
	if e.ticket(t, 3).State != core.TicketPicked || e.ticket(t, 4).State != core.TicketMerged {
		t.Errorf("#3 %s, #4 %s", e.ticket(t, 3).State, e.ticket(t, 4).State)
	}
	ev := e.events(t)
	if !slices.Contains(ev, "ticket.dropped #1 dropped") || !slices.Contains(ev, "ticket.dropped #2 dropped") || len(ev) != 6 {
		t.Errorf("events %v", ev)
	}
	// Dropped stays dropped: nothing new on the next poll.
	e.poll(t, PollOptions{})
	if len(e.events(t)) != 6 {
		t.Errorf("events after a third poll %v", e.events(t))
	}
}

func TestPollLock(t *testing.T) {
	e := newEnv(t, "owner")
	e.issue(repoA, 1, "wavego", "owner")
	release, err := LockPoll(e.home)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Poll(context.Background(), e.deps(), PollOptions{})
	if !errors.Is(err, ErrPollRunning) || err.Error() != "another poll is running" {
		t.Fatalf("second poll: %v", err)
	}
	if len(e.forges[repoA].CallLog()) != 0 {
		t.Errorf("the second poll asked GitHub: %v", e.forges[repoA].CallLog())
	}
	release()
	e.poll(t, PollOptions{})
	if e.ticket(t, 1).State != core.TicketPicked {
		t.Error("no claim after the lock was released")
	}
}

func TestPollDryRunWritesNothing(t *testing.T) {
	e := newEnv(t, "owner")
	e.cfg.Trusted = []string{"owner"}
	e.issue(repoA, 1, "wavego", "owner")
	e.issue(repoA, 2, "wavego", "stranger")
	res := e.poll(t, PollOptions{DryRun: true})
	if w := writes(e.forges[repoA]); len(w) != 0 {
		t.Errorf("writes %v", w)
	}
	if entries, _ := os.ReadDir(e.home); len(entries) != 0 {
		t.Errorf("home has %v", entries)
	}
	if len(e.advanced) != 0 {
		t.Errorf("Advance called for %v", e.advanced)
	}
	var lines []string
	for _, a := range res.Actions {
		lines = append(lines, a.String())
	}
	got := strings.Join(lines, "\n")
	for _, want := range []string{"#1: would pick: labelled by owner, would add wavego:working", "#2: would ignore: labelled wavego by stranger"} {
		if !strings.Contains(got, want) {
			t.Errorf("actions\n%s\nhave no %q", got, want)
		}
	}
	// A dry run works while another poll holds the lock.
	release, err := LockPoll(e.home)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	e.poll(t, PollOptions{DryRun: true})
}

func TestPollAdvancesEachKnownTicket(t *testing.T) {
	e := newEnv(t, "owner")
	e.issue(repoA, 1, "wavego", "owner")
	e.issue(repoA, 2, "wavego", "stranger")
	e.issue(repoA, 3, "wavego", "owner")
	e.advance = func(tk core.Ticket) (core.Ticket, error) {
		if tk.Number == 3 && tk.State == core.TicketPicked {
			tk.State = core.TicketPlanning
		}
		return tk, nil
	}
	res := e.poll(t, PollOptions{})
	if !slices.Equal(e.advanced, []int{1, 2, 3}) {
		t.Errorf("advanced %v", e.advanced)
	}
	if e.ticket(t, 3).State != core.TicketPlanning {
		t.Errorf("#3 not stored after Advance: %s", e.ticket(t, 3).State)
	}
	if a := res.Actions[len(res.Actions)-1]; a.Number != 3 || a.Text != "picked -> planning" {
		t.Errorf("last action %+v", a)
	}
	// An Advance error is reported and does not stop the others.
	e.advanced = nil
	e.advance = func(tk core.Ticket) (core.Ticket, error) {
		if tk.Number == 1 {
			return tk, errors.New("boom")
		}
		return tk, nil
	}
	_, err := Poll(context.Background(), e.deps(), PollOptions{})
	if err == nil || !strings.Contains(err.Error(), "#1") || !strings.Contains(err.Error(), "boom") {
		t.Errorf("error %v", err)
	}
	if !slices.Equal(e.advanced, []int{1, 2, 3}) {
		t.Errorf("advanced %v", e.advanced)
	}
	// The real Advance (the stub until the flow is wired) leaves the ticket as it is.
	d := e.deps()
	d.Advance = nil
	if _, err := Poll(context.Background(), d, PollOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestPollRepos(t *testing.T) {
	const repoB = "/src/beta"
	e := newEnv(t, "owner", repoA, repoB)
	e.issue(repoA, 1, "wavego", "owner")
	e.issue(repoB, 1, "wavego", "owner")
	if _, err := Poll(context.Background(), e.deps(), PollOptions{Repo: "/src/gamma"}); err == nil || !strings.Contains(err.Error(), "not in tickets.repos") {
		t.Errorf("unknown repo: %v", err)
	}
	e.poll(t, PollOptions{Repo: repoB + "/"})
	if _, found, _ := Load(e.home, "alpha", 1); found {
		t.Error("--repo beta polled alpha")
	}
	if _, found, _ := Load(e.home, "beta", 1); !found {
		t.Error("--repo beta did not poll beta")
	}
	// A failing repository does not stop the next one.
	e.forges[repoB].Errs["LabeledIssues"] = errors.New("gh is down")
	delete(e.forges, repoA)
	e.forges[repoA] = forgetest.NewIssues("owner")
	e.issue(repoA, 1, "wavego", "owner")
	e.cfg.Repos = []string{repoB, repoA}
	_, err := Poll(context.Background(), e.deps(), PollOptions{})
	if err == nil || !strings.Contains(err.Error(), filepath.Clean(repoB)) || !strings.Contains(err.Error(), "gh is down") {
		t.Errorf("error %v", err)
	}
	if e.ticket(t, 1).State != core.TicketPicked {
		t.Error("alpha was not polled after beta failed")
	}
}

func TestPollClaimFailure(t *testing.T) {
	e := newEnv(t, "owner")
	e.issue(repoA, 1, "wavego", "owner")
	e.forges[repoA].Errs["AddLabels"] = errors.New("forbidden")
	_, err := Poll(context.Background(), e.deps(), PollOptions{})
	if err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("error %v", err)
	}
	if _, found, _ := Load(e.home, "alpha", 1); found {
		t.Error("ticket saved although the claim failed")
	}
	delete(e.forges[repoA].Errs, "AddLabels")
	e.poll(t, PollOptions{})
	if e.ticket(t, 1).State != core.TicketPicked {
		t.Error("not claimed on the next poll")
	}
}
