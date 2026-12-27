package e2e

// The end-to-end scenarios of v2.22, with the real binary, cmd/fakegh as GitHub and a bare repository as the
// remote: a plan-mode run opens its pull request and marks only its test and doc files viewed (SPEC V1); with
// pr.max_lines a bigger run is opened as stacked parts, and one land merges them in order (SPEC S1).

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// v222PR is what a test reads of fakegh's pr-<n>.json beyond GHPR: the files the signed-in user marked
// viewed, each with its blob when marked.
type v222PR struct {
	GHPR
	Viewed map[string]string `json:"viewed"`
}

// readV222PR reads pull request n as fakegh has it now.
func readV222PR(t *testing.T, f *Forge, n int) v222PR {
	t.Helper()
	var p v222PR
	readJSON(t, filepath.Join(f.Dir, fmt.Sprintf("pr-%d.json", n)), &p)
	return p
}

// viewedPaths returns the paths marked viewed, sorted.
func (p v222PR) viewedPaths() []string {
	var out []string
	for path := range p.Viewed {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// patchPR changes pull request n in fakegh's file, keeping every field this package's GHPR does not know
// (the viewed state).
func patchPR(t *testing.T, f *Forge, n int, change func(map[string]any)) {
	t.Helper()
	path := filepath.Join(f.Dir, fmt.Sprintf("pr-%d.json", n))
	var m map[string]any
	readJSON(t, path, &m)
	change(m)
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// v222Change is a line of fakegh's changes.jsonl with the fields GHChange leaves out.
type v222Change struct {
	Op     string `json:"op"`
	Number int    `json:"number"`
	Base   string `json:"base"`
	Path   string `json:"path"`
}

// changesV222 returns every change fakegh was asked for, oldest first.
func changesV222(t *testing.T, f *Forge) []v222Change {
	t.Helper()
	var out []v222Change
	f.lines("changes.jsonl", func(b []byte) {
		var c v222Change
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatalf("changes.jsonl: %v", err)
		}
		out = append(out, c)
	})
	return out
}

// marksOf returns the paths fakegh marked viewed on pull request n, in order (changes mark_viewed).
func marksOf(t *testing.T, f *Forge, n int) []string {
	t.Helper()
	var out []string
	for _, c := range changesV222(t, f) {
		if c.Op == "mark_viewed" && c.Number == n {
			out = append(out, c.Path)
		}
	}
	return out
}

// planMode rewrites the plan folder so the run opens one pull request (pr: plan) and commits it on Feature.
func planMode(h *Harness) {
	h.T.Helper()
	path := filepath.Join(h.Repo, Plan, "RUN.tsv")
	b, err := os.ReadFile(path)
	if err != nil {
		h.T.Fatal(err)
	}
	h.write(path, strings.Replace(string(b), "# stack: no\n", "# stack: no\n# pr: plan\n", 1))
	h.Git("add", "-A")
	h.Git("commit", "-q", "-m", "e2e: pr plan")
}

// lowRisk tells whether path matches the default pr.auto_viewed globs this test's files can hit.
func lowRisk(path string) bool {
	return strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, ".md") || strings.HasPrefix(path, "docs/")
}

// filesOf lists pull request n's files through fakegh, as the forge does, and returns them with the ones
// the default pr.auto_viewed globs match, sorted.
func filesOf(t *testing.T, h *Harness, n int) (files, low []string) {
	t.Helper()
	out, code := runGH(t, h, "api", "--paginate", fmt.Sprintf("repos/{owner}/{repo}/pulls/%d/files", n))
	if code != 0 {
		t.Fatalf("listing the files of #%d: exit %d: %s", n, code, out)
	}
	var listed []struct {
		Filename string `json:"filename"`
	}
	if err := json.Unmarshal([]byte(out), &listed); err != nil {
		t.Fatalf("the files of #%d: %v\n%s", n, err, out)
	}
	for _, x := range listed {
		files = append(files, x.Filename)
		if lowRisk(x.Filename) {
			low = append(low, x.Filename)
		}
	}
	sort.Strings(low)
	return files, low
}

// markWarnings returns the run's warnings about marking files viewed.
func markWarnings(t *testing.T, evs []core.Event) []string {
	t.Helper()
	var out []string
	for _, w := range eventsOf[core.WarningData](t, evs, core.EvWarning) {
		if strings.Contains(w.Text, "viewed") {
			out = append(out, w.Text)
		}
	}
	return out
}

// manyLines is n lines of text.
func manyLines(pkg string, n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d of %s\n", i, pkg)
	}
	return b.String()
}

// TestE2EV222RunMarksViewed: a plan-mode run opens its pull request, lists its files and marks viewed only
// the test and doc files under the default pr.auto_viewed, never real code; the body ends with the line that
// counts them and names the globs that matched (SPEC V1).
func TestE2EV222RunMarksViewed(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	planMode(h)
	f := h.Forge()
	h.Script("1.1", donePkg("1.1",
		Step{"write": "fake/one_test.go", "text": "package fake\n"},
		Step{"write": "docs/guide.md", "text": "# Guide\n"},
		Step{"commit": Prefix + "(1.1): a test and a doc"}))
	h.Script("1.2", donePkg("1.2"))
	h.Script("2.1", donePkg("2.1"))

	mustRun(t, h, 0, "run", Plan, "--all")
	assertRunFinished(t, h)
	_, evs := state(t, h)
	opened := eventsOf[core.PROpenedData](t, evs, core.EvPROpened)
	if len(opened) != 1 || opened[0].Head != Feature || opened[0].Base != Base {
		t.Fatalf("pr.opened %+v, want one %s -> %s\n%s", opened, Feature, Base, dump(t, h))
	}
	p := readV222PR(t, f, 1)

	files, want := filesOf(t, h, 1)
	for _, must := range []string{"fake/one_test.go", "docs/guide.md", "fake/1.1.txt", "fake/1.2.txt", "fake/2.1.txt"} {
		if !slices.Contains(files, must) {
			t.Fatalf("the pull request's files %q lack %s", files, must)
		}
	}
	got := p.viewedPaths()
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("files marked viewed %q, want exactly the test and doc files %q of %q", got, want, files)
	}
	for _, path := range got {
		if strings.HasSuffix(path, ".txt") {
			t.Errorf("real code %s was marked viewed", path)
		}
	}
	if marks := marksOf(t, f, 1); len(marks) != len(want) {
		t.Errorf("%d marks %q, want each matching file marked once: %q", len(marks), marks, want)
	}
	line := fmt.Sprintf("Marked %d of %d files as viewed (tests, docs, lock files): *_test.go, *.md, docs/**", len(want), len(files))
	if !strings.HasSuffix(strings.TrimRight(p.Body, "\n"), "\n\n"+line) {
		t.Errorf("the body does not end with %q:\n%s", line, p.Body)
	}
	if w := markWarnings(t, evs); len(w) != 0 {
		t.Errorf("warnings about marks %q, want none: every mark was accepted", w)
	}
}

// TestE2EV222StackedParts: with pr.max_lines 50, a run of 60 lines of real code in batch 1 and 30 in batch 2
// is opened as two stacked pull requests, part 1 against the base and part 2 against part 1, the feature
// branch not opened on its own; each part marks its own test and doc files only. One land of both merges
// part 1, points part 2 at the base and merges it, and the base on the remote then holds every package's file
// (SPEC S1).
func TestE2EV222StackedParts(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.EditConfig("[notify]\n", landConfig+"[pr]\nmax_lines = 50\n\n[notify]\n")
	planMode(h)
	f := h.Forge()
	f.write("repo.json", map[string]any{"name_with_owner": Login + "/example-app", "merge_in_remote": true})
	h.Script("1.1", []Step{
		{"write": "fake/1.1.txt", "text": manyLines("1.1", 30)},
		{"write": "fake/one_test.go", "text": manyLines("// 1.1 test", 40)},
		{"commit": Prefix + "(1.1): change"},
		{"report": "PACKAGE: 1.1\nSTATUS: done\n"},
	})
	h.Script("1.2", []Step{
		{"write": "fake/1.2.txt", "text": manyLines("1.2", 30)},
		{"commit": Prefix + "(1.2): change"},
		{"report": "PACKAGE: 1.2\nSTATUS: done\n"},
	})
	h.Script("2.1", []Step{
		{"write": "fake/2.1.txt", "text": manyLines("2.1", 30)},
		{"write": "docs/two.md", "text": manyLines("2.1 doc", 40)},
		{"commit": Prefix + "(2.1): change"},
		{"report": "PACKAGE: 2.1\nSTATUS: done\n"},
	})

	mustRun(t, h, 0, "run", Plan, "--all")
	assertRunFinished(t, h)
	_, evs := state(t, h)
	opened := eventsOf[core.PROpenedData](t, evs, core.EvPROpened)
	part1, part2 := "pr/"+Prefix+"/part-1", "pr/"+Prefix+"/part-2"
	if len(opened) != 2 || opened[0].Head != part1 || opened[0].Base != Base || opened[1].Head != part2 || opened[1].Base != part1 {
		t.Fatalf("pr.opened %+v, want %s -> %s then %s -> %s\n%s", opened, part1, Base, part2, part1, dump(t, h))
	}
	p1, p2 := readV222PR(t, f, 1), readV222PR(t, f, 2)
	if _, err := os.Stat(filepath.Join(f.Dir, "pr-3.json")); err == nil {
		t.Errorf("a third pull request was opened: the feature branch must not be opened on its own")
	}
	for k, p := range []v222PR{p1, p2} {
		if want := fmt.Sprintf("e2e test plan (part %d of 2)", k+1); p.Title != want {
			t.Errorf("#%d's title %q, want %q", p.Number, p.Title, want)
		}
	}
	if !strings.Contains(p1.Body, "Real code: 60 lines: one batch over the limit of 50 stays whole") {
		t.Errorf("part 1's body lacks its over-the-limit line:\n%s", p1.Body)
	}
	if !strings.Contains(p2.Body, "Real code: 30 of 50 lines") {
		t.Errorf("part 2's body lacks its lines:\n%s", p2.Body)
	}
	if url := opened[1].URL; !strings.Contains(p1.Body, "- After: part 2, "+url) {
		t.Errorf("part 1's body does not link part 2 (%s):\n%s", url, p1.Body)
	}
	for _, p := range []v222PR{p1, p2} {
		files, want := filesOf(t, h, p.Number)
		if got := p.viewedPaths(); strings.Join(got, " ") != strings.Join(want, " ") {
			t.Errorf("#%d marked %q viewed, want exactly its test and doc files %q of %q", p.Number, got, want, files)
		}
		line := fmt.Sprintf("Marked %d of %d files as viewed (tests, docs, lock files): ", len(want), len(files))
		if !strings.Contains(p.Body, line) {
			t.Errorf("#%d's body lacks %q:\n%s", p.Number, line, p.Body)
		}
	}
	if !slices.Contains(p1.viewedPaths(), "fake/one_test.go") || slices.Contains(p1.viewedPaths(), "docs/two.md") {
		t.Errorf("part 1 marked %q viewed, want its own fake/one_test.go and not part 2's docs/two.md", p1.viewedPaths())
	}
	if !slices.Contains(p2.viewedPaths(), "docs/two.md") || slices.Contains(p2.viewedPaths(), "fake/one_test.go") {
		t.Errorf("part 2 marked %q viewed, want its own docs/two.md and not part 1's fake/one_test.go", p2.viewedPaths())
	}
	if w := markWarnings(t, evs); len(w) != 0 {
		t.Errorf("warnings about marks %q, want none", w)
	}

	// The run asked Copilot for a review: without one among these, the land waits for it.
	approved := []map[string]any{
		{"author": Reviewer, "state": "APPROVED", "at": time.Now().UTC().Add(time.Minute)},
		{"author": "copilot-pull-request-reviewer[bot]", "bot": true, "state": "COMMENTED", "at": time.Now().UTC()},
	}
	checks := []map[string]any{{"name": "test", "state": "pass"}}
	for n := 1; n <= 2; n++ {
		patchPR(t, f, n, func(m map[string]any) { m["reviews"], m["checks"] = approved, checks })
	}
	mustRun(t, h, 0, "land", "--pr", "1", "--pr", "2", "--reviewed")
	dirs := runDirs(h)
	var land string
	for _, d := range dirs {
		if strings.HasPrefix(filepath.Base(d), "land-") {
			land = d
		}
	}
	if land == "" {
		t.Fatalf("no land run among %q", dirs)
	}
	v := verdicts(t, readEvents(t, land))
	if v["pr-1"].Verdict != core.VerdictMerged || v["pr-2"].Verdict != core.VerdictMerged {
		t.Fatalf("verdicts %+v, want both parts merged\n%s", v, dump(t, h))
	}
	ms := changesOf(f.Changes(), "merge")
	if len(ms) != 2 || ms[0].Number != 1 || ms[1].Number != 2 {
		t.Fatalf("merges %+v, want part 1 (#1) then part 2 (#2)", ms)
	}
	cs := changesV222(t, f)
	retarget, merged2 := -1, -1
	for i, c := range cs {
		switch {
		case c.Op == "set_base" && c.Number == 2 && c.Base == Base:
			retarget = i
		case c.Op == "merge" && c.Number == 2:
			merged2 = i
		}
	}
	if retarget < 0 || retarget > merged2 {
		t.Errorf("part 2 was not pointed at %s before its merge: %+v", Base, cs)
	}
	for _, file := range []string{"fake/1.1.txt", "fake/1.2.txt", "fake/2.1.txt", "docs/two.md"} {
		if _, err := remoteGitQuiet(h, f, "cat-file", "-e", Base+":"+file); err != nil {
			t.Errorf("%s is not on %s in the remote after the land: %v", file, Base, err)
		}
	}
}

// runGH runs fakegh as gh in the harness's environment and returns its stdout and exit status.
func runGH(t *testing.T, h *Harness, args ...string) (string, int) {
	t.Helper()
	out, code := h.exec(h.Repo, h.Fakegh, nil, args...)
	return out, code
}

// remoteGitQuiet runs git on the remote and returns its error instead of failing the test.
func remoteGitQuiet(h *Harness, f *Forge, args ...string) (string, error) {
	out, code := h.exec(h.Root, "git", nil, append([]string{"--git-dir", f.Remote}, args...)...)
	if code != 0 {
		return out, fmt.Errorf("git %v: exit %d", args, code)
	}
	return out, nil
}
