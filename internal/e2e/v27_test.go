package e2e

// The end-to-end checks of v2.7: `wavego check --mem 64M` on a command that grows without end fails with the
// memory-cap line and records it in its check.finished (where a systemd user manager exists);
// WAVEGO_CHECK_MEM=0 runs a check uncapped without even trying a scope; a stored plan's `# check-mem:` header
// reaches the environment of its package and integration sessions; /api/overview filters by kind:integration
// and lists it as a kind, not a type; through `wavego mcp`, wave_resume with reload_plan takes a revised stored
// plan into a stopped run and is refused for a run of a plan folder in the repository.

import (
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/mem"
)

// userManager skips the test when this machine has no systemd user manager that can make a scope.
func userManager(t *testing.T) {
	t.Helper()
	if err := exec.Command("systemd-run", "--user", "--scope", "--quiet", "true").Run(); err != nil {
		t.Skip("no systemd user manager here (systemd-run --user --scope --quiet true fails): " + err.Error())
	}
}

// checkIn runs `wavego check` with args in the main checkout, with its package folder dir and the extra
// environment, and returns its exit, stdout, its one check.finished and its log.
func checkIn(t *testing.T, h *Harness, dir string, env []string, args ...string) (int, string, core.CheckFinishedData, string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	out, code := h.exec(h.Repo, h.Wavego, append([]string{"WAVEGO_PKG_DIR=" + dir}, env...), append([]string{"check"}, args...)...)
	evs := readEvents(t, filepath.Join(dir, "checks"))
	if len(evs) != 1 || evs[0].Type != core.EvCheckFinished {
		t.Fatalf("wavego check %q (exit %d) recorded %+v, want one check.finished\nstdout: %s\nstderr: %s", args, code, evs, out, h.Stderr)
	}
	var d core.CheckFinishedData
	if err := json.Unmarshal(evs[0].Data, &d); err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(d.Log)
	if err != nil {
		t.Fatalf("the check's log: %v", err)
	}
	return code, out, d, string(log)
}

// dropSessionCap returns out without the lines `wavego check` prints when it has no cap of its own in a limited
// memory group (v2.36): whether they come depends on where these tests run.
func dropSessionCap(out string) string {
	var b strings.Builder
	for _, line := range strings.SplitAfter(out, "\n") {
		if !strings.HasPrefix(line, "wavego check: no memory cap of its own") {
			b.WriteString(line)
		}
	}
	return b.String()
}

// TestE2EV27CheckKilledByCap: under a real 64M cap a shell that doubles a string without end is killed alone;
// the check fails with the status line of SPEC §1 C4, first in its output and in its log after what the command
// wrote, and its check.finished has OOM and the cap in bytes.
func TestE2EV27CheckKilledByCap(t *testing.T) {
	fullSet(t)
	userManager(t)
	t.Parallel()
	h := New(t)
	// The one test here that needs the machine's own user manager, and only for the scope of a check.
	h.Env = append(h.Env, mem.RuntimeDirEnv+"=")
	code, out, d, log := checkIn(t, h, filepath.Join(h.Root, "pkg"), nil,
		"--mem", "64M", "--name", "grow", "--", "sh", "-c", `echo started; x=a; while :; do x="$x$x"; done`)
	const head = "FAIL grow: killed by the memory cap of 64M after "
	const tail = "s; the command used more memory than that. Run the failing test alone to find it, or raise the cap with --mem."
	line, _, _ := strings.Cut(out, "\n") // a failing check then prints its log's tail and path
	if code == 0 || !strings.HasPrefix(line, head) || !strings.HasSuffix(line, tail) {
		t.Errorf("wavego check --mem 64M on a runaway command: exit %d, stdout %q; want the status line %q<n>%q", code, out, head, tail)
	}
	if !strings.HasPrefix(log, "started\n") || !strings.Contains(log, line) {
		t.Errorf("the log does not keep the command's output and the status line:\n%s", log)
	}
	if !d.OOM || d.OK || d.MemCap != 64<<20 {
		t.Errorf("check.finished %+v, want OOM, not ok, mem_cap %d", d, 64<<20)
	}
}

// TestE2EV27CheckMemOff: with WAVEGO_CHECK_MEM=0 a check runs uncapped and tries no scope at all: with a
// systemd-run that always fails first on PATH, its log has no "no memory cap" warning, and its check.finished
// has no cap (SPEC §1 C2). With no setting the same machine gives the C5 warning and still passes.
func TestE2EV27CheckMemOff(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.NoScopes()
	code, out, d, log := checkIn(t, h, filepath.Join(h.Root, "off"), []string{"WAVEGO_CHECK_MEM=0"}, "--name", "plain", "--", "sh", "-c", "echo ran")
	out = dropSessionCap(out)
	if code != 0 || !strings.HasPrefix(out, "ok  plain") || strings.Count(out, "\n") != 1 {
		t.Errorf("wavego check with WAVEGO_CHECK_MEM=0: exit %d, stdout %q; want one ok line", code, out)
	}
	if log != "ran\n" || d.MemCap != 0 || d.OOM || !d.OK {
		t.Errorf("WAVEGO_CHECK_MEM=0: log %q, check.finished %+v; want only the command's output and no cap", log, d)
	}

	code, out, d, log = checkIn(t, h, filepath.Join(h.Root, "default"), nil, "--name", "plain", "--", "sh", "-c", "echo ran")
	out = dropSessionCap(out)
	const warn = "wavego check: warning: no memory cap ("
	if code != 0 || !strings.HasPrefix(out, "ok  plain") || d.MemCap != 0 || !d.OK {
		t.Errorf("the default cap with no scope: exit %d, stdout %q, %+v; want an uncapped pass", code, out, d)
	}
	if strings.Count(log, warn) != 1 || !strings.Contains(log, "; the check runs uncapped\nran\n") {
		t.Errorf("the default cap with no scope: log %q, want one C5 warning then the output", log)
	}
}

// TestE2EV27CheckMemHeader: a stored plan whose RUN.tsv says `# check-mem: 2G` gives every package and
// integration session WAVEGO_CHECK_MEM=2G; a plan without the header gives them none (SPEC §1 C3).
func TestE2EV27CheckMemHeader(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noPlanInRepo(h)
	files := storedPlanFiles()
	files["RUN.tsv"] = "# check-mem: 2G\n" + files["RUN.tsv"]
	putStored(t, h, storedName, files)
	mustRun(t, h, 0, "run", storedName, "--all")
	assertFinished(t, h)
	kinds := map[string]int{}
	for _, c := range h.Calls() {
		kinds[c.Kind]++
		if got, ok := c.Env["WAVEGO_CHECK_MEM"]; !ok || got != "2G" {
			t.Errorf("the %s session %s has WAVEGO_CHECK_MEM=%q (set %v), want 2G", c.Kind, c.Script, got, ok)
		}
	}
	if kinds["package"] == 0 || kinds["integration"] == 0 {
		t.Errorf("sessions by kind %v, want packages and integrations", kinds)
	}

	plain := New(t)
	mustRun(t, plain, 0, "run", Plan, "--all")
	assertFinished(t, plain)
	for _, c := range plain.Calls() {
		if got, ok := c.Env["WAVEGO_CHECK_MEM"]; ok {
			t.Errorf("a plan without the header: the %s session %s has WAVEGO_CHECK_MEM=%q", c.Kind, c.Script, got)
		}
	}
}

// TestE2EV27KindIntegration: after a run with integration sessions and a run stopped before any, the
// Overview's facets list integration under kind and not under type, kind:integration keeps the first run only
// and -kind:integration the second, with no problem; type:integration still reads (SPEC §5).
func TestE2EV27KindIntegration(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noTriage(h)
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	h.Git("checkout", "-q", "-b", secondBranch, Base)
	for name, text := range planFiles([][]string{{"3.1"}, {"4.1"}}) {
		if name == "RUN.tsv" {
			text = strings.Replace(text, "# prefix: "+Prefix+"\n", "# prefix: "+secondPrefix+"\n", 1)
		}
		h.write(filepath.Join(h.Repo, secondPlan, name), text)
	}
	h.Git("add", "-A")
	h.Git("commit", "-q", "-m", "setup: a plan whose first package stops")
	h.Script("3.1", stoppedPkg("3.1"))
	mustRun(t, h, 1, "run", secondPlan, "--all")
	base := h.Serve()

	type overview struct {
		Q        string `json:"q"`
		Problems []any  `json:"problems"`
		Totals   struct {
			Runs int
		} `json:"totals"`
		Facets map[string][]core.FacetValue `json:"facets"`
	}
	get := func(q string) (overview, string) {
		var ov overview
		raw := getJSON(t, base+"/api/overview?range=all&q="+url.QueryEscape(q), &ov)
		if len(ov.Problems) != 0 {
			t.Errorf("q=%s has problems: %v", q, ov.Problems)
		}
		return ov, raw
	}
	all, raw := get("")
	if all.Totals.Runs != 2 {
		t.Fatalf("the unfiltered Overview counts %d runs, want 2\n%s", all.Totals.Runs, raw)
	}
	found := false
	for _, v := range all.Facets["kind"] {
		found = found || (v.Value == "integration" && v.Count == 1)
	}
	if !found {
		t.Errorf("the kind facet %+v has no integration counted once", all.Facets["kind"])
	}
	for _, v := range all.Facets["type"] {
		if v.Value == "integration" {
			t.Errorf("the type facet still lists integration: %+v", all.Facets["type"])
		}
	}
	for q, want := range map[string]int{"kind:integration": 1, "-kind:integration": 1, "type:integration": 1} {
		if ov, raw := get(q); ov.Totals.Runs != want {
			t.Errorf("q=%s counts %d runs, want %d\n%s", q, ov.Totals.Runs, want, raw)
		}
	}
}

// toolResult calls a tool through c and returns its text and whether it is an error answer.
func (c *mcpClient) toolResult(name string, args map[string]any) (string, bool) {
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
	var b strings.Builder
	for _, x := range r.Content {
		b.WriteString(x.Text)
	}
	return b.String(), r.IsError
}

// TestE2EV27ResumeReloadThroughMCP: a stored plan's run stops; wave_plan's put revises the stored plan;
// wave_resume with reload_plan answers that the plan was taken again, and the run finishes on the revised plan
// (its copy and the brief of 2.1 carry the change). A run of a plan folder in the repository is refused with
// the reason and is not resumed (SPEC §6).
func TestE2EV27ResumeReloadThroughMCP(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	noPlanInRepo(h)
	noTriage(h)
	keepTranscripts(h)
	mustRun(t, h, 0, "allow")
	h.Script("1.2", stoppedPkg("1.2"))
	putStored(t, h, storedName, storedPlanFiles())
	mustRun(t, h, 1, "run", storedName, "--all")
	st, _ := state(t, h)
	if st.Status != core.RunStopped {
		t.Fatalf("run %s (%s), want stopped\n%s", st.Status, st.Reason, dump(t, h))
	}
	files := storedPlanFiles()
	files["IMPLEMENTATION_PLAN.md"] = strings.Replace(files["IMPLEMENTATION_PLAN.md"],
		"- **Do:** write fake/2.1.txt.", "- **Do:** write fake/2.1.txt. "+reloadMark, 1)
	putStored(t, h, storedName, files)
	h.Script("1.2", []Step{{"report": "PACKAGE: 1.2\nSTATUS: done\n"}})

	mcp := startMCP(t, h)
	out, isErr := mcp.toolResult("wave_resume", map[string]any{"run": st.ID, "reload_plan": true})
	if isErr || !strings.Contains(out, "the stored plan "+storedName+" was taken again") {
		t.Fatalf("wave_resume with reload_plan answered (error %v):\n%s", isErr, out)
	}
	fs := core.Fold(waitRun(t, h, st.ID, "the end", finishedRuns(2)))
	if fs.Status != core.RunFinished {
		t.Fatalf("the resumed run is %s (%s), want finished\n%s", fs.Status, fs.Reason, dump(t, h))
	}
	dir := onlyRun(t, h)
	if b, err := os.ReadFile(filepath.Join(dir, "plan", "IMPLEMENTATION_PLAN.md")); err != nil || !strings.Contains(string(b), reloadMark) {
		t.Errorf("reload_plan did not put the revised plan into the run folder (%v)", err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "packages", "2.1", "brief.md")); err != nil || !strings.Contains(string(b), reloadMark) {
		t.Errorf("the brief of 2.1 is not built from the reloaded plan (%v)", err)
	}

	repo := New(t)
	noTriage(repo)
	mustRun(t, repo, 0, "allow")
	repo.Script("1.2", stoppedPkg("1.2"))
	mustRun(t, repo, 1, "run", Plan, "--all")
	rst, before := state(t, repo)
	out, isErr = startMCP(t, repo).toolResult("wave_resume", map[string]any{"run": rst.ID, "reload_plan": true})
	if !isErr || !strings.Contains(out, "not a stored plan") || !strings.Contains(out, Plan) {
		t.Errorf("wave_resume with reload_plan on a repository plan's run answered (error %v):\n%s", isErr, out)
	}
	if _, after := state(t, repo); len(after) != len(before) {
		t.Errorf("the refused resume changed the run: %d events, then %d", len(before), len(after))
	}
}
