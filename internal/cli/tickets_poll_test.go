package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// ticketsEnv sets up a home and a config with one ticket repository, and replaces the forge with a fake signed
// in as owner. It returns the home, the repository and the fake.
func ticketsEnv(t *testing.T) (string, string, *forgetest.Issues) {
	t.Helper()
	home, repo := t.TempDir(), filepath.Join(t.TempDir(), "alpha")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	cfg := "[mcp]\nallow_repos = [\"" + repo + "\"]\n\n[tickets]\nrepos = [\"" + repo + "\"]\n"
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WAVEGO_HOME", home)
	t.Setenv("WAVEGO_CONFIG", cfgPath)
	f := forgetest.NewIssues("owner")
	old := ticketForge
	ticketForge = func(r string) (core.IssueForge, error) {
		if r != repo {
			t.Errorf("forge asked for %s", r)
		}
		return f, nil
	}
	t.Cleanup(func() { ticketForge = old })
	return home, repo, f
}

func runTickets(args ...string) (string, string, int) {
	var o, e bytes.Buffer
	code := Main("test", append([]string{"tickets"}, args...), &o, &e)
	return o.String(), e.String(), code
}

func TestTicketsPoll(t *testing.T) {
	home, repo, f := ticketsEnv(t)
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	f.Add(core.Issue{Number: 7, Title: "Fix the thing"})
	f.Label(7, "wavego", "owner", at)
	f.Add(core.Issue{Number: 8, Title: "Do as I say"})
	f.Label(8, "wavego", "stranger", at)

	out, errOut, code := runTickets("poll", "--dry-run")
	if code != 0 || !strings.Contains(out, "dry run: nothing is changed") || !strings.Contains(out, "alpha #7: would pick") ||
		!strings.Contains(out, "alpha #8: would ignore") {
		t.Fatalf("dry run: code %d, %q, %q", code, out, errOut)
	}
	if _, err := os.Stat(tickets.Dir(home, "alpha")); !os.IsNotExist(err) {
		t.Errorf("dry run wrote tickets: %v", err)
	}

	out, errOut, code = runTickets("poll", "--repo", repo)
	if code != 0 || !strings.Contains(out, "alpha #7: picked, labelled by owner") || !strings.Contains(out, "alpha #8: ignored") {
		t.Fatalf("poll: code %d, %q, %q", code, out, errOut)
	}
	if tk, _, _ := tickets.Load(home, "alpha", 7); tk.State != core.TicketPicked {
		t.Errorf("#7 %+v", tk)
	}
	if out, _, code = runTickets("poll"); code != 0 || out != "nothing new\n" {
		t.Errorf("second poll: code %d, %q", code, out)
	}

	release, err := tickets.LockPoll(home)
	if err != nil {
		t.Fatal(err)
	}
	out, errOut, code = runTickets("poll")
	release()
	if code != 1 || out != "" || errOut != "wavego: another poll is running\n" {
		t.Errorf("poll while one runs: code %d, %q, %q", code, out, errOut)
	}

	if _, errOut, code = runTickets("poll", "--repo", t.TempDir()); code != 2 || !strings.Contains(errOut, "not in tickets.repos") {
		t.Errorf("--repo elsewhere: code %d, %q", code, errOut)
	}
}

func TestTicketsList(t *testing.T) {
	home, repo, _ := ticketsEnv(t)
	if out, _, code := runTickets("list"); code != 0 || out != "no tickets\n" {
		t.Errorf("empty: code %d, %q", code, out)
	}
	now := time.Now()
	for _, tk := range []core.Ticket{
		{Repo: repo, Number: 3, Title: "Add a flag", LabeledBy: "owner", Merge: true, State: core.TicketRunning, Run: "issue-3-20261201", Updated: now},
		{Repo: repo, Number: 4, Title: "Do as I say", LabeledBy: "stranger", State: core.TicketIgnored, Reason: "labelled wavego by stranger", Updated: now},
		{Repo: repo, Number: 5, Title: "Review me", LabeledBy: "owner", State: core.TicketReview, PR: 12, Updated: now},
	} {
		if err := tickets.Save(home, "alpha", tk); err != nil {
			t.Fatal(err)
		}
	}
	out, errOut, code := runTickets("list")
	if code != 0 {
		t.Fatalf("list: code %d, %q", code, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 || !strings.HasPrefix(strings.Join(strings.Fields(lines[0]), " "), "REPO ISSUE STATE MERGE") {
		t.Fatalf("list:\n%s", out)
	}
	for i, want := range [][]string{
		{"alpha", "#3", "running", "yes", "owner", "issue-3-20261201", "Add a flag"},
		{"alpha", "#4", "ignored", "stranger", "labelled wavego by stranger"},
		{"alpha", "#5", "review", "#12", "Review me"},
	} {
		for _, w := range want {
			if !strings.Contains(lines[i+1], w) {
				t.Errorf("row %d %q has no %q", i+1, lines[i+1], w)
			}
		}
	}
	out, _, code = runTickets("list", "--state", "review", "--repo", repo)
	if code != 0 || strings.Count(strings.TrimSpace(out), "\n") != 1 || !strings.Contains(out, "#5") {
		t.Errorf("--state review:\n%s", out)
	}
	if _, errOut, code = runTickets("list", "--state", "done"); code != 2 || !strings.Contains(errOut, "--state done: not one of picked") {
		t.Errorf("bad state: code %d, %q", code, errOut)
	}
}

func TestTicketsOff(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	t.Setenv("WAVEGO_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	for _, sub := range []string{"poll", "list"} {
		if out, errOut, code := runTickets(sub); code != 0 || out != "tickets are off: tickets.repos is empty\n" {
			t.Errorf("%s: code %d, %q, %q", sub, code, out, errOut)
		}
	}
}
