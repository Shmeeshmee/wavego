package brief

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	sharedsvc "github.com/Shmeeshmee/wavego/internal/shared"
)

//go:embed join.md
var joinPrompt string

// JoinInput is everything the prompt of a graph run's join session is made from (v2.33 SPEC G3).
type JoinInput struct {
	Plan               *core.Plan
	K                  int
	Merge              []core.PackageID // still to merge, in this order
	Notes              []string         // the open integration notes, in full
	FailedLog          string           // the log of the merge check that failed; "": it did not fail
	Checkout           string           // the run checkout
	RunDir, ReportPath string
	Reports            map[core.PackageID]string // the reports worth opening, by package
	Source             core.PlanSource
	RepoRoot, PlanDir  string
	Services           []string // what it may start; read when ServicesSet
	ServicesSet        bool
	SessionContainers  bool            // as in PackageInput
	Shared             *sharedsvc.File // as in PackageInput
	NoProgress         bool
	NoteFromOwner      string
}

// Join builds the prompt of a join session: a header with what to merge, the failed check's log, the open notes in
// full and the merge check, the plan's shared sections, then the built-in prompt.
func Join(in JoinInput) (string, error) {
	if in.Plan == nil {
		return "", errors.New("brief: no plan given; load the plan before building the join prompt")
	}
	src := source(in.Source, in.RepoRoot, in.Plan)
	k := strconv.Itoa(in.K)

	var h strings.Builder
	fmt.Fprintf(&h, "# wavego: join %s\n\n", k)
	if in.PlanDir != "" {
		h.WriteString(planLine(in.Plan, src.Path(), in.PlanDir) + "\n")
	}
	fmt.Fprintf(&h, "- Run checkout, the folder to work in (on the feature branch): `%s`\n", in.Checkout)
	fmt.Fprintf(&h, "- Run folder: `%s`\n", in.RunDir)
	for _, pk := range in.Plan.Packages {
		if p, ok := in.Reports[pk.ID]; ok {
			fmt.Fprintf(&h, "- Report of %s: `%s`\n", pk.ID, p)
		}
	}
	fmt.Fprintf(&h, "- Write your report to: `%s`\n", in.ReportPath)
	if in.Plan.MergeCheck != "" {
		fmt.Fprintf(&h, "- Merge check: `%s`\n", CheckLine(in.Plan.MergeCheck))
	} else {
		h.WriteString("- Merge check: the plan names none; run the smallest check that covers what you changed\n")
	}

	h.WriteString("\n## To merge\n\n")
	for _, id := range in.Merge {
		fmt.Fprintf(&h, "- %s: `wt/%s/%s`\n", id, in.Plan.Prefix, id)
	}
	if len(in.Merge) == 0 {
		h.WriteString("Nothing: every finished package is merged already.\n")
	}
	if in.FailedLog != "" {
		fmt.Fprintf(&h, "\n## The merge check failed\n\nAfter the last merges. Its log: `%s`\n", in.FailedLog)
	}
	h.WriteString("\n## Open notes\n\n" + noteList(in.Notes))
	if in.ServicesSet {
		h.WriteString("\n" + ServicesRule(in.Services, in.SessionContainers, in.Shared) + "\n")
	}
	if note := OwnerNote(in.NoteFromOwner); note != "" {
		h.WriteString("\n" + note + "\n")
	}
	if in.NoProgress {
		h.WriteString("\n" + noProgress + "\n")
	}
	if s := shared(src, in.Plan); s != "" {
		h.WriteString("\n" + s)
	}
	body := strings.NewReplacer("{k}", k, "{prefix}", in.Plan.Prefix, "{report}", in.ReportPath).Replace(joinPrompt)
	return h.String() + "\n---\n\n" + strings.TrimSpace(body) + "\n", nil
}

func noteList(notes []string) string {
	if len(notes) == 0 {
		return "None.\n"
	}
	return "- " + strings.Join(notes, "\n- ") + "\n"
}

// Finishing is what the last session of a graph run is told beyond an integration (v2.33 SPEC G3).
type Finishing struct {
	Notes []string // the integration notes no join session applied, in full
	// FailedCheck is the full check wavego ran before the session and FailedLog its log; "": it ran none.
	FailedCheck, FailedLog string
}

// section says what of the integration prompt is done already.
func (f Finishing) section() string {
	var b strings.Builder
	b.WriteString("## This is the finishing session\n\nThe packages of this plan waited on each other, and wavego merged " +
		"each one into the feature branch when it ended. Where this section and the prompt below differ, this section " +
		"counts:\n\n" +
		"- Every package is merged: merge nothing.\n" +
		"- Apply only the notes listed here. Every other `integration:` note of the reports is applied already.\n" +
		"- Then run the plan's full check set, commit what you changed, if anything, and write the batch report.\n\n" +
		"### Open notes\n\n" + noteList(f.Notes))
	if f.FailedLog != "" {
		fmt.Fprintf(&b, "\n### The full check failed\n\nwavego ran `%s` after the last merge. Its log: `%s`\n", f.FailedCheck, f.FailedLog)
	}
	return b.String()
}

// reportKeys are the keys a report's lines start with, lower case: one of them ends the note before it.
var reportKeys = []string{"package:", "status:", "commit:", "built:", "checks:", "readings:", "integration:", "wiring:",
	"deferred:", "questions for a person:", "questions:", "stop reason:", "stopped for:", "question:", "default:"}

// otherKey matches a line that starts with a key of the report's kind that reportKeys does not know.
var otherKey = regexp.MustCompile(`^[A-Z][A-Z ]{2,}:`)

func endsNote(text string) bool {
	l := strings.ToLower(text)
	return otherKey.MatchString(text) || slices.ContainsFunc(reportKeys, func(k string) bool { return strings.HasPrefix(l, k) })
}

var listMark = regexp.MustCompile(`^(?:[-*+]|\d+[.)])\s+`)

// saysNone reports whether a note's text says that there is none.
func saysNone(text string) bool {
	switch strings.ToLower(strings.Trim(text, " .-()<>`")) {
	case "", "none", "n/a", "nothing", "none needed":
		return true
	}
	return false
}

// IntegrationNotes returns the integration: notes of a report, each in full on one line without its key: the text
// after the key with the lines and the code block that continue it, and one note per item of a list under a bare
// key. A note that says none is left out.
func IntegrationNotes(report string) []string {
	const key = "integration:"
	var notes, cur []string // cur: the parts of the note being read
	flush := func() {
		if t := oneLineText(strings.Join(cur, " ")); !saysNone(t) {
			notes = append(notes, t)
		}
		cur = nil
	}
	in, code := false, false       // inside a note; inside a code block that a note opened
	var list, marked, heading bool // the key stood alone; it was a list item; it was a heading
	for _, line := range strings.Split(strings.ReplaceAll(report, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if isFence(t) {
			code = in && !code
			continue
		}
		if code {
			cur = append(cur, t)
			continue
		}
		bare := strings.ReplaceAll(strings.TrimLeft(t, "-*#> \t"), "**", "")
		if strings.HasPrefix(strings.ToLower(bare), key) {
			flush()
			rest := strings.TrimSpace(bare[len(key):])
			in, list, marked, heading = true, rest == "", listMark.MatchString(t), strings.HasPrefix(t, "#")
			cur = []string{rest}
			continue
		}
		if !in {
			continue
		}
		indented := line != "" && (line[0] == ' ' || line[0] == '\t')
		item := listMark.MatchString(t)
		text := strings.Join(cur, "")
		switch {
		case t == "" && (heading || list && text == ""):
			flush() // more may follow
		case t == "", endsNote(bare), strings.HasPrefix(t, "#"), item && marked && !indented,
			text != "" && saysNone(text) && !indented:
			flush()
			in = false
		case list && item:
			flush()
			cur = []string{listMark.ReplaceAllString(t, "")}
		default:
			cur = append(cur, t)
		}
	}
	flush()
	return notes
}

// CheckLine is the `wavego check` command line that runs command, a shell line.
func CheckLine(command string) string {
	if strings.ContainsAny(command, "|&;<>()$`\\\"'*?[]#~{}\n") || envFirst.MatchString(command) {
		return "wavego check -- sh -c '" + strings.ReplaceAll(command, "'", `'\''`) + "'"
	}
	return "wavego check -- " + command
}

// envFirst matches a line that starts with a variable, which only a shell understands.
var envFirst = regexp.MustCompile(`^\s*[A-Za-z_][A-Za-z0-9_]*=`)

var (
	codeSpan = regexp.MustCompile("`([^`]+)`")
	fullLine = regexp.MustCompile(`(?i)\b(integrations?|full)\b`)
)

// FullCheck returns the commands of the plan's full check set, for wavego to run itself: those of the first line of
// its "Check sets" section that speaks of integrations or the full set; without the section, `make check-full`
// or `make check`, when the Makefile of dir has the target. ok is false when they cannot be read for certain;
// a session then reads the plan.
func FullCheck(src core.PlanSource, p *core.Plan, dir string) (commands []string, ok bool) {
	if impl, err := src.ReadFile("IMPLEMENTATION_PLAN.md"); err == nil {
		ids := make([]core.PackageID, 0, len(p.Packages))
		for _, pk := range p.Packages {
			ids = append(ids, pk.ID)
		}
		if s, found := md.Named(impl, "Check sets", ids); found {
			return fullCheckOf(s)
		}
	}
	for _, name := range []string{"GNUmakefile", "makefile", "Makefile"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		for _, target := range []string{"check-full", "check"} {
			if regexp.MustCompile(`(?m)^` + target + `\s*:([^=]|$)`).Match(b) {
				return []string{"make " + target}, true
			}
		}
		return nil, false // make reads the first of these files only
	}
	return nil, false
}

// fullCheckOf reads the full set's commands from a "Check sets" section.
func fullCheckOf(section string) ([]string, bool) {
	var items []string // each list item or paragraph on one line
	for _, line := range strings.Split(section, "\n") {
		t := strings.TrimSpace(line)
		switch {
		case t == "" || strings.HasPrefix(t, "#"):
			items = append(items, "")
		case listMark.MatchString(t) || len(items) == 0 || items[len(items)-1] == "":
			items = append(items, t)
		default:
			items[len(items)-1] += " " + t
		}
	}
	for _, it := range items {
		label, _, found := strings.Cut(it, "`")
		if !found || !fullLine.MatchString(label) {
			continue
		}
		var all, checks []string
		for _, m := range codeSpan.FindAllStringSubmatch(it, -1) {
			c := strings.TrimSpace(m[1])
			if rest, is := strings.CutPrefix(c, "wavego check "); is {
				rest = strings.TrimSpace(rest)
				if !strings.HasPrefix(rest, "-- ") {
					return nil, false // its flags are the session's to follow
				}
				c = strings.TrimSpace(rest[len("-- "):])
				checks = append(checks, c)
			}
			all = append(all, c)
		}
		if len(checks) > 0 {
			all = checks
		}
		for _, c := range all {
			if strings.ContainsAny(c, "<…") {
				return nil, false // a placeholder
			}
		}
		return all, len(all) > 0
	}
	return nil, false
}
