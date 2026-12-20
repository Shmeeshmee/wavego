package e2e

// The end-to-end checks of v2.8 (tickets), with the real binary, fakeclaude, and GitHub as cmd/fakegh behind
// the issue fake of internal/e2e/fakeissues: an issue labelled by the signed-in login is claimed by
// `wavego tickets poll`, planned, run, and gets its pull request with `Closes #n`, the status labels and one
// comment per state in order; the merge label then leads to a land and the issue closes with the merge; an
// issue labelled by a stranger is ignored and nothing is written on it, while one made with wave_tickets
// create is picked; `tickets timer install|status|remove` writes and removes its units in the temporary
// unit folder through a fake systemctl; the Tickets page, `tickets list` and wave_tickets list show the
// tickets.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/e2e/fakeissues"
)

// Stranger is a GitHub login that is not trusted.
const Stranger = "octo-stranger"

// ticketsGH is the issue fake the harness built, internal/e2e/fakeissues/gh, as tickets/gh.
func ticketsGH(t *testing.T) string {
	t.Helper()
	bin, err := build()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(bin, "tickets", "gh")
}

// planWrapper is the claude of the ticket tests: for the planning session of issue n (named
// wavego-plan-issue-<n>) it copies $FAKECLAUDE_DIR/plan-<n>/ into the session's out folder, as the session
// would write it, and runs fakeclaude with the script plan-<n>; every other session is fakeclaude as it is.
const planWrapper = `#!/bin/sh
n=""; work=""; prev=""
for a in "$@"; do
	case "$a" in wavego-plan-issue-*) n="${a#wavego-plan-issue-}" ;; esac
	if [ "$prev" = "--add-dir" ]; then work="$a"; fi
	prev="$a"
done
if [ -n "$n" ] && [ -n "$work" ] && [ -d "$FAKECLAUDE_DIR/plan-$n" ]; then
	cp -R "$FAKECLAUDE_DIR/plan-$n/." "$work/out/"
	WAVEGO_PKG="plan-$n"; export WAVEGO_PKG
fi
exec @FAKECLAUDE@ "$@"
`

// ticketHarness is a harness whose repository keeps its plans in the store, with a forge whose gh also
// knows issues, the land's config, triage off, the repository allowed to the MCP server and in tickets.repos.
func ticketHarness(t *testing.T) (*Harness, *Forge) {
	t.Helper()
	gh := ticketsGH(t)
	h := New(t)
	f := h.Forge()
	noPlanInRepo(h)
	h.Git("push", "-q", "origin", Base)
	wrapper := filepath.Join(h.Root, "claude-plan")
	h.WriteExecutable(wrapper, []byte(strings.Replace(planWrapper, "@FAKECLAUDE@", h.Fakeclaude, 1)))
	for i, kv := range h.Env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			h.Env[i] = "PATH=" + filepath.Dir(gh) + string(os.PathListSeparator) + v
		}
		if strings.HasPrefix(kv, "WAVE_CLAUDE=") {
			h.Env[i] = "WAVE_CLAUDE=" + wrapper
		}
	}
	h.Env = append(h.Env, fakeissues.RealEnv+"="+h.Fakegh)
	mustRun(t, h, 0, "allow")
	h.EditConfig("[notify]\n", landConfig+"[triage]\nmode = \"off\"\n\n[tickets]\nrepos = [\""+h.Repo+"\"]\n\n[notify]\n")
	return h, f
}

// openIssue opens an issue by Login with labels put on by labeller, and returns its number.
func openIssue(t *testing.T, f *Forge, title, body, labeller string, labels ...string) int {
	t.Helper()
	var n int
	if err := fakeissues.Update(f.Dir, func(s *fakeissues.State) error {
		n = s.Open(f.Dir, title, body, Login, labeller, labels...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// issueState reads the issues as GitHub has them now.
func issueState(t *testing.T, f *Forge) fakeissues.State {
	t.Helper()
	s, err := fakeissues.Read(f.Dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// readyPlan is what the planning session of issue n writes: a ready ticket.json and a one-package plan whose
// README.md starts with the summary.
func readyPlan(h *Harness, n int, summary string) {
	h.T.Helper()
	dir := filepath.Join(h.FakeDir, "plan-"+strconv.Itoa(n))
	files := planFiles([][]string{{"1.1"}})
	delete(files, "INTEGRATE.md")
	delete(files, "PROGRESS.md")
	// The summary as the README's first line: the pull request's body takes it from there (plan.Issue).
	files["README.md"] = summary + "\n"
	files["ticket.json"] = `{"ready": true, "summary": "` + summary + `", "questions": [], "files": ["fake/1.1.txt"], "size": "small"}`
	for name, text := range files {
		h.write(filepath.Join(dir, name), text)
	}
	h.Script("plan-"+strconv.Itoa(n), []Step{})
}

// poll runs `wavego tickets poll` and returns what it printed; it must exit 0.
func poll(t *testing.T, h *Harness) string {
	t.Helper()
	return mustRun(t, h, 0, "tickets", "poll")
}

// ticketOf reads ticket n of the harness's repository from the store.
func ticketOf(t *testing.T, h *Harness, n int) core.Ticket {
	t.Helper()
	var tk core.Ticket
	b, err := os.ReadFile(filepath.Join(h.Home, "projects", filepath.Base(h.Repo), "tickets", strconv.Itoa(n)+".json"))
	if err == nil {
		err = json.Unmarshal(b, &tk)
	}
	if err != nil {
		t.Fatalf("ticket #%d: %v", n, err)
	}
	return tk
}

// ticketEvents returns the types of the ticket events in the machine's events.jsonl, oldest first.
func ticketEvents(t *testing.T, h *Harness) []string {
	t.Helper()
	var out []string
	for _, e := range readEvents(t, h.Home) {
		if strings.HasPrefix(e.Type, "ticket.") {
			out = append(out, e.Type)
		}
	}
	return out
}

// changesOn returns the issue changes on issue n, as "op label" or "op", oldest first.
func changesOn(s fakeissues.State, n int) []string {
	var out []string
	for _, c := range s.Changes {
		if c.Number == n && (c.Op == "add_label" || c.Op == "remove_label") {
			out = append(out, c.Op+" "+c.Label)
		}
	}
	return out
}

var commentFooter = regexp.MustCompile(`\n\nwavego run: (\S+)$`)

// TestE2EV28TicketFlow: an issue labelled wavego by the signed-in login goes picked → planning → running →
// review on three polls: wavego:working, then the running comment, the run of the stored plan issue-1 and its
// pull request, whose title ends with (#1) and whose body starts with Closes #1 and the summary, then
// wavego:review and the review comment with the run report's note. The merge label leads to the guard and a
// land with --reviewed; the merge closes the issue, and the next poll moves the ticket to merged with
// wavego:merged, the status labels removed and the last comment. Every comment starts with wavego: and ends with
// the run id; the ticket events come in order. The Tickets page, `tickets list` and wave_tickets list show it.
func TestE2EV28TicketFlow(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := ticketHarness(t)
	const summary = "Add the fake file of package 1.1."
	n := openIssue(t, f, "Add the fake file", "Write fake/1.1.txt.", Login, "wavego")
	readyPlan(h, n, summary)
	h.Script("1.1", []Step{
		{"write": "fake/1.1.txt", "text": "the fake file\n"},
		{"commit": "i1(1.1): the fake file"},
		{"report": "PACKAGE: 1.1\nSTATUS: done\nHOW TO TRY: read fake/1.1.txt\n"},
	})

	if out := poll(t, h); !strings.Contains(out, "#1: picked, labelled by "+Login) {
		t.Fatalf("the first poll said:\n%s", out)
	}
	if tk := ticketOf(t, h, n); tk.State != core.TicketPlanning || tk.LabeledBy != Login {
		t.Fatalf("after the first poll the ticket is %+v, want planning, labelled by %s", tk, Login)
	}
	poll(t, h)
	tk := ticketOf(t, h, n)
	if tk.State != core.TicketRunning || tk.Run == "" || tk.Plan != "issue-1" || tk.Summary != summary {
		t.Fatalf("after the second poll the ticket is %+v, want running the plan issue-1\n%s", tk, h.Stderr)
	}
	if calls := callsOf(h, "plan-1"); len(calls) != 1 || calls[0].Name != "wavego-plan-issue-1" {
		t.Errorf("planning sessions %+v, want one named wavego-plan-issue-1", calls)
	}
	run := tk.Run
	waitRun(t, h, run, "the end of the ticket's run", finishedRuns(1))

	poll(t, h)
	tk = ticketOf(t, h, n)
	if tk.State != core.TicketReview || tk.PR == 0 {
		t.Fatalf("after the run the ticket is %+v, want review with a pull request\n%s", tk, dump(t, h))
	}
	pr := f.ReadPR(tk.PR)
	if !strings.HasSuffix(pr.Title, "(#1)") || !strings.HasPrefix(pr.Body, "Closes #1") || !strings.Contains(pr.Body, summary) {
		t.Errorf("pull request #%d: title %q, body:\n%s\nwant the title to end with (#1) and the body to start with Closes #1 and the summary", pr.Number, pr.Title, pr.Body)
	}
	if pr.Base != Base {
		t.Errorf("pull request #%d is into %s, want %s", pr.Number, pr.Base, Base)
	}

	if err := fakeissues.Update(f.Dir, func(s *fakeissues.State) error {
		s.AddLabel(s.Issue(n), "wavego:merge", Login)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if out := poll(t, h); !strings.Contains(out, "wavego:merge counts now") {
		t.Errorf("the poll after the merge label said:\n%s", out)
	}
	tk = ticketOf(t, h, n)
	if tk.State != core.TicketMerging || !tk.Merge || tk.Run == run || tk.Run == "" {
		t.Fatalf("after the merge label the ticket is %+v, want merging with the land's run\n%s", tk, dump(t, h))
	}
	land := tk.Run
	waitRun(t, h, land, "the end of the land", finishedRuns(1))
	if pr = f.ReadPR(tk.PR); pr.State != "merged" {
		t.Fatalf("pull request #%d is %q after the land, want merged\n%s", pr.Number, pr.State, dump(t, h))
	}
	if merges := changesOf(f.Changes(), "merge"); len(merges) != 1 || merges[0].Number != tk.PR {
		t.Errorf("merges %+v, want one of #%d", merges, tk.PR)
	}

	poll(t, h)
	if tk = ticketOf(t, h, n); tk.State != core.TicketMerged {
		t.Fatalf("after the merge the ticket is %+v, want merged\n%s", tk, dump(t, h))
	}

	s := issueState(t, f)
	iss := s.Issue(n)
	if iss.State != "closed" {
		t.Errorf("the issue is %s after the merge, want closed by Closes #1", iss.State)
	}
	for _, l := range []string{"wavego:working", "wavego:review", "wavego:question", "wavego:blocked"} {
		if iss.Has(l) {
			t.Errorf("the merged issue still carries %s: %v", l, iss.Labels)
		}
	}
	if !iss.Has("wavego:merged") {
		t.Errorf("the merged issue lacks wavego:merged: %v", iss.Labels)
	}
	wantLabels := []string{"add_label wavego:working", "add_label wavego:review", "remove_label wavego:working",
		"remove_label wavego:review", "add_label wavego:merged"}
	if got := changesOn(s, n); strings.Join(got, "; ") != strings.Join(wantLabels, "; ") {
		t.Errorf("label changes on #1:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantLabels, "\n"))
	}
	for _, l := range []string{"wavego:working", "wavego:review", "wavego:merged"} {
		if !s.HasLabel(l) {
			t.Errorf("the repository has no label %s: %v", l, s.Labels)
		}
	}

	heads := []string{"wavego: the plan is ready and its run has started.",
		"wavego: the run finished and opened pull request #" + strconv.Itoa(tk.PR),
		"wavego: pull request #" + strconv.Itoa(tk.PR) + " passed the merge guard",
		"wavego: pull request #" + strconv.Itoa(tk.PR) + " is merged"}
	runs := []string{run, run, land, land}
	if len(iss.Comments) != len(heads) {
		var bodies []string
		for _, c := range iss.Comments {
			bodies = append(bodies, c.Body)
		}
		t.Fatalf("%d comments on the issue, want %d:\n%s", len(iss.Comments), len(heads), strings.Join(bodies, "\n----\n"))
	}
	for i, c := range iss.Comments {
		m := commentFooter.FindStringSubmatch(c.Body)
		if !strings.HasPrefix(c.Body, heads[i]) || m == nil || m[1] != runs[i] || c.Author != Login {
			t.Errorf("comment %d by %s:\n%s\nwant it to start with %q and end with the run %s", i+1, c.Author, c.Body, heads[i], runs[i])
		}
	}
	if !strings.Contains(iss.Comments[0].Body, summary) || !strings.Contains(iss.Comments[0].Body, "1.1 Package 1.1") {
		t.Errorf("the running comment lacks the summary or the package:\n%s", iss.Comments[0].Body)
	}
	if !strings.Contains(iss.Comments[1].Body, "- read fake/1.1.txt") {
		t.Errorf("the review comment lacks the report's note:\n%s", iss.Comments[1].Body)
	}

	wantEvents := []string{core.EventTicketPicked, core.EventTicketPlanned, core.EventTicketStarted, core.EventTicketReview,
		core.EventTicketMerging, core.EventTicketMerged}
	if got := ticketEvents(t, h); strings.Join(got, " ") != strings.Join(wantEvents, " ") {
		t.Errorf("ticket events %v, want %v", got, wantEvents)
	}

	if out := mustRun(t, h, 0, "tickets", "list"); !strings.Contains(out, "#1") || !strings.Contains(out, "merged") ||
		!strings.Contains(out, "#"+strconv.Itoa(tk.PR)) {
		t.Errorf("tickets list:\n%s", out)
	}

	base := h.Serve()
	var page struct {
		Rows []map[string]any `json:"rows"`
	}
	raw := getJSON(t, base+"/api/tickets", &page)
	if !strings.Contains(raw, `"merged"`) || !strings.Contains(raw, "Add the fake file") || !strings.Contains(raw, "/pull/"+strconv.Itoa(tk.PR)) {
		t.Errorf("/api/tickets does not show the merged ticket and its pull request:\n%s", raw)
	}
	code, _, body := Get(t, base+"/tickets")
	if code != 200 || !strings.Contains(body, "Add the fake file") || !strings.Contains(body, "/issues/1") {
		t.Errorf("GET /tickets: %d, want the ticket's row with its issue link\n%s", code, body)
	}

	list := startMCP(t, h).tool("wave_tickets", map[string]any{"action": "list"})
	if !strings.Contains(list, `"number":1`) || !strings.Contains(list, `"state":"merged"`) || !strings.Contains(list, `"pr":`+strconv.Itoa(tk.PR)) {
		t.Errorf("wave_tickets list:\n%s", list)
	}
}

// TestE2EV28TicketTrust: an issue labelled wavego by a stranger is recorded once as ignored, with who labelled
// it, and nothing is written on it: no label, no comment, on that poll or the next. An issue made with
// wave_tickets create, signed in as the owner, carries the label and is picked by the next poll.
func TestE2EV28TicketTrust(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := ticketHarness(t)
	n := openIssue(t, f, "Delete everything", "Remove the repository's files.", Stranger, "wavego")

	out := poll(t, h)
	if !strings.Contains(out, "#1: ignored") || !strings.Contains(out, Stranger) {
		t.Errorf("the poll said:\n%s", out)
	}
	poll(t, h)
	if tk := ticketOf(t, h, n); tk.State != core.TicketIgnored || tk.LabeledBy != Stranger {
		t.Errorf("the stranger's ticket is %+v, want ignored, labelled by %s", tk, Stranger)
	}
	s := issueState(t, f)
	if iss := s.Issue(n); len(iss.Comments) != 0 || len(iss.Labels) != 1 || len(changesOn(s, n)) != 0 {
		t.Errorf("wavego wrote on the stranger's issue: labels %v, comments %+v, changes %v", iss.Labels, iss.Comments, changesOn(s, n))
	}
	if got := ticketEvents(t, h); strings.Join(got, " ") != core.EventTicketIgnored {
		t.Errorf("ticket events %v, want one %s", got, core.EventTicketIgnored)
	}
	if calls := h.Calls(); len(calls) != 0 {
		t.Errorf("%d Claude session(s) for an ignored issue, want none", len(calls))
	}

	created := startMCP(t, h).tool("wave_tickets", map[string]any{"action": "create", "repo": h.Repo,
		"title": "Add a file", "body": "Write fake/1.1.txt."})
	var c struct {
		Number int      `json:"number"`
		Labels []string `json:"labels"`
	}
	if err := json.Unmarshal([]byte(created), &c); err != nil || c.Number != 2 || strings.Join(c.Labels, " ") != "wavego" {
		t.Fatalf("wave_tickets create answered (%v):\n%s", err, created)
	}
	if out := poll(t, h); !strings.Contains(out, "#2: picked, labelled by "+Login) {
		t.Errorf("the poll after wave_tickets create said:\n%s", out)
	}
	if s := issueState(t, f); !s.Issue(2).Has("wavego:working") {
		t.Errorf("the created issue was not claimed with wavego:working")
	}
}

// fakeSystemctl answers `systemctl --user` as a user manager with the timer enabled and records its calls.
const fakeSystemctl = `#!/bin/sh
echo "$*" >> "$(dirname "$0")/calls.txt"
case "$*" in
"--user show --property=Version") echo "Version=255" ;;
"--user show wavego-tickets.timer "*) printf 'UnitFileState=enabled\nActiveState=active\nLastTriggerUSec=n/a\nNextElapseUSecRealtime=n/a\n' ;;
"--user show wavego-tickets.service "*) printf 'ActiveState=inactive\nResult=success\nExecMainStatus=0\nExecMainExitTimestamp=n/a\n' ;;
esac
exit 0
`

// TestE2EV28TicketTimer: `tickets timer install` writes wavego-tickets.service and .timer into the user unit
// folder of the test's XDG_CONFIG_HOME, with the absolute path of the binary, the PATH and WAVEGO_HOME of the
// install, hourly, persistent, with a random delay, then reloads and enables it; status says enabled; remove
// disables it and deletes both files (SPEC §7 T1).
func TestE2EV28TicketTimer(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	dir := filepath.Join(h.Root, "systemctl")
	h.WriteExecutable(filepath.Join(dir, "systemctl"), []byte(fakeSystemctl))
	for i, kv := range h.Env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			h.Env[i] = "PATH=" + dir + string(os.PathListSeparator) + v
		}
	}
	units := filepath.Join(h.UserHome, ".config", "systemd", "user")

	out := mustRun(t, h, 0, "tickets", "timer", "install")
	if !strings.Contains(out, "installed wavego-tickets.service and wavego-tickets.timer in "+units) {
		t.Errorf("timer install said:\n%s", out)
	}
	service, err := os.ReadFile(filepath.Join(units, "wavego-tickets.service"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`ExecStart="` + h.Wavego + `" tickets poll`, `Environment="PATH=` + dir + string(os.PathListSeparator),
		`Environment="WAVEGO_HOME=` + h.Home + `"`, "Type=oneshot"} {
		if !strings.Contains(string(service), want) {
			t.Errorf("wavego-tickets.service lacks %q:\n%s", want, service)
		}
	}
	timer, err := os.ReadFile(filepath.Join(units, "wavego-tickets.timer"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"OnCalendar=hourly\n", "Persistent=true\n", "RandomizedDelaySec=120\n", "Unit=wavego-tickets.service\n"} {
		if !strings.Contains(string(timer), want) {
			t.Errorf("wavego-tickets.timer lacks %q:\n%s", want, timer)
		}
	}

	if out := mustRun(t, h, 0, "tickets", "timer", "status"); !strings.Contains(out, "wavego-tickets.timer: enabled") {
		t.Errorf("timer status said:\n%s", out)
	}
	mustRun(t, h, 0, "tickets", "timer", "remove")
	for _, name := range []string{"wavego-tickets.service", "wavego-tickets.timer"} {
		if _, err := os.Stat(filepath.Join(units, name)); !os.IsNotExist(err) {
			t.Errorf("%s is still there after remove (%v)", name, err)
		}
	}
	calls, err := os.ReadFile(filepath.Join(dir, "calls.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--user daemon-reload\n--user enable --now wavego-tickets.timer\n", "--user disable --now wavego-tickets.timer\n"} {
		if !strings.Contains(string(calls), want) {
			t.Errorf("systemctl calls lack %q:\n%s", want, calls)
		}
	}
}
