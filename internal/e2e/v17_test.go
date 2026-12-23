package e2e

// The end-to-end scenarios of docs/v1.7/SPEC.md: a package whose Reads line names a small and a large file
// gets the small one whole in its brief and the large one as an outline; a folder added with `wavego path
// add` comes first on a session's PATH; a plan with a type column finishes and the Overview filtered by
// `type:docs` holds only that package; `wavego run --dry-run` prints each package's model and type and the
// packages off the plan's default model; a land re-points a pull request whose lower one was merged before
// it, and skips one whose lower one was closed without a merge.

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// capturingSessions makes every package session of the harness leave, before it is fakeclaude, its PATH in
// <dir>/<pkg>.path and the brief it was given in <dir>/<pkg>.brief, and returns dir.
func capturingSessions(h *Harness) string {
	h.T.Helper()
	dir := filepath.Join(h.Root, "captured")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		h.T.Fatal(err)
	}
	wrapper := filepath.Join(h.Root, "claude-capturing")
	h.WriteExecutable(wrapper, []byte(`#!/bin/sh
if [ -n "$WAVEGO_PKG" ]; then
	printf '%s\n' "$PATH" > "`+dir+`/$WAVEGO_PKG.path"
	cp "$WAVEGO_PKG_DIR/brief.md" "`+dir+`/$WAVEGO_PKG.brief" 2>/dev/null
fi
exec "`+h.Fakeclaude+`" "$@"
`))
	h.Env = append(h.Env, "WAVE_CLAUDE="+wrapper) // the last value of a key wins
	return dir
}

// captured reads one file a capturing session left.
func captured(t *testing.T, h *Harness, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("the session left no %s: %v\n%s", name, err, dump(t, h))
	}
	return string(b)
}

// editPlan replaces old with new in a file of the plan folder; the test fails when old is not in it.
func editPlan(t *testing.T, h *Harness, name, old, new string) {
	t.Helper()
	p := filepath.Join(h.Repo, Plan, name)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), old) {
		t.Fatalf("%s has no %q:\n%s", name, old, b)
	}
	h.write(p, strings.Replace(string(b), old, new, 1))
}

// bigGo is a Go file over run.inline_file (12K by default): a function per part, each with a marker line
// in its body that an outline does not show.
func bigGo() string {
	var b strings.Builder
	b.WriteString("package big\n\n")
	for i := range 60 {
		fmt.Fprintf(&b, "// Part%02d is one part of a file too large to put in a brief whole.\nfunc Part%02d() int {\n", i, i)
		for j := range 6 {
			fmt.Fprintf(&b, "\t_ = \"body-marker-%02d-%d: this line is only in the whole file\"\n", i, j)
		}
		fmt.Fprintf(&b, "\treturn %d\n}\n\n", i)
	}
	return b.String()
}

// TestE2EInlinedReads: package 1.1 names a small and a large file on its Reads line; the brief its session
// received holds the small one whole and the large one as an outline with line numbers, and says which is which.
func TestE2EInlinedReads(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	dir := capturingSessions(h)
	big := bigGo()
	if len(big) <= 12<<10 {
		t.Fatalf("the large file has %d bytes, want over 12K", len(big))
	}
	h.write(filepath.Join(h.Repo, "notes", "small.txt"), "small-file-line-one\nsmall-file-line-two\n")
	h.write(filepath.Join(h.Repo, "big", "big.go"), big)
	editPlan(t, h, "IMPLEMENTATION_PLAN.md", "### 1.1 Package 1.1\n\n",
		"### 1.1 Package 1.1\n\n- **Reads:** `notes/small.txt`, `big/big.go` (the parts only)\n")
	h.Git("add", "-A")
	h.Git("commit", "-q", "-m", "e2e: reads for 1.1")

	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	brief := captured(t, h, dir, "1.1.brief")
	for _, want := range []string{"small-file-line-one\nsmall-file-line-two", "Do not read them again", "`notes/small.txt`",
		"outline", "`big/big.go`", "Part00", "Part59", "sed -n"} {
		if !strings.Contains(brief, want) {
			t.Errorf("the brief of 1.1 lacks %q\n%s", want, brief)
		}
	}
	if strings.Contains(brief, "body-marker-") {
		t.Errorf("the brief of 1.1 holds the large file's bodies, want an outline\n%s", brief)
	}
	if other := captured(t, h, dir, "1.2.brief"); strings.Contains(other, "small-file-line-one") || strings.Contains(other, "Part00") {
		t.Errorf("the brief of 1.2, whose section has no Reads line, holds 1.1's files\n%s", other)
	}
}

// TestE2ESessionPath: a folder added with `wavego path add` is first on the PATH of every package session,
// and `wavego path` lists it.
func TestE2ESessionPath(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	dir := capturingSessions(h)
	tools := filepath.Join(h.Root, "tools", "bin")
	if err := os.MkdirAll(tools, 0o755); err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, h, 0, "path", "add", tools); !strings.Contains(out, tools) {
		t.Errorf("wavego path add says %q, want the folder", out)
	}
	if out := mustRun(t, h, 0, "path"); !strings.Contains(out, tools) {
		t.Errorf("wavego path lists %q, want the folder", out)
	}

	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	for _, b := range Batches {
		for _, p := range b {
			path := strings.TrimSpace(captured(t, h, dir, p+".path"))
			first, _, _ := strings.Cut(path, string(os.PathListSeparator))
			if first != tools {
				t.Errorf("the PATH of %s starts with %q, want %s: %s", p, first, tools, path)
			}
			if strings.Count(string(os.PathListSeparator)+path+string(os.PathListSeparator), string(os.PathListSeparator)+tools+string(os.PathListSeparator)) != 1 {
				t.Errorf("the PATH of %s holds %s more than once: %s", p, tools, path)
			}
		}
	}
}

// typedPlan gives the plan's packages a type column (1.1 feature, 1.2 docs, 2.1 tests) and a model column
// in which only 1.2 departs from the plan's default model-a, and commits it.
func typedPlan(t *testing.T, h *Harness) {
	t.Helper()
	editPlan(t, h, "RUN.tsv", "# package\ttickets\ttitle\thold\n", "# model: model-a\n# package\ttickets\ttitle\thold\ttype\tmodel\n")
	for p, rest := range map[string]string{"1.1": "feature\t", "1.2": "docs\tmodel-b", "2.1": "tests\t"} {
		editPlan(t, h, "RUN.tsv", p+"\t-\tPackage "+p+"\t\n", p+"\t-\tPackage "+p+"\t\t"+rest+"\n")
	}
	h.Git("add", "-A")
	h.Git("commit", "-q", "-m", "e2e: types and models")
}

// TestE2ETypeFilter: a plan with a type column finishes; its sessions ran on the plan's models; the
// Overview filtered by type:docs holds only package 1.2 in its context chart, and the model chart only docs.
func TestE2ETypeFilter(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	typedPlan(t, h)
	for _, b := range Batches {
		for _, p := range b {
			h.Script(p, costedPkg(p))
		}
	}
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	for p, want := range map[string]string{"1.1": "model-a", "1.2": "model-b", "2.1": "model-a"} {
		if cs := callsOf(h, p); len(cs) != 1 || cs[0].Model != want {
			t.Errorf("%s ran %+v, want one session on %s", p, cs, want)
		}
	}
	base := h.Serve()

	type chart struct {
		ID     string   `json:"id"`
		Labels []string `json:"labels"`
	}
	var ov struct {
		Charts []chart `json:"charts"`
	}
	get := func(q string) map[string][]string {
		raw := getJSON(t, base+"/api/overview?range=all&q="+url.QueryEscape(q), &ov)
		out := map[string][]string{}
		for _, c := range ov.Charts {
			out[c.ID] = c.Labels
		}
		if _, ok := out["context"]; !ok {
			t.Fatalf("the Overview has no context chart\n%s", raw)
		}
		return out
	}
	// pkgs is the packages of a context chart's labels, integrations left out.
	pkgs := func(labels []string) string {
		var out []string
		for _, l := range labels {
			if id, _, _ := strings.Cut(l, " of "); !strings.HasPrefix(id, "batch-") {
				out = append(out, id)
			}
		}
		sort.Strings(out)
		return strings.Join(out, " ")
	}
	if got := pkgs(get("")["context"]); got != "1.1 1.2 2.1" {
		t.Errorf("unfiltered context chart has the packages %q, want 1.1 1.2 2.1", got)
	}
	docs := get("type:docs")
	if l := docs["context"]; len(l) != 1 || !strings.HasPrefix(l[0], "1.2 of ") {
		t.Errorf("context chart with type:docs %q, want only 1.2", l)
	}
	if l := docs["models"]; len(l) != 1 || !strings.Contains(l[0], "model-b") || !strings.Contains(l[0], "docs") {
		t.Errorf("models chart with type:docs %q, want only model-b with docs", l)
	}
	if got := pkgs(get("-type:docs")["context"]); got != "1.1 2.1" {
		t.Errorf("context chart with -type:docs has the packages %q, want 1.1 2.1", got)
	}
}

// TestE2EDryRunTypesModels: the dry run prints each package's model, effort and type, and a line for the
// one package off the plan's default model; it starts no session and makes no run.
func TestE2EDryRunTypesModels(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	typedPlan(t, h)
	out := mustRun(t, h, 0, "run", Plan, "--all", "--dry-run")
	for _, want := range []string{
		"1.1      model model-a (plan), effort ", ", type feature",
		"1.2      model model-b (row), effort ", ", type docs",
		"2.1      model model-a (plan), effort ", ", type tests",
		"1 package(s) off the plan's default model (model-a):",
		"1.2      model model-b instead of model-a (type docs)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the dry run lacks %q:\n%s", want, out)
		}
	}
	if len(h.Calls()) != 0 || len(runDirs(h)) != 0 {
		t.Errorf("the dry run started %d session(s) and made %d run(s)", len(h.Calls()), len(runDirs(h)))
	}
}

// TestE2ELandAfterEarlierMerge: the lower pull request #2 was merged into main before this land; the upper
// #1, still based on its branch, is re-pointed to main and merged. #3 sits on #4, which was closed without a
// merge: it is skipped with the reason and not re-pointed.
func TestE2ELandAfterEarlierMerge(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, f := landHarness(t)
	f.Branch("feat/demo-a", Base, "a.txt")
	f.Branch("feat/demo-b", "origin/feat/demo-a", "b.txt")
	f.Branch("feat/demo-c", Base, "c.txt")
	f.Branch("feat/demo-d", "origin/feat/demo-c", "d.txt")
	h.Git("fetch", "-q", "origin")
	h.Git("push", "-q", "origin", "origin/feat/demo-a:refs/heads/"+Base) // the earlier merge of #2
	f.PR(GHPR{Number: 1, Title: "Upper", Author: Login, Head: "feat/demo-b", Base: "feat/demo-a", PushedAt: pushedAt})
	f.PR(GHPR{Number: 2, Title: "Lower, merged before", Author: Login, Head: "feat/demo-a", Base: Base, State: "merged", PushedAt: pushedAt})
	f.PR(GHPR{Number: 3, Title: "Upper of a closed one", Author: Login, Head: "feat/demo-d", Base: "feat/demo-c", PushedAt: pushedAt})
	f.PR(GHPR{Number: 4, Title: "Lower, closed", Author: Login, Head: "feat/demo-c", Base: Base, State: "closed", PushedAt: pushedAt})

	out := mustRun(t, h, 0, "land", "--all", "--reviewed")
	_, evs := state(t, h)
	v := verdicts(t, evs)
	if v["pr-1"].Verdict != core.VerdictMerged {
		t.Fatalf("#1: %+v, want merged\n%s\n%s", v["pr-1"], out, dump(t, h))
	}
	if d, ok := v["pr-3"]; ok && d.Verdict == core.VerdictMerged {
		t.Errorf("#3 on a closed pull request was merged: %+v", d)
	}
	if _, ok := v["pr-2"]; ok {
		t.Errorf("the merged #2 was landed again: %+v", v["pr-2"])
	}
	if ms := changesOf(f.Changes(), "merge"); len(ms) != 1 || ms[0].Number != 1 {
		t.Errorf("merges %+v, want only #1", ms)
	}
	if sb := changesOf(f.Changes(), "set_base"); len(sb) != 1 || sb[0].Number != 1 {
		t.Errorf("re-points %+v, want one of #1", sb)
	}
	if p := f.ReadPR(1); p.Base != Base {
		t.Errorf("#1 targets %s, want %s", p.Base, Base)
	}
	if p := f.ReadPR(3); p.Base != "feat/demo-c" {
		t.Errorf("#3 targets %s, want it left on feat/demo-c", p.Base)
	}
	var re []core.LandRetargetedData
	for _, e := range evs {
		if e.Type == core.EvLandRetargeted {
			var d core.LandRetargetedData
			if err := e.Decode(&d); err != nil {
				t.Fatal(err)
			}
			re = append(re, d)
		}
	}
	if len(re) != 1 || re[0] != (core.LandRetargetedData{PR: 1, From: "feat/demo-a", To: Base}) {
		t.Errorf("land.retargeted %+v, want #1 from feat/demo-a to %s", re, Base)
	}
	if d := v["pr-3"]; d.Verdict != core.VerdictSkipped || !strings.Contains(d.Reason, "#4") || !strings.Contains(d.Reason, "closed") {
		t.Errorf("#3: %+v, want skipped with a reason naming the closed #4\n%s", d, out)
	}
}
