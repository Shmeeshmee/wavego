package testrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// fileEnv is a store with one test run in a temporary home, and fake forges.
type fileEnv struct {
	d   Deps
	run core.Run
	gh  *forgetest.Issues
	out *bytes.Buffer
}

func newFileEnv(t *testing.T, opts map[string]string) *fileEnv {
	t.Helper()
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	st, err := store.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	run, err := st.CreateRun(core.RunMeta{Project: "demo", Prefix: core.TestPrefix, Options: opts})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Serve.Addr = "127.0.0.1:7878"
	e := &fileEnv{run: run, gh: forgetest.NewIssues("wavego-bot"), out: &bytes.Buffer{}}
	e.d = Deps{Cfg: cfg, Store: st, Issues: e.gh, Out: e.out}
	return e
}

func (e *fileEnv) file(fs ...Finding) []Filed {
	return FileFindings(context.Background(), e.d, e.run.ID(), fs)
}

// filedEvents returns the run's test.filed events.
func (e *fileEnv) filedEvents(t *testing.T) []core.TestFiledData {
	t.Helper()
	evs, err := e.run.Events()
	if err != nil {
		t.Fatal(err)
	}
	var out []core.TestFiledData
	for _, ev := range evs {
		if ev.Type == core.EvTestFiled {
			var d core.TestFiledData
			if err := ev.Decode(&d); err != nil {
				t.Fatal(err)
			}
			out = append(out, d)
		}
	}
	return out
}

var loginFinding = Finding{
	Title: "Login fails\non Safari", Area: "auth", Severity: SeverityHigh,
	Steps:    []string{"open /login", "sign in as the test user"},
	Expected: "the dashboard", Actual: "a 500 page",
	Evidence: []string{"shots/login.png", "logs/server.log"},
}

// TestFileIssue: a finding becomes an issue whose title and body say what T3 asks: area, where, commit, steps,
// expected, actual, the log inline cut to its last 8 KB, the screenshot named, the links and the marker; no
// label without tests.tickets; a test.filed event.
func TestFileIssue(t *testing.T) {
	e := newFileEnv(t, map[string]string{OptWhere: WhereStaging, OptCommit: "abc1234",
		OptAfterDeploy: "deploy-20261220-100000", OptAfterLand: "land-20261220-090000", OptAfterFlow: "nightly",
		OptAfterPlanRun: "wgo-20261219-080000"})
	dir := e.run.PkgDir("auth")
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0o755); err != nil {
		t.Fatal(err)
	}
	log := strings.Repeat("old line that is cut\n", 1000) + "panic: nil map\n"
	if err := os.WriteFile(filepath.Join(dir, "logs", "server.log"), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	got := e.file(loginFinding)
	if len(got) != 1 || got[0].Err != "" || got[0].Again || got[0].URL == "" {
		t.Fatalf("filed %+v; out %s", got, e.out)
	}
	if len(e.gh.Created) != 1 {
		t.Fatalf("created %+v", e.gh.Created)
	}
	iss := e.gh.Created[0]
	if iss.Title != "[test] Login fails on Safari" {
		t.Errorf("title %q", iss.Title)
	}
	if got[0].URL != iss.URL {
		t.Errorf("URL %q, want %q", got[0].URL, iss.URL)
	}
	if len(iss.Labels) != 0 {
		t.Errorf("labels %v without tests.tickets", iss.Labels)
	}
	page := "http://127.0.0.1:7878"
	for _, want := range []string{
		"Area: auth", "Severity: high", "Where: staging", "Commit: abc1234",
		"1. open /login\n2. sign in as the test user\n",
		"### Expected\n\nthe dashboard", "### Actual\n\na 500 page",
		"panic: nil map", "its last 8 KB",
		"Screenshot `shots/login.png`: shown on the wavego page",
		"[" + e.run.ID() + "](" + page + "/tests/" + e.run.ID() + ")",
		"Deploy run: [deploy-20261220-100000](" + page + "/runs/deploy-20261220-100000)",
		"Land: [land-20261220-090000](" + page + "/runs/land-20261220-090000)",
		"Flow: nightly (" + page + "/flows)",
		"Plan run: [wgo-20261219-080000](" + page + "/runs/wgo-20261219-080000)",
		"<!-- wavego-test: " + Fingerprint(loginFinding) + " -->",
	} {
		if !strings.Contains(iss.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, iss.Body)
		}
	}
	if n := strings.Count(iss.Body, "old line that is cut"); n == 0 || n*len("old line that is cut\n") > EvidenceCut {
		t.Errorf("the log is not cut to %d bytes: %d lines of it", EvidenceCut, n)
	}
	if evs := e.filedEvents(t); len(evs) != 1 || evs[0] != (core.TestFiledData{Area: "auth", URL: iss.URL}) {
		t.Errorf("events %+v", evs)
	}
}

// TestFileWhereFromEvent: without the options, where and the commit come from test.started.
func TestFileWhereFromEvent(t *testing.T) {
	e := newFileEnv(t, nil)
	if err := e.run.Emit(core.Event{Type: core.EvTestStarted, Data: []byte(`{"where":"local","commit":"def5678","areas":["api"]}`)}); err != nil {
		t.Fatal(err)
	}
	e.file(Finding{Title: "Slow list", Area: "api", Severity: SeverityLow})
	if len(e.gh.Created) != 1 {
		t.Fatalf("created %+v", e.gh.Created)
	}
	b := e.gh.Created[0].Body
	if !strings.Contains(b, "Where: local") || !strings.Contains(b, "Commit: def5678") || strings.Contains(b, "Deploy run") {
		t.Errorf("body:\n%s", b)
	}
}

// TestFileDuplicate: a finding whose open issue is there gets one comment "Seen again in <run> at <commit>"
// instead of a new issue; once the issue is closed, it is filed again.
func TestFileDuplicate(t *testing.T) {
	e := newFileEnv(t, map[string]string{OptWhere: WhereStaging, OptCommit: "abc1234"})
	f := Finding{Title: "Login fails", Area: "auth", Severity: SeverityHigh}
	first := e.file(f)
	if len(e.gh.Created) != 1 || first[0].URL == "" {
		t.Fatalf("first %+v", first)
	}
	// The same finding, worded a little differently, in a later run at another commit.
	e2run, err := e.d.Store.CreateRun(core.RunMeta{Project: "demo", Prefix: core.TestPrefix, Options: map[string]string{OptCommit: "fff0000"}})
	if err != nil {
		t.Fatal(err)
	}
	again := FileFindings(context.Background(), e.d, e2run.ID(), []Finding{{Title: " login  FAILS", Area: "Auth", Severity: SeverityLow}})
	if len(e.gh.Created) != 1 {
		t.Fatalf("filed again: %+v", e.gh.Created)
	}
	if again[0].URL != first[0].URL || !again[0].Again || again[0].Err != "" {
		t.Fatalf("again %+v", again)
	}
	want := fmt.Sprintf("Seen again in %s at fff0000", e2run.ID())
	if len(e.gh.Commented) != 1 || e.gh.Commented[0].Body != want || e.gh.Commented[0].Number != e.gh.Created[0].Number {
		t.Fatalf("comments %+v, want one %q", e.gh.Commented, want)
	}
	// Closed: a new issue.
	e.gh.Lock()
	iss := e.gh.Issues[e.gh.Created[0].Number]
	iss.State = core.IssueClosed
	e.gh.Issues[iss.Number] = iss
	e.gh.Unlock()
	third := e.file(f)
	if len(e.gh.Created) != 2 || third[0].Again || len(e.gh.Commented) != 1 {
		t.Fatalf("after closing: %+v, created %d", third, len(e.gh.Created))
	}
}

// TestFileDuplicateByLabel: with tests.tickets on, an open issue carrying the ticket label and the marker,
// which wavego has no record of, is found too.
func TestFileDuplicateByLabel(t *testing.T) {
	e := newFileEnv(t, nil)
	e.d.Cfg.Tests.Tickets = true
	f := Finding{Title: "Broken export", Area: "reports", Severity: SeverityMedium}
	e.gh.Add(core.Issue{Number: 7, Title: "[test] Broken export", Body: "text\n" + Marker(f) + "\n", Labels: []string{"wavego"}})
	got := e.file(f)
	if len(e.gh.Created) != 0 || !got[0].Again || len(e.gh.Commented) != 1 || e.gh.Commented[0].Number != 7 {
		t.Fatalf("got %+v, created %+v, comments %+v", got, e.gh.Created, e.gh.Commented)
	}
	if evs := e.filedEvents(t); len(evs) != 1 || !evs[0].Again {
		t.Errorf("events %+v", evs)
	}
}

// TestFileSameTwiceInRun: the same finding twice in one run is filed once.
func TestFileSameTwiceInRun(t *testing.T) {
	e := newFileEnv(t, nil)
	f := Finding{Title: "Login fails", Area: "auth", Severity: SeverityHigh}
	got := e.file(f, f)
	if len(e.gh.Created) != 1 || len(e.gh.Commented) != 0 || got[1].URL != got[0].URL || !got[1].Again {
		t.Fatalf("got %+v", got)
	}
}

// TestFileLabel: tests.tickets on puts the ticket label (tickets.label) on the issue; off puts none.
func TestFileLabel(t *testing.T) {
	for _, on := range []bool{false, true} {
		e := newFileEnv(t, nil)
		e.d.Cfg.Tests.Tickets = on
		e.d.Cfg.Tickets.Label = "wavego-ticket"
		e.file(Finding{Title: "x", Area: "a", Severity: SeverityLow})
		if len(e.gh.Created) != 1 {
			t.Fatalf("%v: created %+v", on, e.gh.Created)
		}
		labels := e.gh.Created[0].Labels
		if on && !slices.Equal(labels, []string{"wavego-ticket"}) || !on && len(labels) != 0 {
			t.Errorf("tests.tickets %v: labels %v", on, labels)
		}
	}
}

// TestFileJira: on a repository mapped to a Jira project, the finding becomes a Jira ticket, not a GitHub issue.
func TestFileJira(t *testing.T) {
	e := newFileEnv(t, nil)
	jira := forgetest.NewIssues("jira-account")
	e.d.Jira = jira
	got := e.file(Finding{Title: "Login fails", Area: "auth", Severity: SeverityHigh})
	if len(jira.Created) != 1 || len(e.gh.Created) != 0 || got[0].URL != jira.Created[0].URL || got[0].Err != "" {
		t.Fatalf("got %+v, jira %+v, github %+v", got, jira.Created, e.gh.Created)
	}
	if jira.Created[0].Title != "[test] Login fails" {
		t.Errorf("title %q", jira.Created[0].Title)
	}
}

// TestFileCap: at most tests.max_findings (10 by default) are filed; the rest come back with neither URL nor
// Err, listed on the page only. 0 files none.
func TestFileCap(t *testing.T) {
	e := newFileEnv(t, nil)
	var fs []Finding
	for i := range 13 {
		fs = append(fs, Finding{Title: fmt.Sprintf("finding %d", i), Area: "api", Severity: SeverityLow})
	}
	got := e.file(fs...)
	if len(e.gh.Created) != 10 {
		t.Fatalf("created %d, want 10", len(e.gh.Created))
	}
	for i, g := range got {
		if i < 10 && g.URL == "" || i >= 10 && (g.URL != "" || g.Err != "") {
			t.Errorf("%d: %+v", i, g)
		}
	}
	e = newFileEnv(t, nil)
	e.d.Cfg.Tests.MaxFindings = 0
	if got := e.file(fs[0]); len(e.gh.Created) != 0 || got[0].URL != "" || got[0].Err != "" {
		t.Errorf("max_findings 0: %+v", got)
	}
}

// TestFileFailure: a failed create is the finding's Err and a warning, and the next finding is still filed;
// no forge at all is a warning too.
func TestFileFailure(t *testing.T) {
	e := newFileEnv(t, nil)
	e.gh.Errs["CreateIssue"] = errors.New("HTTP 502")
	got := e.file(Finding{Title: "a", Area: "x", Severity: SeverityLow})
	if got[0].URL != "" || !strings.Contains(got[0].Err, "HTTP 502") || !strings.Contains(e.out.String(), "warning:") {
		t.Fatalf("got %+v; out %q", got, e.out)
	}
	if evs := e.filedEvents(t); len(evs) != 0 {
		t.Errorf("events %+v", evs)
	}
	delete(e.gh.Errs, "CreateIssue")
	if got := e.file(Finding{Title: "b", Area: "x", Severity: SeverityLow}); got[0].Err != "" || got[0].URL == "" {
		t.Errorf("after the failure: %+v", got)
	}
	e.d.Issues = nil
	if got := e.file(Finding{Title: "c", Area: "x", Severity: SeverityLow}); got[0].Err == "" {
		t.Errorf("no forge: %+v", got)
	}
}

// TestBodyEvidence: a log with backticks gets a longer fence, a binary or missing file is named, and logs past
// the body's budget are named rather than shown.
func TestBodyEvidence(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "tick.log"), []byte("a ``` b\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "bin.log"), []byte("a\x00b"), 0o644)
	var fs []string
	for i := range 8 {
		name := fmt.Sprintf("big%d.log", i)
		os.WriteFile(filepath.Join(dir, name), bytes.Repeat([]byte("x\n"), EvidenceCut), 0o644)
		fs = append(fs, name)
	}
	f := Finding{Title: "t", Area: "a", Evidence: append([]string{"tick.log", "bin.log", "missing.txt"}, fs...)}
	b := body(f, runInfo{ID: "test-1"}, dir)
	for _, want := range []string{"````text\na ``` b\n````", "`bin.log`: not readable as text", "`missing.txt`: not readable as text",
		"`big7.log`: on the wavego page of this test run (this issue shows enough logs already)", "- Test run: test-1\n"} {
		if !strings.Contains(b, want) {
			t.Errorf("body lacks %q", want)
		}
	}
	if len(b) > 60000 {
		t.Errorf("body of %d bytes", len(b))
	}
}
