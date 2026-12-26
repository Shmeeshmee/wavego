package e2e

// The end-to-end tests of v2.20 (a turn budget per package and the inlined files a session never used), with
// the real binary: a package with `turns 5` and the default margin 1.5 is stopped past 8 turns and resumed with
// the wrap-up prompt, and its pages show the numbers (SPEC B1, B2, B3); its brief's inlined file it never
// touched is recorded unused (SPEC U1); wave_plan put and the dry run warn about an oversized package (SPEC B1).

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/budget"
	"github.com/Shmeeshmee/wavego/internal/core"
)

const (
	usedFile   = "src/used.go"   // inlined into 1.1's brief, and read on every turn
	unusedFile = "src/unused.go" // inlined into 1.1's brief, and never touched
)

// withTurns gives the packages of files' RUN.tsv a turns column with the given values ("" for none).
func withTurns(t *testing.T, files map[string]string, turns map[string]string) {
	t.Helper()
	tsv := files["RUN.tsv"]
	header := "# package\ttickets\ttitle\thold\n"
	if !strings.Contains(tsv, header) {
		t.Fatalf("RUN.tsv has no header %q:\n%s", header, tsv)
	}
	tsv = strings.Replace(tsv, header, "# package\ttickets\ttitle\thold\tturns\n", 1)
	for id, n := range turns {
		row := id + "\t-\tPackage " + id + "\t\n"
		if !strings.Contains(tsv, row) {
			t.Fatalf("RUN.tsv has no row for %s:\n%s", id, tsv)
		}
		tsv = strings.Replace(tsv, row, id+"\t-\tPackage "+id+"\t-\t"+n+"\n", 1)
	}
	files["RUN.tsv"] = tsv
}

// budgetPlan puts a one-package plan on Feature: 1.1 has `turns 5` and reads two small files of the
// repository, which its brief inlines.
func budgetPlan(t *testing.T, h *Harness) {
	t.Helper()
	files := planFiles([][]string{{"1.1"}})
	withTurns(t, files, map[string]string{"1.1": "5"})
	files["IMPLEMENTATION_PLAN.md"] = strings.Replace(files["IMPLEMENTATION_PLAN.md"],
		"- **Do:** write fake/1.1.txt.", "- **Reads:** `"+usedFile+"`; `"+unusedFile+"`\n- **Do:** write fake/1.1.txt.", 1)
	for name, text := range files {
		h.write(filepath.Join(h.Repo, Plan, name), text)
	}
	h.write(filepath.Join(h.Repo, usedFile), "package src\n\n// Used is read by the package.\nfunc Used() {}\n")
	h.write(filepath.Join(h.Repo, unusedFile), "package src\n\n// Unused is never read by the package.\nfunc Unused() {}\n")
	h.Git("add", "-A")
	h.Git("commit", "-q", "-m", "setup: a plan with a turn budget")
}

// historyPkgs reads the packages of every line of the store's history.jsonl, by package id.
func historyPkgs(t *testing.T, h *Harness) map[string]struct{ InlinedUsed, InlinedUnused []string } {
	t.Helper()
	f, err := os.Open(filepath.Join(h.Home, "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := map[string]struct{ InlinedUsed, InlinedUnused []string }{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var l struct {
			Packages []struct {
				ID                         string
				InlinedUsed, InlinedUnused []string
			} `json:"packages"`
		}
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatalf("history.jsonl: %v", err)
		}
		for _, p := range l.Packages {
			out[p.ID] = struct{ InlinedUsed, InlinedUnused []string }{p.InlinedUsed, p.InlinedUnused}
		}
	}
	return out
}

var runRowTurns = regexp.MustCompile(`turns (\d+) / budget 5<`)

// TestE2EV220WrapUpAndUnusedInlined: package 1.1 has `turns 5` and takes 40 turns reading usedFile; with the
// margin 1.5 wavego stops it past 8 turns, once, and resumes the same session with the wrap-up prompt, which
// finishes the package. pkg.queued carries the budget from the column; the run and package pages show turns
// against the budget and the wrap-up. unusedFile, inlined and never touched, is recorded unused in
// pkg.finalized, in the history and on the pages; usedFile is recorded used.
func TestE2EV220WrapUpAndUnusedInlined(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.EditConfig("[run]\n", "[run]\nturn_budget_margin = 1.5\n")
	budgetPlan(t, h)
	h.Script("1.1", []Step{
		{"turns": 40, "files": []string{usedFile}, "ms": 250},
		{"write": "fake/1.1.txt", "text": "not reached\n"},
		{"commit": Prefix + "(1.1): not reached"},
		{"report": "PACKAGE: 1.1\nSTATUS: done\n"},
	})
	h.Script("1.1.resume", []Step{
		{"record_prompt": "1.1.resumed.md"},
		{"write": "fake/1.1.txt", "text": "wrapped up\n"},
		{"commit": Prefix + "(1.1): wrap up"},
		{"report": "PACKAGE: 1.1\nSTATUS: done\n"},
	})
	mustRun(t, h, 0, "run", Plan, "--all")
	st, evs := state(t, h)
	if st.Status != core.RunFinished {
		t.Fatalf("run %s (%s), want finished\n%s", st.Status, st.Reason, dump(t, h))
	}

	// The budget, from the turns column.
	queued := eventsOf[core.PkgQueuedData](t, pkgEvents(evs, "1.1"), core.EvPkgQueued)
	if len(queued) == 0 || queued[0].TurnBudget != 5 || queued[0].TurnBudgetSource != budget.SourceColumn {
		t.Fatalf("pkg.queued of 1.1: %+v, want turn budget 5 from the column\n%s", queued, dump(t, h))
	}

	// One wrap-up, past 5 × 1.5 turns and before the 40 turns of the script.
	wraps := eventsOf[core.PkgWrapUpData](t, pkgEvents(evs, "1.1"), core.EvPkgWrapUp)
	if len(wraps) != 1 {
		t.Fatalf("%d pkg.wrapup events for 1.1, want 1\n%s", len(wraps), dump(t, h))
	}
	if w := wraps[0]; w.Budget != 5 || w.Turns < 8 || w.Turns >= 40 {
		t.Errorf("pkg.wrapup %+v, want budget 5 and turns from 8, before the script's 40", w)
	}

	// The same session resumed with the wrap-up prompt.
	var sessions []Call
	for _, c := range h.Calls() {
		if c.Script == "1.1" {
			sessions = append(sessions, c)
		}
	}
	if len(sessions) != 2 {
		t.Fatalf("%d sessions of 1.1, want 2 (the first and its wrap-up resume)", len(sessions))
	}
	if sessions[0].SessionID == "" || sessions[1].Resume != sessions[0].SessionID {
		t.Errorf("the second session resumes %q, want the first one's %q", sessions[1].Resume, sessions[0].SessionID)
	}
	if !strings.Contains(sessions[1].Prompt, budget.WrapUpPrompt) {
		t.Errorf("the resumed session's prompt has no wrap-up prompt:\n%s", sessions[1].Prompt)
	}
	if b, err := os.ReadFile(filepath.Join(h.FakeDir, "1.1.resumed.md")); err != nil || !strings.Contains(string(b), budget.WrapUpPrompt) {
		t.Errorf("the resumed session was told %q (%v), want the wrap-up prompt", b, err)
	}
	if p := pkgState(st, "1.1"); p == nil || p.Status != core.PkgDone {
		t.Errorf("1.1 is %+v, want done: a wrap-up is not a failure", p)
	}
	if got := h.Git("show", Feature+":fake/1.1.txt"); got != "wrapped up" {
		t.Errorf("fake/1.1.txt on %s is %q, want the wrap-up's commit", Feature, got)
	}

	// The inlined file never touched is unused, the one read on every turn used.
	fin := eventsOf[core.PkgFinalizedData](t, pkgEvents(evs, "1.1"), core.EvPkgFinalized)
	if len(fin) != 1 || !slices.Equal(fin[0].InlinedUsed, []string{usedFile}) || !slices.Equal(fin[0].InlinedUnused, []string{unusedFile}) {
		t.Fatalf("pkg.finalized of 1.1: %+v, want %s used and %s unused\n%s", fin, usedFile, unusedFile, dump(t, h))
	}
	hp, ok := historyPkgs(t, h)["1.1"]
	if !ok || !slices.Equal(hp.InlinedUsed, []string{usedFile}) || !slices.Equal(hp.InlinedUnused, []string{unusedFile}) {
		t.Errorf("history of 1.1: %+v (found %v), want %s used and %s unused", hp, ok, usedFile, unusedFile)
	}

	// The pages.
	base := h.Serve()
	_, _, run := Get(t, base+"/runs/"+st.ID)
	m := runRowTurns.FindStringSubmatch(run)
	if m == nil {
		t.Fatalf("the run page has no \"turns N / budget 5\" for 1.1:\n%s", run)
	}
	if n, _ := strconv.Atoi(m[1]); n < 8 {
		t.Errorf("the run page shows turns %d / budget 5, want at least 8", n)
	}
	for _, want := range []string{`class="mark wrapped-up"`, `data-card="unused-inlined"`} {
		if !strings.Contains(run, want) {
			t.Errorf("the run page has no %s", want)
		}
	}
	_, _, pkg := Get(t, base+"/runs/"+st.ID+"/1.1")
	for _, want := range []string{`class="turn-budget`, "5 turns", `class="wrap-up"`, `Inlined and never used <span class="tally">1</span>`,
		`<ul class="inlined-unused"><li><code>` + unusedFile + `</code>`} {
		if !strings.Contains(pkg, want) {
			t.Errorf("the package page has no %q", want)
		}
	}
	if strings.Contains(pkg, `<li><code>`+usedFile+`</code> <span class="why">`) {
		t.Errorf("the package page lists %s as never used", usedFile)
	}
}

// pkgEvents returns the events of package id.
func pkgEvents(evs []core.Event, id string) []core.Event {
	var out []core.Event
	for _, e := range evs {
		if string(e.Pkg) == id {
			out = append(out, e)
		}
	}
	return out
}

// TestE2EV220TooBigWarning: a package of `turns 85`, over the default run.turn_too_big of 60, is warned about by
// wave_plan put, which still stores the plan, and by the dry run; the package of `turns 5` is not.
func TestE2EV220TooBigWarning(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	const want = "package 1.2: about 85 turns (budget source: the turns column); split it so each part finishes in about 40"

	files := storedPlanFiles()
	withTurns(t, files, map[string]string{"1.1": "5", "1.2": "85"})
	mustRun(t, h, 0, "allow")
	mcp := startMCP(t, h)
	out := mcp.tool("wave_plan", map[string]any{"action": "put", "repo": h.Repo, "name": storedName, "files": files})
	var put struct {
		Stored   bool     `json:"stored"`
		Warnings []string `json:"warnings"`
		Turns    []string `json:"turns"`
	}
	if err := json.Unmarshal([]byte(out), &put); err != nil || !put.Stored {
		t.Fatalf("wave_plan put answered %s (%v), want the plan stored", out, err)
	}
	if !slices.Contains(put.Warnings, want) {
		t.Errorf("wave_plan put warned %q, want %q", put.Warnings, want)
	}
	for _, w := range put.Warnings {
		if strings.HasPrefix(w, "package 1.1:") {
			t.Errorf("wave_plan put warned about 1.1, which is within its budget: %s", w)
		}
	}
	if !slices.Contains(put.Turns, "package 1.1: about 5 turns (budget source: the turns column)") {
		t.Errorf("wave_plan put lists the budgets %q, want 1.1's 5 turns from the column", put.Turns)
	}

	repo := planFiles(Batches)
	withTurns(t, repo, map[string]string{"1.1": "5", "1.2": "85"})
	h.write(filepath.Join(h.Repo, Plan, "RUN.tsv"), repo["RUN.tsv"])
	h.Git("add", "-A")
	h.Git("commit", "-q", "-m", "e2e: turns column")
	dry := mustRun(t, h, 0, "run", Plan, "--all", "--dry-run")
	if !strings.Contains(dry, "warning: "+want) {
		t.Errorf("the dry run does not warn %q:\n%s", want, dry)
	}
	if strings.Contains(dry, "warning: package 1.1:") {
		t.Errorf("the dry run warns about 1.1:\n%s", dry)
	}
	if len(runDirs(h)) != 0 {
		t.Errorf("the dry run started a run")
	}
}
