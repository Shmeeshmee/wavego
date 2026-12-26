// Package scaffold writes a small working plan to start from (v1.2 SPEC F12): two packages in one batch, with
// comments that say what to change.
package scaffold

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Options are what `wavego init` was given.
type Options struct {
	Prefix string // the plan's prefix; default from the folder name
	Title  string // the plan's title
}

// Files are the names Write writes, in order.
var Files = []string{"RUN.tsv", "IMPLEMENTATION_PLAN.md", "INTEGRATE.md", "README.md"}

// Write writes RUN.tsv, IMPLEMENTATION_PLAN.md, INTEGRATE.md and README.md into dir and returns their paths.
// It refuses a folder that already has a RUN.tsv, and never overwrites any of the four files.
func Write(dir string, o Options) ([]string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, errors.New("init: no plan folder given; name one such as docs/demo")
	}
	dir = filepath.Clean(dir)
	if _, err := os.Stat(filepath.Join(dir, "RUN.tsv")); err == nil {
		return nil, fmt.Errorf("init: %s already has a RUN.tsv, so it is a plan already; choose a new folder", dir)
	}
	for _, f := range Files[1:] {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			return nil, fmt.Errorf("init: %s already exists; init does not overwrite files, choose a new folder or move it", filepath.Join(dir, f))
		}
	}
	prefix, err := prefixOf(dir, o.Prefix)
	if err != nil {
		return nil, err
	}
	title := strings.TrimSpace(o.Title)
	if title == "" {
		title = filepath.Base(dir)
		if title == "." || title == string(filepath.Separator) {
			title = prefix
		}
	}
	if strings.ContainsAny(title, "\r\n") {
		return nil, errors.New("init: the title has a line break; give it on one line")
	}
	// The plan folder as the plan's files name it: as given when relative, else a placeholder, so no absolute
	// path of the machine is written into the plan.
	planDir := filepath.ToSlash(dir)
	if filepath.IsAbs(dir) {
		planDir = "<plan-dir>"
	}
	v := vars{Prefix: prefix, Title: title, Dir: planDir}
	texts := map[string]string{
		"RUN.tsv":                runTSV(v),
		"IMPLEMENTATION_PLAN.md": implementationPlan(v),
		"INTEGRATE.md":           integrate(v),
		"README.md":              readme(v),
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("init: cannot create %s: %w", dir, err)
	}
	var paths []string
	for _, f := range Files {
		p := filepath.Join(dir, f)
		if err := writeNew(p, texts[f]); err != nil {
			return paths, fmt.Errorf("init: write %s: %w", p, err)
		}
		paths = append(paths, p)
	}
	return paths, nil
}

// writeNew writes a file that must not exist yet.
func writeNew(path, text string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// prefixOf returns the given prefix, checked, or one made from the folder name: lower case letters, digits
// and dashes.
func prefixOf(dir, given string) (string, error) {
	if p := strings.TrimSpace(given); p != "" {
		if !validPrefix(p) {
			return "", fmt.Errorf("init: prefix %q may hold only letters, digits, dots, dashes and underscores; it names branches such as feat/%s", p, "<prefix>")
		}
		return p, nil
	}
	var b strings.Builder
	for _, r := range strings.ToLower(filepath.Base(dir)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	p := strings.Trim(b.String(), "-")
	if p == "" {
		p = "plan"
	}
	return p, nil
}

func validPrefix(p string) bool {
	if strings.HasPrefix(p, "-") || strings.HasPrefix(p, ".") || strings.Contains(p, "..") {
		return false
	}
	for _, r := range p {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

type vars struct{ Prefix, Title, Dir string }

func (v vars) fill(s string) string {
	return strings.NewReplacer("<<prefix>>", v.Prefix, "<<title>>", v.Title, "<<dir>>", v.Dir).Replace(s)
}

func runTSV(v vars) string {
	return v.fill(`# prefix: <<prefix>>
# title: <<title>>
# base: main
#
# Written by "wavego init". Lines that start with "#" and a known setting name followed by a colon are
# settings; every other "#" line is a note, like this one.
#
# The prefix above names the branches (feat/<<prefix>> for the plan, wt/<<prefix>>/<package> per package)
# and starts every commit message. The base is the branch the plan starts from.
#
# Leave out the model and effort settings, as here, and the project's setting decides, then the machine's, then
# the claude command. Add a line for either one, in the same form as the prefix line, to set it for every
# session of the plan. The model and effort columns below set them for one package; "-" means unset. Name a
# model by its short alias, which follows the newest version, not by a full version.
#
# Batches run one after another; the packages of a batch run at the same time, each in its own worktree.
# Add batches as more lines like the one below, and give every package of a batch a row.
# batch: 1.1 1.2
# package	tickets	title	hold	model	effort
1.1	-	First package	-	-	-
1.2	-	Second package	-	-	-
`)
}

func implementationPlan(v vars) string {
	return v.fill(`# <<title>>: implementation plan

<!-- Written by "wavego init". Replace the examples below with your own work.
Every package of RUN.tsv needs a section here whose heading starts with its id, such as "### 1.1 First
package". A package's session is given the shared sections ("Rules for every package", "Check sets",
"Definition of done"), its own section, and the parts of INTERFACES.md its section names ("INTERFACES.md §2").
An INTERFACES.md is optional; add one when packages share types or files. -->

## Rules for every package

1. Build only your package, in the files its section names, plus their tests. What you need changed in another
   package's files is an ` + "`integration:`" + ` note in your report.
2. No new dependency.
3. The existing tests keep passing.
4. One commit: ` + "`<<prefix>>(<package>): <summary>`" + `. Clean tree after it.

## Check sets

<!-- Replace with the commands that check your project. -->

- **Package set**: ` + "`wavego check -- make test`" + `.

## Definition of done

The package's "Done when" holds and a test proves each point; its check set passes; one commit; a clean tree;
the report written with ` + "`STATUS: done`" + `.

## Batch 1

### 1.1 First package

<!-- Say what the package builds, in which files, and what proves it is done. -->

- **Files:** ` + "`example/first.go`" + ` and its test.
- **Do:** add a function that returns a greeting.
- **Check:** Package set.
- **Done when:** a test shows the greeting.

### 1.2 Second package

- **Files:** ` + "`example/second.go`" + ` and its test.
- **Do:** add a function that returns a farewell.
- **Check:** Package set.
- **Done when:** a test shows the farewell.
`)
}

func integrate(v vars) string {
	return v.fill(`<!-- Written by "wavego init". This is the prompt of the session that merges a batch once all its
packages are done. wavego fills the names in braces (the batch number, its packages, the prefix, the run and
reports folders, the batch report's path) and puts each package report's path and digest above it. Change the steps to fit your project; keep the report step. -->

You are the integration step of batch {batch} of the plan ` + "`<<dir>>`" + ` (prefix ` + "`{prefix}`" + `), run by wavego
in the main checkout with nobody present. Nobody will answer a question: decide, record, continue; stop only
where this file says so. The packages of this batch: {packages}. The header above gives each package report's
digest and path.

1. Confirm the checkout is on ` + "`feat/{prefix}`" + ` with a clean tree. If not, stop.
2. Every package of {packages} must report ` + "`STATUS: done`" + ` and have its commit on ` + "`wt/{prefix}/<package>`" + `.
   If one is missing or stopped, merge nothing and stop.
3. Merge each ` + "`wt/{prefix}/<package>`" + ` with ` + "`--no-ff`" + `, in order. Resolve a conflict only when both
   changes are plainly independent lines, or when the reports or notes of the packages involved say what the
   result must be. Otherwise do not guess: ` + "`git merge --abort`" + ` and stop.
4. Apply every ` + "`integration:`" + ` note of the reports.
5. Run ` + "`wavego check -- make test`" + `. Fix what the merge broke.
6. Commit ` + "`{prefix}(batch {batch}): integrate {packages}`" + `. Do not push and do not delete branches.
7. Write the batch report to {report}: ` + "`STATUS: done`" + ` on its own line, the merged packages with their
   commits, how each conflict was resolved and why, and the checks. Whenever you stop, write the report too,
   with ` + "`STATUS: stopped`" + ` and, on one line of its own outside any code block,
   ` + "`STOPPED FOR: <one sentence, a question when a person must choose>`" + `. Leave the checkout clean and on ` + "`feat/{prefix}`" + `.
`)
}

func readme(v vars) string {
	return v.fill(`# <<title>>

<!-- Written by "wavego init": a small working plan to start from. Change the files, then run it. -->

A plan for wavego: two packages in one batch.

- ` + "`RUN.tsv`" + ` lists the packages, their batches and the plan's settings.
- ` + "`IMPLEMENTATION_PLAN.md`" + ` holds the rules every package follows and one section per package.
- ` + "`INTEGRATE.md`" + ` is the prompt of the session that merges a finished batch.

See what a run would do, then start it:

` + "```" + `
wavego run <<dir>> --all --dry-run
wavego run <<dir>> --all
` + "```" + `
`)
}
