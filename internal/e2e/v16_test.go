package e2e

// The end-to-end scenarios of docs/v1.6/SPEC.md: after a two-batch run whose sessions run `wavego check`, the
// run page's timeline has a row per package and integration and spans for the checks; Compare shows that run
// and a second one; the Overview has the insights charts; `wavego mcp` answers wave_report with the summary
// and wave_status with each batch's integration; `wavego report --summary` prints the summary. Three
// `wavego check` started together with check.max = 1 run one after another and record their waits. A land
// with the owner's say-so says so in its dry run, and lands two stacked pull requests, re-pointing the upper
// one. `wavego doctor` has a checks line.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// checkingSessions makes every session of the harness run `wavego check --name probe -- true` before it is
// fakeclaude, so each package and integration records one check.
func checkingSessions(h *Harness) {
	h.T.Helper()
	wrapper := filepath.Join(h.Root, "claude-checking")
	h.WriteExecutable(wrapper, []byte(`#!/bin/sh
if [ -n "$WAVEGO_PKG" ]; then
	wavego check --name probe -- true >/dev/null 2>&1
fi
exec "`+h.Fakeclaude+`" "$@"
`))
	h.Env = append(h.Env, "WAVE_CLAUDE="+wrapper) // the last value of a key wins
}

// Another plan on its own branch, for a second run whose package 1.1 matches the first run's.
const (
	secondPrefix = "e2g"
	secondPlan   = "docs/e2g"
	secondBranch = "feat/" + secondPrefix
)

// secondRun commits a one-batch plan (1.1 and 3.1) on secondBranch, runs it there to the end and returns its id.
func secondRun(t *testing.T, h *Harness, first string) string {
	t.Helper()
	h.Git("checkout", "-q", "-b", secondBranch, Base)
	for name, text := range planFiles([][]string{{"1.1", "3.1"}}) {
		if name == "RUN.tsv" {
			text = strings.Replace(text, "# prefix: "+Prefix+"\n", "# prefix: "+secondPrefix+"\n", 1)
		}
		h.write(filepath.Join(h.Repo, secondPlan, name), text)
	}
	h.Git("add", "-A")
	h.Git("commit", "-q", "-m", "setup: a second plan")
	mustRun(t, h, 0, "run", secondPlan, "--all")
	for _, dir := range runDirs(h) {
		if id := filepath.Base(dir); id != first {
			if st := core.Fold(readEvents(t, dir)); st.Status != core.RunFinished {
				t.Fatalf("the second run is %s (%s)\n%s", st.Status, st.Reason, dump(t, h))
			}
			return id
		}
	}
	t.Fatalf("no second run in the store\n%s", dump(t, h))
	return ""
}

// TestE2ETimelineCompareInsightsTools: one two-batch run whose sessions each run a check, and a second run.
// The timeline fragment has a row per package and integration, its JSON a checking span in each row; Compare
// shows both runs and matches 1.1; the Overview has the insights; the chat tools and `wavego report --summary`
// give the summary and the integration state of each batch.
func TestE2ETimelineCompareInsightsTools(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	checkingSessions(h)
	for _, b := range Batches {
		for _, p := range b {
			h.Script(p, costedPkg(p))
		}
	}
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	st, _ := state(t, h)
	first := st.ID
	second := secondRun(t, h, first)
	base := h.Serve()

	// The timeline: a row per package and integration, in batch order, each with its check.
	rows := []string{"1.1", "1.2", "batch-1", "2.1", "batch-2"}
	code, _, frag := Get(t, base+"/runs/"+first+"/timeline")
	if code != http.StatusOK || strings.Count(frag, `<g class="row">`) != len(rows) {
		t.Errorf("GET /runs/%s/timeline: %d with %d rows, want 200 with %d\n%s", first, code,
			strings.Count(frag, `<g class="row">`), len(rows), frag)
	}
	for _, p := range []string{"1.1", "1.2", "2.1"} {
		if !strings.Contains(frag, `href="/runs/`+first+`/`+p+`"`) {
			t.Errorf("the timeline does not link %s to its page", p)
		}
	}
	var tl struct {
		Timeline core.Timeline `json:"timeline"`
		Forecast core.Forecast `json:"forecast"`
	}
	raw := getJSON(t, base+"/api/runs/"+first+"/timeline", &tl)
	var got []string
	for _, r := range tl.Timeline.Rows {
		got = append(got, string(r.Pkg))
		checked := false
		for _, s := range r.Spans {
			checked = checked || (s.State == "checking" && s.Label == "probe" && s.OK)
		}
		if !checked {
			t.Errorf("row %s has no passed checking span named probe: %+v", r.Pkg, r.Spans)
		}
	}
	if strings.Join(got, " ") != strings.Join(rows, " ") {
		t.Errorf("timeline rows %q, want %q\n%s", got, rows, raw)
	}
	if tl.Timeline.Active || tl.Timeline.Wall <= 0 || tl.Timeline.Sessions <= 0 || tl.Timeline.MaxAtOnce < 1 {
		t.Errorf("timeline totals %+v, want an ended run with wall and session time", tl.Timeline)
	}

	// Compare: both runs, 1.1 matched, the others only in one of them.
	if code, _, body := Get(t, base+"/compare?a="+first+"&b="+second); code != http.StatusOK ||
		!strings.Contains(body, first) || !strings.Contains(body, second) {
		t.Errorf("GET /compare: %d, want 200 naming %s and %s\n%s", code, first, second, body)
	}
	var cmp struct {
		A, B     struct{ ID string }
		Packages []struct {
			ID   string          `json:"id"`
			RawA json.RawMessage `json:"a"`
			RawB json.RawMessage `json:"b"`
		} `json:"packages"`
	}
	raw = getJSON(t, base+"/api/compare?a="+first+"&b="+second, &cmp)
	if cmp.A.ID != first || cmp.B.ID != second {
		t.Errorf("compare a %q b %q, want %s and %s\n%s", cmp.A.ID, cmp.B.ID, first, second, raw)
	}
	sides := map[string]string{}
	for _, p := range cmp.Packages {
		side := ""
		if len(p.RawA) > 0 && string(p.RawA) != "null" {
			side += "a"
		}
		if len(p.RawB) > 0 && string(p.RawB) != "null" {
			side += "b"
		}
		sides[p.ID] = side
	}
	for id, want := range map[string]string{"1.1": "ab", "1.2": "a", "2.1": "a", "3.1": "b"} {
		if sides[id] != want {
			t.Errorf("compare package %s in %q, want %q\n%s", id, sides[id], want, raw)
		}
	}

	// The Overview's insights: the charts on the page and in its JSON, with their cards.
	_, _, page := Get(t, base+"/overview?range=all")
	var ov struct {
		Cards  []struct{ ID string } `json:"cards"`
		Charts []struct{ ID string } `json:"charts"`
	}
	raw = getJSON(t, base+"/api/overview?range=all", &ov)
	ids := map[string]bool{}
	for _, c := range ov.Charts {
		ids["chart "+c.ID] = true
	}
	for _, c := range ov.Cards {
		ids["card "+c.ID] = true
	}
	for _, c := range []string{"accuracy-cost", "accuracy-duration", "causes", "rework", "parallel"} {
		if !ids["chart "+c] || !strings.Contains(page, `id="chart-`+c+`"`) {
			t.Errorf("the Overview lacks the chart %s\n%s", c, raw)
		}
	}
	for _, c := range []string{"forecast-error", "rework", "speedup", "cache"} {
		if !ids["card "+c] {
			t.Errorf("the Overview lacks the card %s\n%s", c, raw)
		}
	}

	// The chat tools: the summary by default, the whole report with full, the integration of each batch.
	mustRun(t, h, 0, "allow")
	c := startMCP(t, h)
	sum := c.tool("wave_report", map[string]any{"run": first})
	for _, want := range []string{"# Run summary: " + first, "## Packages", "## Totals", "## Questions for a person", "## Left to do", "\nReports: "} {
		if !strings.Contains(sum, want) {
			t.Errorf("wave_report lacks %q:\n%s", want, sum)
		}
	}
	if full := c.tool("wave_report", map[string]any{"run": first, "full": true}); strings.Contains(full, "# Run summary:") || len(full) <= len(sum)/2 {
		t.Errorf("wave_report with full gave the summary:\n%s", full)
	}
	var status any
	text := c.tool("wave_status", map[string]any{"run": first})
	if err := json.Unmarshal([]byte(text), &status); err != nil {
		t.Fatalf("wave_status is not JSON: %v\n%s", err, text)
	}
	if got := integrations(status); strings.Join(got, " ") != "done done" {
		t.Errorf("wave_status gives the integrations %q, want done for both batches\n%s", got, text)
	}

	// `wavego report --summary` prints the same summary.
	out := mustRun(t, h, 0, "report", first, "--summary")
	if !strings.Contains(out, "# Run summary: "+first) || !strings.Contains(out, "## Packages") {
		t.Errorf("wavego report --summary:\n%s", out)
	}
}

// integrations collects every "integration" value of a decoded JSON document, in order.
func integrations(v any) []string {
	var out []string
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if s, ok := x[k].(string); ok && k == "integration" {
				out = append(out, s)
			} else {
				out = append(out, integrations(x[k])...)
			}
		}
	case []any:
		for _, e := range x {
			out = append(out, integrations(e)...)
		}
	}
	return out
}

// TestE2EChecksOneAtATime: with check.max = 1 three `wavego check` started together run one after another,
// and the two that waited record their wait in their check.finished.
func TestE2EChecksOneAtATime(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.EditConfig("[notify]\n", "[check]\nmax = 1\n\n[notify]\n")
	marks := filepath.Join(h.Root, "marks")
	const hold = 400 * time.Millisecond
	var wg sync.WaitGroup
	outs := make([]string, 3)
	codes := make([]int, 3)
	for i := range 3 {
		dir := filepath.Join(h.Root, fmt.Sprintf("pkg-%d", i))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			script := fmt.Sprintf("echo start >> %q; sleep %.1f; echo end >> %q", marks, hold.Seconds(), marks)
			cmd := exec.Command(h.Wavego, "check", "--name", fmt.Sprintf("slow-%d", i), "--", "sh", "-c", script)
			cmd.Dir = h.Repo
			cmd.Env = append(append([]string{}, h.Env...), "WAVEGO_PKG_DIR="+dir)
			out, err := cmd.CombinedOutput()
			outs[i] = dropSessionCap(string(out))
			if ee, ok := err.(*exec.ExitError); ok {
				codes[i] = ee.ExitCode()
			} else if err != nil {
				codes[i] = -1
			}
		}()
	}
	wg.Wait()
	for i := range 3 {
		if codes[i] != 0 || strings.Count(outs[i], "\n") != 1 || !strings.HasPrefix(outs[i], "ok  slow-") {
			t.Errorf("check %d: exit %d, want 0 and one line:\n%s", i, codes[i], outs[i])
		}
	}
	b, err := os.ReadFile(marks)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(b)); strings.Join(got, " ") != "start end start end start end" {
		t.Errorf("the checks overlapped: %q", got)
	}
	var waits []time.Duration
	for i := range 3 {
		evs := readEvents(t, filepath.Join(h.Root, fmt.Sprintf("pkg-%d", i), "checks"))
		if len(evs) != 1 || evs[0].Type != core.EvCheckFinished {
			t.Fatalf("check %d recorded %+v, want one check.finished", i, evs)
		}
		var d core.CheckFinishedData
		if err := json.Unmarshal(evs[0].Data, &d); err != nil {
			t.Fatal(err)
		}
		waits = append(waits, time.Duration(d.WaitMS)*time.Millisecond)
	}
	sort.Slice(waits, func(i, j int) bool { return waits[i] < waits[j] })
	if waits[0] >= hold || waits[1] < hold*3/4 || waits[2] < 2*hold*3/4 {
		t.Errorf("waits %v: want one that did not wait, then about %v and %v", waits, hold, 2*hold)
	}
}

// TestE2ELandReviewedDryRun: with the owner's say-so the dry run of a pull request nobody answered on GitHub
// reads "answer: reviewed (say-so)" and would merge it; a change request on GitHub still wins.
func TestE2ELandReviewedDryRun(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	fiveOutcomes(h, f)
	out := mustRun(t, h, 0, "land", "--all", "--reviewed", "--dry-run")
	one := section(out, "#1 Not reviewed")
	if !strings.Contains(one, "answer: reviewed (say-so)") || !strings.Contains(one, "merge (squash") {
		t.Errorf("#1 in the dry run with --reviewed, want the say-so and a merge:\n%s", out)
	}
	if five := section(out, "#5 Changes requested"); !strings.Contains(five, "answer: changes requested") {
		t.Errorf("#5 in the dry run with --reviewed, want the change request to win:\n%s", out)
	}
	if cs := f.Changes(); len(cs) != 0 || len(runDirs(h)) != 0 {
		t.Errorf("the dry run changed something: %+v, %d run(s)", cs, len(runDirs(h)))
	}
}

// section is the part of a dry run's output from the line starting with head to the next pull request's.
func section(out, head string) string {
	i := strings.Index(out, head)
	if i < 0 {
		return ""
	}
	rest := out[i+len(head):]
	if j := strings.Index(rest, "\n#"); j >= 0 {
		rest = rest[:j]
	}
	return head + rest
}

// TestE2ELandReviewedStack: two stacked pull requests nobody answered, landed with the owner's say-so: the
// lower one is merged, the upper one re-pointed to where it went (land.retargeted) and merged too.
func TestE2ELandReviewedStack(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	f.Branch("feat/demo-a", Base, "a.txt")
	f.Branch("feat/demo-b", "origin/feat/demo-a", "b.txt")
	f.PR(GHPR{Number: 1, Title: "Upper", Author: Login, Head: "feat/demo-b", Base: "feat/demo-a", PushedAt: pushedAt})
	f.PR(GHPR{Number: 2, Title: "Lower", Author: Login, Head: "feat/demo-a", Base: Base, PushedAt: pushedAt})

	out := mustRun(t, h, 0, "land", "--all", "--reviewed")
	_, evs := state(t, h)
	v := verdicts(t, evs)
	if v["pr-1"].Verdict != core.VerdictMerged || v["pr-2"].Verdict != core.VerdictMerged {
		t.Fatalf("verdicts %+v, want both merged\n%s\n%s", v, out, dump(t, h))
	}
	ms := changesOf(f.Changes(), "merge")
	if len(ms) != 2 || ms[0].Number != 2 || ms[1].Number != 1 {
		t.Errorf("merges %+v, want the lower #2, then the upper #1", ms)
	}
	if sb := changesOf(f.Changes(), "set_base"); len(sb) != 1 || sb[0].Number != 1 {
		t.Errorf("re-points %+v, want one of #1", sb)
	}
	if p := f.ReadPR(1); p.Base != Base {
		t.Errorf("#1 targets %s, want %s", p.Base, Base)
	}
	var re []core.LandRetargetedData
	for _, e := range evs {
		if e.Type == core.EvLandRetargeted {
			var d core.LandRetargetedData
			if err := json.Unmarshal(e.Data, &d); err != nil {
				t.Fatal(err)
			}
			re = append(re, d)
		}
	}
	if len(re) != 1 || re[0] != (core.LandRetargetedData{PR: 1, From: "feat/demo-a", To: Base}) {
		t.Errorf("land.retargeted %+v, want #1 from feat/demo-a to %s", re, Base)
	}
	if len(h.Calls()) != 0 {
		t.Errorf("pull requests without comments started %d session(s)", len(h.Calls()))
	}
}

// TestE2EDoctorChecks: `wavego doctor` has a checks line with the slots, the niceness and the cores of the
// config it reads.
func TestE2EDoctorChecks(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.EditConfig("[notify]\n", "[check]\nmax = 3\nnice = 7\nprocs = 5\n\n[notify]\n")
	out, _ := h.Run("doctor")
	var line string
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) > 1 && f[1] == "checks" {
			line = l
		}
	}
	for _, want := range []string{"ok ", "at most 3 check(s) at once", "0 of the slots in use now", "niceness 7", "5 of "} {
		if !strings.Contains(line, want) {
			t.Errorf("doctor's checks line %q lacks %q\n%s", line, want, out)
		}
	}
}

// TestDocsV16: the skill tells a planner to give packages the fast check set and integrations the full one,
// names the check limits, the timeline, forecast, Compare and insights, the changed tools, and when a chat may
// pass `reviewed`; the README and docs/MCP.md name the same.
func TestDocsV16(t *testing.T) {
	fullSet(t)
	t.Parallel()
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(moduleRoot(), rel))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(string(b)), " ") // lines joined, so a phrase may wrap
	}
	for rel, wants := range map[string][]string{
		"skills/wavego/SKILL.md": {"**Packages get the fast set**", "`make check`", "**Integrations get the full set**",
			"`make check-full`", "`check.max`", "`check.nice`", "`check.procs`", "--no-slot", "**timeline**", "**forecast**",
			"**Compare**", "insights", "`integration`", "`forecast_reason`", "`full: true`", "`class`",
			"pass `reviewed: true` when the user asked in this conversation to land those pull requests",
			"answer: reviewed (say-so)", "re-pointed"},
		"README.md": {"`make check-full`", "check.max", "check.nice", "check.procs", "--no-slot", "**Timeline**",
			"**Forecast**", "**Compare**", "why runs stop", "--reviewed", "answer: reviewed (say-so)", "re-pointed",
			"report --summary", "`checks` line"},
		"docs/MCP.md": {"`forecast_reason`", "`integration`", "`full`", "`class`", "`reviewed`",
			"A chat passes it when the owner asked in that conversation to land those pull requests, whether or not they reviewed them, and never on its own"},
	} {
		text := read(rel)
		if rel == "README.md" { // the reference moved out of the README (v2.10)
			for _, d := range []string{"COMMANDS", "PAGE", "SETTINGS", "LANDING"} {
				text += " " + read("docs/"+d+".md")
			}
		}
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not say %q", rel, want)
			}
		}
	}
}
