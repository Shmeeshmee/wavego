package brief

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// sharedPlan is a plan of three packages whose shared sections are big enough that the shared prefix is over
// 1 KB on their own account.
var sharedPlan = "# A plan\n\n## Rules for every package\n\n" + strings.Repeat("RULES-BODY line of shared rules.\n", 20) +
	"\n## Check sets\n\nCHECKS-BODY\n\n## Definition of done\n\nDONE-BODY\n\n## Batch 1\n\n" +
	"### 1.1 First package\n\n- **Reads:** `INTERFACES.md §2`; `internal/a.go`.\nFIRST-BODY\n\n" +
	"### 1.2 Second package\n\n- **Reads:** `INTERFACES.md §4`.\nSECOND-BODY\n\n" +
	"### 1.3 Third package\n\nTHIRD-BODY\n"

// sharedInputs builds the inputs of the plan's three packages; the second has a resume, an owner note, a
// continue section and a services rule, and every one inlines its reads, has tickets, notes and carried lines.
func sharedInputs(t *testing.T) []PackageInput {
	t.Helper()
	f := setup(t)
	write(t, filepath.Join(f.root, "docs/p/IMPLEMENTATION_PLAN.md"), sharedPlan)
	write(t, filepath.Join(f.root, ".wavego/RUNNER.md"), "REPO-RULES")
	write(t, filepath.Join(f.root, "internal/a.go"), "package a\n")
	pl := &core.Plan{Dir: "docs/p", Prefix: "px", Packages: []core.Package{
		{ID: "1.1", Title: "First package"}, {ID: "1.2", Title: "Second package", Services: []string{"db"}},
		{ID: "1.3", Title: "Third package"}}}
	var ins []PackageInput
	for _, p := range pl.Packages {
		write(t, filepath.Join(f.root, "docs/p/tickets", string(p.ID)+".md"), "TICKET-BODY "+string(p.ID))
		write(t, filepath.Join(f.root, "docs/p/notes", string(p.ID)+".txt"), "NOTES-BODY "+string(p.ID))
		in := f.input(string(p.ID))
		in.Plan, in.Pkg = pl, p
		in.Worktree = filepath.Join(t.TempDir(), "wt-"+string(p.ID))
		in.InlineFile, in.InlineTotal = 10000, 100000
		in.NoProgress = true
		in.Carried = []string{"1.0: wiring: CARRIED-BODY"}
		ins = append(ins, in)
	}
	ins[1].Resume = "interrupted: drained"
	ins[1].NoteFromOwner = "OWNER-NOTE"
	ins[1].Continue = &ContinueInfo{Reason: "turn budget", Log: []string{"abc1234 px(1.2): half"}, Files: []string{"a.go"}}
	return ins
}

// TestSharedPrefix (v2.20 SPEC C1): the briefs of three packages of one plan begin with the same SharedBytes
// bytes, over 1 KB, holding the runner rules, the repository's rules and the plan's shared sections and none
// of a package's own values; the per-package parts follow it.
func TestSharedPrefix(t *testing.T) {
	ins := sharedInputs(t)
	var outs []Output
	for _, in := range ins {
		outs = append(outs, mustPackage(t, in))
	}
	n := outs[0].SharedBytes
	if n <= 1024 {
		t.Fatalf("SharedBytes %d, want over 1 KB", n)
	}
	prefix := outs[0].Brief[:n]
	for i, o := range outs {
		if o.SharedBytes != n || len(o.Brief) < n || o.Brief[:n] != prefix {
			t.Errorf("package %s: the first %d bytes differ from package 1.1's (SharedBytes %d)", ins[i].Pkg.ID, n, o.SharedBytes)
		}
		rest := o.Brief[n:]
		if !strings.HasPrefix(rest, "# Brief: package "+string(ins[i].Pkg.ID)) {
			t.Errorf("package %s: the part after the prefix starts %q, want the header", ins[i].Pkg.ID, rest[:min(len(rest), 40)])
		}
	}
	for _, want := range []string{"# Runner rules", "REPO-RULES", "RULES-BODY", "CHECKS-BODY", "DONE-BODY",
		"the header below", "`px(<package>): <what>`"} {
		if !strings.Contains(prefix, want) {
			t.Errorf("the shared prefix lacks %q", want)
		}
	}
	for _, in := range ins {
		for _, bad := range []string{in.Worktree, in.Branch, in.ReportPath, in.BriefPath, "{pkg}", "{worktree}",
			"{branch}", "{report}", "{plan}", "{prefix}", "1.1", "1.2", "1.3"} {
			if strings.Contains(prefix, bad) {
				t.Errorf("the shared prefix holds %q", bad)
			}
		}
	}
	// After the prefix: header, resume, continue, note, services, no-progress, then the package's own parts.
	b := outs[1].Brief
	order := []string{"# Brief: package 1.2", "## This is a resume", "Continue from here", "## A note from the owner",
		"## Services", "## No PROGRESS.md", "### 1.2 Second package", "EVENTS-BODY", "TICKET-BODY", "NOTES-BODY",
		"CARRIED-BODY"}
	last := n
	for _, s := range order {
		i := strings.Index(b[n:], s)
		if i < 0 {
			t.Fatalf("brief 1.2 misses %q after the prefix:\n%s", s, b)
		}
		if i+n < last {
			t.Errorf("%q is out of order", s)
		}
		last = i + n
	}
	if i := strings.Index(outs[0].Brief, "# Files of the Reads line"); i < strings.Index(outs[0].Brief, "FIRST-BODY") {
		t.Error("the inlined reads are not after the package's section")
	}
}

// headings lists a text's heading lines, sorted.
func headingLines(s string) []string {
	var hs []string
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, "#") {
			hs = append(hs, l)
		}
	}
	sort.Strings(hs)
	return hs
}

// headingsBefore are the heading lines of package 1.2's brief of sharedInputs as the order before v2.20 built
// it, sorted (ROOT stands for the repository root), and blocksBefore its number of blank-line separated blocks.
var headingsBefore = []string{
	"# Brief: package 1.2 Second package",
	"# Interfaces (from `ROOT/docs/p/INTERFACES.md`)",
	"# Notes carried from earlier batches",
	"# Notes for this run",
	"# Rules of this repository",
	"# Runner rules",
	"# Tickets",
	"## A note from the owner",
	"## Ask instead of guessing when",
	"## Check sets",
	"## Continue from here",
	"## Definition of done",
	"## Never",
	"## No PROGRESS.md",
	"## Rules for every package",
	"## Services",
	"## Stop instead of committing when",
	"## The report",
	"## This is a resume",
	"## What to do",
	"## Where you are",
	"## §4 Events",
	"### 1.2 Second package",
}

const blocksBefore = 57

// TestNothingLost (v2.20 SPEC C1): the new order moves the parts of a brief and loses none: the brief of the
// package with every optional part has the same headings and as many blocks as the brief before v2.20.
func TestNothingLost(t *testing.T) {
	in := sharedInputs(t)[1]
	in.SessionContainers = true // the services rule as it was then
	b := mustPackage(t, in).Brief
	got := headingLines(strings.ReplaceAll(b, in.RepoRoot, "ROOT"))
	if strings.Join(got, "\n") != strings.Join(headingsBefore, "\n") {
		t.Errorf("headings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(headingsBefore, "\n"))
	}
	if n := len(strings.Split(b, "\n\n")); n != blocksBefore {
		t.Errorf("%d blocks, want %d as before", n, blocksBefore)
	}
}
