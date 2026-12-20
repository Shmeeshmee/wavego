package e2e

// The end-to-end scenarios of docs/DESIGN.md ("Purge"): purge after a finished run and none after a stopped one,
// the refusal of a second run and --replace, the MCP flag, no database in the store, the dependency list, and
// the supervisor's heap over a sixteen-package run.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// transcripts are the session files the purge removes from a finished run's folder (SPEC §7 point 3).
var transcripts = []string{"stream.jsonl", "stderr.log", "brief.md", "prompt.txt", "mem.jsonl"}

// sessionDirs are the package and batch folders of a run folder.
func sessionDirs(t *testing.T, run string) []string {
	t.Helper()
	var dirs []string
	for _, pat := range []string{"packages/*", "batches/*"} {
		m, err := filepath.Glob(filepath.Join(run, pat))
		if err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, m...)
	}
	if len(dirs) == 0 {
		t.Fatalf("no package or batch folder in %s", run)
	}
	return dirs
}

// dbFiles lists the *.db files under dir.
func dbFiles(dir string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".db") {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// wtBranches lists the wt/<prefix>/* branches of the repository.
func wtBranches(h *Harness) string {
	return h.Git("branch", "--list", "wt/"+Prefix+"/*", "--format=%(refname:short)")
}

// purgeDone returns the data of the run's purge.done events.
func purgeDone(t *testing.T, evs []core.Event) []core.PurgeDoneData {
	t.Helper()
	var out []core.PurgeDoneData
	for _, e := range evs {
		var d core.PurgeDoneData
		if e.Type == core.EvPurgeDone {
			if err := e.Decode(&d); err != nil {
				t.Fatal(err)
			}
			out = append(out, d)
		}
	}
	return out
}

// TestE2EFinishedRunIsPurged: a finished run archives and removes the plan folder in one commit, deletes its
// merged wt/ branches and the session files, keeps reports and events, says where the archive is, writes
// purge.done, and leaves no *.db file in the store.
func TestE2EFinishedRunIsPurged(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	run := onlyRun(t, h)
	_, evs := state(t, h)

	if out := h.Git("ls-tree", "--name-only", Feature, Plan); out != "" {
		t.Errorf("the plan folder is still on %s: %q", Feature, out)
	}
	subject := h.Git("log", "-1", "--format=%s", "--grep", "(purge)", Feature)
	if subject != Prefix+"(purge): remove "+Plan {
		t.Errorf("purge commit %q, want %q", subject, Prefix+"(purge): remove "+Plan)
	}
	if b, err := os.ReadFile(filepath.Join(run, "plan", "RUN.tsv")); err != nil || !strings.Contains(string(b), "# prefix: "+Prefix) {
		t.Errorf("the plan archive has no RUN.tsv: %v", err)
	}
	if b := wtBranches(h); b != "" {
		t.Errorf("wt/ branches left after a finished run:\n%s", b)
	}
	for _, dir := range sessionDirs(t, run) {
		for _, f := range transcripts {
			if _, err := os.Stat(filepath.Join(dir, f)); !os.IsNotExist(err) {
				t.Errorf("%s not purged: %v", filepath.Join(dir, f), err)
			}
		}
	}
	for _, pkg := range []string{"1.1", "1.2", "2.1"} {
		if _, err := os.Stat(filepath.Join(run, "packages", pkg, "report.md")); err != nil {
			t.Errorf("the report of %s went: %v", pkg, err)
		}
	}
	for _, f := range []string{"events.jsonl", "RUN-REPORT.md"} {
		if _, err := os.Stat(filepath.Join(run, f)); err != nil {
			t.Errorf("%s went: %v", f, err)
		}
	}
	done := purgeDone(t, evs)
	if len(done) != 1 {
		t.Fatalf("%d purge.done events, want 1\n%s", len(done), dump(t, h))
	}
	if done[0].PlanArchive != filepath.Join(run, "plan") || done[0].PlanCommit == "" || done[0].Files == 0 {
		t.Errorf("purge.done %+v: want the archive, the commit and the files removed", done[0])
	}
	if len(done[0].Branches) != 3 {
		t.Errorf("purge.done branches %q, want the three wt/ branches", done[0].Branches)
	}
	md, _ := os.ReadFile(filepath.Join(run, "RUN-REPORT.md"))
	if !strings.Contains(string(md), "Plan archive: "+filepath.Join(run, "plan")) {
		t.Errorf("RUN-REPORT.md does not say where the plan archive is:\n%s", md)
	}
	if dbs := dbFiles(h.Home); len(dbs) > 0 {
		t.Errorf("*.db files in the store after a run: %q", dbs)
	}
	// The integration's prompt carries the digest of each package report (SPEC §6).
	if calls := callsOf(h, "integrate-1"); len(calls) != 1 || !strings.Contains(calls[0].Prompt, "## Digests of the reports") ||
		!strings.Contains(calls[0].Prompt, "STATUS: done") {
		t.Errorf("the prompt of integration 1 has no report digests: %+v", calls)
	}
}

// TestE2EStoppedRunIsNotPurged: a stopped run keeps its plan folder, branches, worktrees and transcripts, and
// writes no purge.done.
func TestE2EStoppedRunIsNotPurged(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.Script("1.2", []Step{
		{"write": "fake/1.2.txt", "text": "half\n"},
		{"commit": "e2e(1.2): half"},
		{"report": "PACKAGE: 1.2\nSTATUS: stopped\nSTOP REASON: needs a person\n"},
	})
	mustRun(t, h, 1, "run", Plan, "--all")
	st, evs := state(t, h)
	if st.Status != core.RunStopped {
		t.Fatalf("run %s, want stopped", st.Status)
	}
	if n := len(purgeDone(t, evs)); n != 0 {
		t.Errorf("%d purge.done events in a stopped run, want 0", n)
	}
	if out := h.Git("ls-tree", "--name-only", Feature, Plan+"/RUN.tsv"); out == "" {
		t.Error("the plan folder was removed from a stopped run's feature branch")
	}
	if !strings.Contains(wtBranches(h), "wt/"+Prefix+"/1.2") {
		t.Errorf("the branch of the stopped package went: %q", wtBranches(h))
	}
	if _, err := os.Stat(filepath.Join(h.Root, "repo-"+Prefix+"-1.2")); err != nil {
		t.Errorf("the worktree of 1.2 went: %v", err)
	}
	run := onlyRun(t, h)
	// Since v1.9 the run folder's plan/ is the copy written when the run starts (INTERFACES §5), so a stopped
	// run has one; it holds the plan, and the plan folder stays in the repository (above).
	if _, err := os.Stat(filepath.Join(run, "plan", "RUN.tsv")); err != nil {
		t.Errorf("a stopped run has no copy of its plan: %v", err)
	}
	for _, pkg := range []string{"1.1", "1.2"} {
		if _, err := os.Stat(filepath.Join(run, "packages", pkg, "stream.jsonl")); err != nil {
			t.Errorf("the transcript of %s went: %v", pkg, err)
		}
	}
	// wavego purge leaves an unfinished run alone too.
	out := mustRun(t, h, 0, "purge")
	if _, err := os.Stat(filepath.Join(run, "packages", "1.2", "stream.jsonl")); err != nil {
		t.Errorf("wavego purge removed a stopped run's transcript: %v\n%s", err, out)
	}
	if !strings.Contains(wtBranches(h), "wt/"+Prefix+"/1.2") {
		t.Errorf("wavego purge deleted the branch of a stopped run:\n%s", out)
	}
}

// finishedRun returns the folder of the one finished run among the store's runs.
func finishedRun(t *testing.T, h *Harness) string {
	t.Helper()
	var found []string
	for _, dir := range runDirs(h) {
		if core.Fold(readEvents(t, dir)).Status == core.RunFinished {
			found = append(found, dir)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d finished runs, want 1\n%s", len(found), dump(t, h))
	}
	return found[0]
}

// TestE2ERunOverStoppedRunRefusedThenReplace: `run` over a stopped run of the same prefix is refused with a
// usage error that names resume and --replace; with --replace a new run starts and finishes.
func TestE2ERunOverStoppedRunRefusedThenReplace(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.Script("1.2", []Step{
		{"write": "fake/1.2.txt", "text": "half\n"},
		{"commit": "e2e(1.2): half"},
		{"report": "PACKAGE: 1.2\nSTATUS: stopped\nSTOP REASON: needs a person\n"},
	})
	mustRun(t, h, 1, "run", Plan, "--all")
	first := onlyRun(t, h)
	firstID := filepath.Base(first)

	mustRun(t, h, core.ExitUsage, "run", Plan, "--all")
	for _, want := range []string{firstID, "did not finish", "wavego resume", "--replace"} {
		if !strings.Contains(h.Stderr, want) {
			t.Errorf("the refusal does not say %q:\n%s", want, h.Stderr)
		}
	}
	if n := len(runDirs(h)); n != 1 {
		t.Errorf("%d runs after the refusal, want 1", n)
	}

	for _, p := range []string{"1.1", "1.2", "2.1"} {
		h.Script(p, []Step{
			{"write": "fake/" + p + ".txt", "text": "replaced " + p + "\n"},
			{"commit": Prefix + "(" + p + "): replaced"},
			{"report": "PACKAGE: " + p + "\nSTATUS: done\n"},
		})
	}
	mustRun(t, h, 0, "run", Plan, "--all", "--replace")
	run := finishedRun(t, h)
	if run == first {
		t.Fatal("--replace finished the old run instead of starting a new one")
	}
	if st := core.Fold(readEvents(t, first)); st.Status != core.RunStopped {
		t.Errorf("the replaced run is %s, want it left stopped", st.Status)
	}
	for _, p := range []string{"1.1", "1.2", "2.1"} {
		b, err := os.ReadFile(filepath.Join(h.Repo, "fake", p+".txt"))
		if err != nil || string(b) != "replaced "+p+"\n" {
			t.Errorf("fake/%s.txt on %s: %q %v", p, Feature, b, err)
		}
	}
	if st := h.Git("status", "--porcelain"); st != "" {
		t.Errorf("main checkout not clean:\n%s", st)
	}
}

// TestE2EMCPFlag: with run.mcp = "none" (the default) every session gets --strict-mcp-config; with
// "# mcp: inherit" in RUN.tsv none does.
func TestE2EMCPFlag(t *testing.T) {
	fullSet(t)
	t.Parallel()
	t.Run("none", func(t *testing.T) {
		t.Parallel()
		h := New(t)
		mustRun(t, h, 0, "run", Plan, "--all")
		calls := h.Calls()
		if len(calls) != 5 {
			t.Fatalf("%d sessions, want 5", len(calls))
		}
		for _, c := range calls {
			if !c.StrictMCP {
				t.Errorf("%s (%s) started without --strict-mcp-config: %q", c.Script, c.Kind, c.Argv)
			}
		}
	})
	t.Run("inherit", func(t *testing.T) {
		t.Parallel()
		h := New(t)
		tsvPath := filepath.Join(h.Repo, Plan, "RUN.tsv")
		b, err := os.ReadFile(tsvPath)
		if err != nil {
			t.Fatal(err)
		}
		tsv := strings.Replace(string(b), "# base: "+Base+"\n", "# base: "+Base+"\n# mcp: inherit\n", 1)
		if err := os.WriteFile(tsvPath, []byte(tsv), 0o644); err != nil {
			t.Fatal(err)
		}
		h.Git("commit", "-q", "-am", "e2e: mcp inherit")
		mustRun(t, h, 0, "run", Plan, "--all")
		calls := h.Calls()
		if len(calls) != 5 {
			t.Fatalf("%d sessions, want 5", len(calls))
		}
		for _, c := range calls {
			if c.StrictMCP {
				t.Errorf("%s (%s) started with --strict-mcp-config under mcp: inherit", c.Script, c.Kind)
			}
		}
	})
}

// TestDependencies: the direct requirements of go.mod are exactly github.com/spf13/cobra (SPEC §1 E1).
func TestDependencies(t *testing.T) {
	fullSet(t)
	b, err := os.ReadFile(filepath.Join(moduleRoot(), "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	var direct []string
	inBlock := false
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "require (":
			inBlock = true
			continue
		case inBlock && line == ")":
			inBlock = false
			continue
		case strings.HasPrefix(line, "require "):
			line = strings.TrimSpace(strings.TrimPrefix(line, "require "))
		case !inBlock:
			continue
		}
		if line == "" || strings.HasPrefix(line, "//") || strings.Contains(line, "// indirect") {
			continue
		}
		direct = append(direct, strings.Fields(line)[0])
	}
	sort.Strings(direct)
	if strings.Join(direct, " ") != "github.com/spf13/cobra" {
		t.Errorf("direct requirements %q, want exactly github.com/spf13/cobra", direct)
	}
}

// heapLimit is the most heap the supervisor may hold over a sixteen-package run.
const heapLimit = 64 << 20

// supervisorHeap reads the heap line the supervisor writes to supervisor.log with WAVEGO_TEST_HEAP=1.
func supervisorHeap(t *testing.T, run string) (sys, alloc uint64) {
	t.Helper()
	f, err := os.Open(filepath.Join(run, "supervisor.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	found := false
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var l struct {
			Msg       string `json:"msg"`
			HeapSys   uint64 `json:"heap_sys"`
			HeapAlloc uint64 `json:"heap_alloc"`
		}
		if json.Unmarshal(sc.Bytes(), &l) == nil && l.Msg == "heap" {
			sys, alloc, found = l.HeapSys, l.HeapAlloc, true
		}
	}
	if !found {
		t.Fatalf("no heap line in %s", filepath.Join(run, "supervisor.log"))
	}
	return sys, alloc
}

// TestE2ESupervisorHeap: over a sixteen-package run against fakeclaude the supervisor's heap stays under
// 64 MB.
func TestE2ESupervisorHeap(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	var batches [][]string
	for b := 1; b <= 2; b++ {
		var ids []string
		for p := 1; p <= 8; p++ {
			ids = append(ids, fmt.Sprintf("%d.%d", b, p))
		}
		batches = append(batches, ids)
	}
	h.SetPlan(batches)
	h.Env = append(h.Env, "WAVEGO_TEST_HEAP=1")
	mustRun(t, h, 0, "run", Plan, "--all", "--max", "4")
	st, _ := state(t, h)
	if st.Status != core.RunFinished {
		t.Fatalf("run %s (%s), want finished\n%s", st.Status, st.Reason, dump(t, h))
	}
	if n := len(h.Calls()); n != 18 {
		t.Errorf("%d sessions, want 18 (sixteen packages, two integrations)", n)
	}
	sys, alloc := supervisorHeap(t, onlyRun(t, h))
	t.Logf("supervisor heap: %d bytes held, %d bytes in use at the end", sys, alloc)
	if sys >= heapLimit {
		t.Errorf("the supervisor held %d bytes of heap, want under %d", sys, heapLimit)
	}
}
