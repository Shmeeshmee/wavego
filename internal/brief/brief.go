// Package brief writes the briefs and prompts of package and integration sessions (SPEC §6, §5.4).
package brief

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
)

//go:embed runner.md
var runnerRules string

// PackageInput is everything a package's brief is made from.
type PackageInput struct {
	Plan                                              *core.Plan
	Pkg                                               core.Package
	RepoRoot, Worktree, Branch, ReportPath, BriefPath string
	NotesFile                                         string
	Resume                                            string // not empty: a resume; the reason the package was left
	// InlineFile and InlineTotal are run.inline_file and run.inline_total (v1.7 SPEC §2): the bytes of one
	// file of the section's Reads line that goes into the brief whole, and of all of them. InlineFile 0
	// turns inlining off and leaves the brief as in v1.6.
	InlineFile, InlineTotal int64

	// The fields of v1.9 (INTERFACES §4).
	Source     core.PlanSource // where the plan's files are read from; nil: the folder RepoRoot/Plan.Dir
	PlanDir    string          // the run folder's copy of the plan, given to the session; "": none
	Carried    []string        // "1.3: wiring: ..." lines carried to the last batch
	NoProgress bool            // a stored plan: there is no PROGRESS.md

	// Continue is set when the package continues from a branch a stopped session left (v2.5 SPEC §3); nil
	// for a fresh package.
	Continue *ContinueInfo

	// NoteFromOwner is the note of `wavego resume --note` (v2.12 SPEC Q5), given to every session the resume
	// starts or continues under "A note from the owner"; "" for none.
	NoteFromOwner string

	// SessionContainers is containers.mode = "session": the session starts its services itself and keeps them
	// (v2.34 SPEC C4). False, the default mode: they run only while a check needs them.
	SessionContainers bool
}

// ContinueInfo is what the "Continue from here" section of a continued package's brief says (v2.5 SPEC §3).
type ContinueInfo struct {
	Reason     string   // why the previous session was stopped
	Log        []string // git log --oneline base..HEAD
	Files      []string // the files changed on the branch
	PrevReport string   // the previous session's last report; "" when there is none
}

// Output is a package's brief and the prompt that points the session at it.
type Output struct {
	Brief, Prompt string
	Bytes         int    // size of the brief
	Biggest       string // the name of its largest part: "rules", "section", "interfaces", "tickets", "notes", "runner"
	// The reads of the package's section (v1.7 INTERFACES §2): the files put in whole, those given as an
	// outline, and those that were not found; Bytes is also the size without them, BytesWithInlined with.
	Inlined, Outlined, Missing []string
	BytesWithInlined           int
	// SharedBytes is the length of the brief's shared prefix (v2.20 SPEC C1): its first SharedBytes bytes are
	// the same for every package of the run.
	SharedBytes int
}

// Part names of a brief, for Output.Biggest. The header, the resume note and both sets of runner rules
// count as "runner"; the plan's shared sections as "rules".
const (
	PartRunner     = "runner"
	PartRules      = "rules"
	PartSection    = "section"
	PartInterfaces = "interfaces"
	PartTickets    = "tickets"
	PartNotes      = "notes"
)

// sections is what brief needs from internal/plan; a variable so a test can swap it.
type sections interface {
	Section(md []byte, id core.PackageID) (string, error)
	Named(md []byte, heading string, ids []core.PackageID) (string, bool)
	InterfaceRefs(section string) []string
	NumberedSection(md []byte, n string) (string, bool)
}

type planSections struct{}

func (planSections) Section(md []byte, id core.PackageID) (string, error) {
	return plan.Section(md, id)
}
func (planSections) Named(md []byte, h string, ids []core.PackageID) (string, bool) {
	return plan.Named(md, h, ids)
}
func (planSections) InterfaceRefs(s string) []string { return plan.InterfaceRefs(s) }
func (planSections) NumberedSection(md []byte, n string) (string, bool) {
	return plan.NumberedSection(md, n)
}

var md sections = planSections{}

// planRuleHeadings are the sections of IMPLEMENTATION_PLAN.md every brief carries, when present.
var planRuleHeadings = []string{"Rules for every package", "Check sets", "Definition of done"}

// Package builds the brief and prompt of one package session. The caller writes them to disk.
func Package(in PackageInput) (Output, error) {
	if in.Plan == nil {
		return Output{}, errors.New("brief: no plan given; load the plan before building a brief")
	}
	for name, p := range map[string]string{"repository root": in.RepoRoot, "worktree": in.Worktree,
		"report path": in.ReportPath, "brief path": in.BriefPath} {
		if !filepath.IsAbs(p) {
			return Output{}, fmt.Errorf("brief: the %s %q is not an absolute path; pass an absolute one", name, p)
		}
	}
	src := source(in.Source, in.RepoRoot, in.Plan)
	planDir := src.Path()
	shown := planDir // the folder the brief names as the plan's
	if in.PlanDir != "" {
		shown = in.PlanDir
	}
	implPath := filepath.Join(planDir, "IMPLEMENTATION_PLAN.md")
	impl, err := src.ReadFile("IMPLEMENTATION_PLAN.md")
	if err != nil {
		return Output{}, fmt.Errorf("brief: cannot read %s: %w; every plan needs one", implPath, err)
	}
	own, err := md.Section(impl, in.Pkg.ID)
	if err != nil || strings.TrimSpace(own) == "" {
		if err == nil {
			err = errors.New("empty section")
		}
		return Output{}, fmt.Errorf("brief: package %s has no section in %s (%v); add a heading that starts with %q",
			in.Pkg.ID, implPath, err, string(in.Pkg.ID)+" ")
	}

	var b strings.Builder
	sizes := map[string]int{}
	name := PartRunner
	part := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(s)
		sizes[name] += len(s)
	}

	// 1. The shared prefix (v2.20 SPEC C1): the parts that are the same, byte for byte, for every package of the
	// run, so a session's prompt cache can reuse them. The built-in runner rules carry only the run's values.
	part(strings.NewReplacer(
		"{plan}", in.Plan.Dir,
		"{prefix}", in.Plan.Prefix,
	).Replace(runnerRules))

	// 2. The repository's own runner rules.
	if s, ok := readOptional(filepath.Join(in.RepoRoot, ".wavego", "RUNNER.md")); ok {
		part("# Rules of this repository\n\n" + s)
	}

	// 3. The plan's shared rules.
	// A shared section stops at the first package heading inside it (SPEC §5), so the package's own section
	// is never included twice.
	name = PartRules
	ids := make([]core.PackageID, 0, len(in.Plan.Packages)+1)
	for _, p := range in.Plan.Packages {
		ids = append(ids, p.ID)
	}
	ids = append(ids, in.Pkg.ID)
	for _, h := range planRuleHeadings {
		if s, ok := md.Named(impl, h, ids); ok {
			part(s)
		}
	}
	// The separator before the next part belongs to the prefix too: it is the same for every package.
	shared := b.Len()
	if shared > 0 {
		shared += len("\n\n")
	}

	// The per-package header: who, where, what.
	name = PartRunner
	title := in.Pkg.Title
	if title == "" {
		title = "(no title)"
	}
	part(fmt.Sprintf("# Brief: package %s %s\n\n%s\n- Worktree: `%s`\n- Branch: `%s`\n"+
		"- Report: `%s`\n- This brief: `%s`",
		in.Pkg.ID, title, planLine(in.Plan, planDir, in.PlanDir), in.Worktree, in.Branch, in.ReportPath, in.BriefPath))
	if in.Resume != "" {
		part(fmt.Sprintf("## This is a resume\n\nThe package was started before and left: %s\n\n"+
			"The worktree holds what the earlier session did. Look at `git status` and `git log` first, keep what "+
			"is sound, and finish the package from there.", strings.TrimSpace(in.Resume)))
	}

	if in.Continue != nil {
		part(continueSection(*in.Continue, in.Plan.Prefix, in.Pkg.ID, in.Branch))
	}
	if note := OwnerNote(in.NoteFromOwner); note != "" {
		part(note)
	}

	// The services rule, only for a plan that uses the setting (v1.4 SPEC §6).
	if svc, set := in.Plan.ServicesFor(in.Pkg.ID); set {
		part(ServicesRule(svc, in.SessionContainers))
	}

	if in.NoProgress {
		part(noProgress)
	}

	// 4. The package's own section.
	name = PartSection
	part(own)

	// The files of its Reads line, after the section and before the interfaces (v1.7 SPEC §2, §8). They are
	// left out of the part sizes and of Bytes.
	var reads inlined
	if in.InlineFile > 0 {
		line := ReadsLine(own)
		look := lookup{dirs: []string{in.Worktree, in.RepoRoot}, src: src, shown: shown}
		reads = inlineReads(look.sections(line), ParseReads(line), look, in.InlineFile, in.InlineTotal)
		if t := strings.TrimSpace(reads.text); t != "" {
			b.WriteString("\n\n" + t)
			reads.text = "\n\n" + t
		}
	}

	// 5. The INTERFACES.md sections it names.
	name = PartInterfaces
	ifaces, _ := src.ReadFile("INTERFACES.md")
	part(interfaces(ifaces, filepath.Join(shown, "INTERFACES.md"), own))

	// 6. Tickets.
	name = PartTickets
	if s, ok := readSource(src, "tickets/"+string(in.Pkg.ID)+".md"); ok {
		part("# Tickets\n\n" + s)
	} else if s, ok := readOptional(filepath.Join(in.RepoRoot, ".claude", "runs", in.Plan.Prefix, string(in.Pkg.ID)+".tickets.md")); ok {
		part("# Tickets\n\n" + s)
	}

	// 7. Notes: the --notes file wins over notes/<pkg>.txt.
	name = PartNotes
	if in.NotesFile != "" {
		s, ok := readOptional(in.NotesFile)
		if !ok {
			return Output{}, fmt.Errorf("brief: cannot read the notes file %s; check the --notes path", in.NotesFile)
		}
		part("# Notes for this run\n\n" + s)
	} else if s, ok := readSource(src, "notes/"+string(in.Pkg.ID)+".txt"); ok {
		part("# Notes for this run\n\n" + s)
	}

	// The wiring notes of earlier batches, carried to the last batch (v1.9 N6).
	if len(in.Carried) > 0 {
		part(carried(in.Carried))
	}

	text := b.String() + "\n"
	return Output{Brief: text, Prompt: prompt(in), Bytes: len(text) - len(reads.text), Biggest: biggest(sizes),
		Inlined: reads.inlined, Outlined: reads.outlined, Missing: reads.missing, BytesWithInlined: len(text),
		SharedBytes: shared}, nil
}

// ServicesRule is a prompt's one rule on what a session may start with Docker: nothing for "none", the whole
// stack for "all", else exactly the named services of the repository's compose file, always in the worktree's
// own compose project. Services run only while a check needs them (v2.34 SPEC C1 to C3), so the rule gives the
// check's flag; heldBySession is containers.mode = "session", where the session starts them itself.
func ServicesRule(services []string, heldBySession bool) string {
	var names []string
	all := false
	for _, s := range services {
		switch s {
		case core.ServicesAll:
			all = true
		case core.ServicesNone, "":
		default:
			names = append(names, s)
		}
	}
	const head = "## Services\n\n"
	if !all && len(names) == 0 {
		return head + "Start no container: no `docker compose up`, no `docker run`. This package needs none; tests " +
			"that need a service are out of its scope, so say so in the report instead."
	}
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = "`" + n + "`"
	}
	list := strings.Join(quoted, ", ")
	switch {
	case !heldBySession && all:
		return head + "You may use the whole stack of the repository's compose file, in this worktree's own compose " +
			"project. " + checkServicesRule("all", "Name single services instead of `all` when the command needs only those.")
	case !heldBySession:
		return head + fmt.Sprintf("You may use exactly these services of the repository's compose file: %s, in this "+
			"worktree's own compose project. ", list) +
			checkServicesRule(strings.Join(names, ","), "Any other service is refused; leave out those the command does not need.")
	case all:
		return head + "You may start the whole stack of the repository's compose file, in this worktree's own compose " +
			"project: run `docker compose up -d` from the worktree, never from another checkout."
	}
	return head + fmt.Sprintf("You may start exactly these services of the repository's compose file: %s, in this "+
		"worktree's own compose project: run `docker compose up -d %s` from the worktree. Start nothing else, no "+
		"other service and no `docker run`.", list, strings.Join(names, " "))
}

// checkServicesRule is how a session uses its services through `wavego check`: value is the longest --services
// value it may give, which says what else it may put there.
func checkServicesRule(value, which string) string {
	flag := "wavego check --services " + value
	return "wavego starts them for the check that needs them and stops them when they are idle:\n\n" +
		"- Never start or stop a container by hand: no `docker compose up`, no `docker compose down`, no `docker run`.\n" +
		"- Run every command that needs a service as `" + flag + " -- <command>`, also where a plan or a prompt gives " +
		"the check without the flag. " + which + " Run checks that need no service without it.\n" +
		"- Give the command tool its longest time limit for such a check: it may first wait for room, then for the " +
		"services to start.\n" +
		"- Exit status 75 is not a failed check: there was no room for the containers yet. Run the same command again, " +
		"at once and unchanged, until it runs; your place in the queue is kept for a few minutes only.\n" +
		"- \"Connection refused\", or a host name that is not found, in a test means that the `--services` flag is " +
		"missing or does not name that service. Fix the command, not the code.\n" +
		"- Write the code and the unit tests first, then run the checks that need services together, one right after " +
		"the other: the services stay up for a short time between them, and other packages wait for their memory.\n" +
		"- For work by hand with a service, such as a look into a database, add `--hold`: `" + flag +
		" --hold 10m -- <command>` keeps it up that long after the command, at most 30m. Hold only for that."
}

// biggest returns the part with the most bytes; a tie goes to the earlier part of the brief.
func biggest(sizes map[string]int) string {
	best, n := "", -1
	for _, p := range []string{PartRunner, PartRules, PartSection, PartInterfaces, PartTickets, PartNotes} {
		if sizes[p] > n {
			best, n = p, sizes[p]
		}
	}
	return best
}

// prompt is the short message that starts a package session.
func prompt(in PackageInput) string {
	var p strings.Builder
	fmt.Fprintf(&p, "Implement package %s of the plan %s. Read the brief at %s and follow it. "+
		"Work only in %s. Write the report to %s; your final message is the whole report.",
		in.Pkg.ID, in.Plan.Dir, in.BriefPath, in.Worktree, in.ReportPath)
	if in.Resume != "" {
		fmt.Fprintf(&p, " This is a resume: the package was left (%s); the brief says how to go on.",
			shorten(strings.Join(strings.Fields(in.Resume), " "), 100))
	}
	if strings.TrimSpace(in.NoteFromOwner) != "" {
		p.WriteString(" The owner left a note for this run: read \"A note from the owner\" in the brief first.")
	}
	return p.String()
}

func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-3]) + "..."
}

// interfaces returns the INTERFACES.md sections a package section names, or the file's headings when it
// names none. data is the file, path the name the brief gives it. Empty when the file does not exist.
func interfaces(data []byte, path, own string) string {
	if data == nil {
		return ""
	}
	refs := md.InterfaceRefs(own)
	var b strings.Builder
	if len(refs) == 0 {
		fmt.Fprintf(&b, "# Interfaces\n\nYour section names no part of `%s`. Its headings, to open only "+
			"what you need:\n", path)
		for _, h := range headings(data) {
			b.WriteString("\n- " + h)
		}
		return b.String()
	}
	fmt.Fprintf(&b, "# Interfaces (from `%s`)", path)
	seen := map[string]bool{}
	for _, n := range refs {
		if seen[n] {
			continue
		}
		seen[n] = true
		if s, ok := md.NumberedSection(data, n); ok {
			b.WriteString("\n\n" + strings.TrimSpace(s))
		} else {
			fmt.Fprintf(&b, "\n\n(§%s is named by the section but not found in `%s`.)", n, path)
		}
	}
	return b.String()
}

// headings lists the markdown headings of a file, outside code fences.
func headings(data []byte) []string {
	var out []string
	fence := false
	for _, line := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(line)
		if isFence(t) {
			fence = !fence
			continue
		}
		if fence || !strings.HasPrefix(t, "#") {
			continue
		}
		text := strings.TrimLeft(t, "#")
		if text == "" || text[0] != ' ' {
			continue
		}
		out = append(out, t)
	}
	return out
}

func isFence(t string) bool { return strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") }

// readOptional returns a file's trimmed content when it exists and is not empty.
func readOptional(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	s := strings.TrimSpace(string(data))
	return s, s != ""
}

// IntegrationInput is everything a batch's integration prompt is made from.
type IntegrationInput struct {
	Plan                                     *core.Plan
	Batch                                    int
	Packages                                 []core.PackageID
	RepoRoot, RunDir, ReportsDir, ReportPath string
	Reports                                  map[core.PackageID]string // absolute paths
	Digests                                  map[core.PackageID]string // filled by the caller with Digest(report text)

	// v1.9: where the plan's files are read from (nil: the folder RepoRoot/Plan.Dir), the run folder's copy
	// of the plan given to the session ("": none), and a plan that keeps no PROGRESS.md.
	Source     core.PlanSource
	PlanDir    string
	NoProgress bool

	// NoteFromOwner is the note of the resume that runs the integration again (v2.12 SPEC Q5); "" for none.
	NoteFromOwner string

	// Finish is set for the finishing session of a graph run, whose packages are merged already (v2.33 SPEC G3).
	Finish *Finishing

	SessionContainers bool // as in PackageInput
}

// Integration builds the prompt of a batch's integration session: a header with the absolute report paths,
// each report's digest and the plan's shared sections, then the integration prompt (the plan's INTEGRATE.md,
// else the built-in one) with its placeholders filled.
func Integration(in IntegrationInput) (string, error) {
	if in.Plan == nil {
		return "", errors.New("brief: no plan given; load the plan before building the integration prompt")
	}
	src := source(in.Source, in.RepoRoot, in.Plan)
	data, _, err := IntegratePrompt(src, in.Batch)
	if err != nil {
		return "", err
	}
	ids := make([]string, len(in.Packages))
	for i, id := range in.Packages {
		ids[i] = string(id)
	}
	batch := strconv.Itoa(in.Batch)

	var h strings.Builder
	fmt.Fprintf(&h, "# wavego: integration of batch %s\n\n", batch)
	h.WriteString("These paths are the ones that count; where the prompt below names other report paths " +
		"(such as `.claude/runs/...`), use these instead.\n\n")
	if in.PlanDir != "" {
		h.WriteString(planLine(in.Plan, src.Path(), in.PlanDir) + "\n")
	}
	fmt.Fprintf(&h, "- Run folder: `%s`\n", in.RunDir)
	fmt.Fprintf(&h, "- Package reports folder: `%s`\n", in.ReportsDir)
	for _, id := range in.Packages {
		p, ok := in.Reports[id]
		if !ok {
			p = "(no report)"
		}
		fmt.Fprintf(&h, "- Report of %s: `%s`\n", id, p)
	}
	fmt.Fprintf(&h, "- Write the batch report to: `%s` (it must contain `STATUS: done` on its own line when the "+
		"batch is integrated; your final message is the whole report)\n", in.ReportPath)
	if svc, set := plan.IntegrationServices(in.Plan); set {
		h.WriteString("\n" + ServicesRule(svc, in.SessionContainers) + "\n")
	}
	if len(in.Digests) > 0 {
		h.WriteString("\n## Digests of the reports\n\nEach package's `STATUS`, `COMMIT`, `integration:` and " +
			"`wiring:` lines and its questions for a person. Work from these where the prompt below says to read " +
			"the reports; open a full report only when its digest is not enough.\n")
		for _, id := range in.Packages {
			p, ok := in.Reports[id]
			if !ok {
				p = "(no report)"
			}
			d := strings.TrimSpace(in.Digests[id])
			if d == "" {
				d = "(empty: the report has none of these lines)"
			}
			fmt.Fprintf(&h, "\n### %s (`%s`)\n\n````\n%s\n````\n", id, p, d)
		}
	}
	if in.Finish != nil {
		h.WriteString("\n" + in.Finish.section())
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

	body := strings.NewReplacer(
		"{packages}", strings.Join(ids, " "),
		"{batch}", batch,
		"{prefix}", in.Plan.Prefix,
		"{run_dir}", in.RunDir,
		"{reports_dir}", in.ReportsDir,
		"{report}", in.ReportPath,
	).Replace(data)
	return h.String() + "\n---\n\n" + strings.TrimSpace(body) + "\n", nil
}

// digestKeys are the line starts a digest keeps, lower case.
var digestKeys = []string{"status:", "commit:", "integration:", "wiring:", "questions for a person:", "questions:"}

// Digest returns the lines of a report an integration needs: STATUS, COMMIT, every integration: and wiring:
// line and QUESTIONS FOR A PERSON, each with its indented continuation lines. Everything else is dropped.
func Digest(report string) string {
	var out []string
	keep := false // the previous line was kept, so an indented line after it continues it
	for _, line := range strings.Split(strings.ReplaceAll(report, "\r\n", "\n"), "\n") {
		line = strings.TrimRight(line, " \t")
		if line == "" {
			keep = false
			continue
		}
		if keep && (line[0] == ' ' || line[0] == '\t') {
			out = append(out, line)
			continue
		}
		keep = false
		t := strings.TrimSpace(line)
		if isFence(t) {
			continue
		}
		t = strings.TrimLeft(t, "-*#> \t")
		t = strings.ReplaceAll(t, "**", "")
		lt := strings.ToLower(t)
		for _, k := range digestKeys {
			if strings.HasPrefix(lt, k) {
				out = append(out, t)
				keep = true
				break
			}
		}
	}
	return strings.Join(out, "\n")
}

// Status returns "done", "stopped" or "" from the first STATUS line of a report (v2.5 SPEC §4). A STATUS
// line outside code fences decides first, as before; a report with none there is read again with one wrapping
// fence stripped and the text before its first PACKAGE: or STATUS: line skipped. Keys are read in bold, under
// a heading mark or a list mark, and in any case.
func Status(report string) string {
	s, _ := ReadStatus(report)
	return s
}

// ReadStatus is Status with the reason a report gives neither "done" nor "stopped": an error wrapping
// core.ErrReportUnreadable that quotes the report's first 200 characters.
func ReadStatus(report string) (string, error) {
	lines := strings.Split(strings.ReplaceAll(report, "\r\n", "\n"), "\n")
	v, found := statusOutsideFences(lines)
	if !found {
		v = statusWrapped(lines)
	}
	if v != "" {
		return v, nil
	}
	return "", fmt.Errorf("%w; it begins %s", core.ErrReportUnreadable, reportExcerpt(report))
}

// reportExcerpt quotes the first 200 characters of a report on one line.
func reportExcerpt(report string) string {
	r := []rune(strings.TrimSpace(report))
	if len(r) == 0 {
		return "with nothing: it is empty"
	}
	if len(r) > 200 {
		return fmt.Sprintf("%q…", string(r[:200]))
	}
	return fmt.Sprintf("%q", string(r))
}

// reportKey returns the line with its list, quote and heading marks and its bold or italic stars removed, and
// the key it starts with, lower case ("status", "package"), or "".
func reportKey(line string) (string, string) {
	t := strings.TrimLeft(strings.TrimSpace(line), "-*#> \t")
	t = strings.ReplaceAll(t, "*", "")
	lt := strings.ToLower(t)
	for _, k := range []string{"status:", "package:"} {
		if strings.HasPrefix(lt, k) {
			return t, strings.TrimSuffix(k, ":")
		}
	}
	return t, ""
}

// statusValue reads the value of a STATUS line: "done", "stopped" or "".
func statusValue(t string) string {
	v := strings.ToLower(strings.TrimSpace(t[len("status:"):]))
	v = strings.Trim(v, "`_ .")
	switch v {
	case "done", "stopped":
		return v
	}
	return ""
}

// statusOutsideFences reads the first STATUS line outside code fences; found is false when there is none.
func statusOutsideFences(lines []string) (v string, found bool) {
	fence := false
	for _, line := range lines {
		if isFence(strings.TrimSpace(line)) {
			fence = !fence
			continue
		}
		if fence {
			continue
		}
		if t, k := reportKey(line); k == "status" {
			return statusValue(t), true
		}
	}
	return "", false
}

// statusWrapped reads a report that sits inside a code fence, possibly after some text: from the first line
// that starts with PACKAGE: or STATUS:, wherever it is, to the next fence line, the first STATUS line decides.
func statusWrapped(lines []string) string {
	start := -1
	for i, line := range lines {
		if _, k := reportKey(line); k != "" {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	for _, line := range lines[start:] {
		if isFence(strings.TrimSpace(line)) {
			return ""
		}
		if t, k := reportKey(line); k == "status" {
			return statusValue(t)
		}
	}
	return ""
}

// continueSection is the "Continue from here" part of a continued package's brief (v2.5 SPEC §3): why the
// earlier session was stopped, what it committed, its last report, and to finish without redoing.
func continueSection(c ContinueInfo, prefix string, id core.PackageID, branch string) string {
	var b strings.Builder
	b.WriteString("## Continue from here\n\n")
	reason := strings.TrimSpace(c.Reason)
	if reason == "" {
		reason = "no reason was recorded"
	}
	fmt.Fprintf(&b, "An earlier session of this package was stopped: %s. Its work is committed on `%s`; the branch "+
		"was not reset.\n\n", oneLineText(reason), branch)
	b.WriteString("Commits beyond the base (`git log --oneline base..HEAD`):\n\n")
	if len(c.Log) == 0 {
		b.WriteString("(none listed)\n\n")
	} else {
		b.WriteString("```\n" + strings.Join(c.Log, "\n") + "\n```\n\n")
	}
	b.WriteString("Files changed on the branch:\n\n")
	if len(c.Files) == 0 {
		b.WriteString("(none listed)\n\n")
	}
	for _, f := range c.Files {
		fmt.Fprintf(&b, "- `%s`\n", f)
	}
	if len(c.Files) > 0 {
		b.WriteString("\n")
	}
	if r := strings.TrimSpace(c.PrevReport); r != "" {
		b.WriteString("The previous session's last report:\n\n")
		for _, l := range strings.Split(r, "\n") {
			b.WriteString(strings.TrimRight("> "+l, " ") + "\n")
		}
		b.WriteString("\n")
	} else {
		b.WriteString("The previous session left no report.\n\n")
	}
	fmt.Fprintf(&b, "Look at `git log` and `git status` first. Finish the remaining steps of the package and do not "+
		"redo the committed ones. Your final commit follows the usual name: `%s(%s): <short summary>`.", prefix, id)
	return b.String()
}

// OwnerNote is the "A note from the owner" section that carries a resume's note (v2.12 SPEC Q5) to a brief, an
// integration prompt or the message that continues a session; "" when note is empty.
func OwnerNote(note string) string {
	note = strings.TrimSpace(note)
	if note == "" {
		return ""
	}
	return "## A note from the owner\n\nThe owner resumed the run with this note; take it into account in this " +
		"session.\n\n" + note
}

// oneLineText joins the lines of s into one.
func oneLineText(s string) string { return strings.Join(strings.Fields(s), " ") }
