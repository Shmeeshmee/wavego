package brief

import (
	_ "embed"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

//go:embed triage.md
var triageRules string

// MaxTriageBytes is the size a triage brief stays under (v2.0 SPEC §4): long reports, logs and sections are cut
// to fit, the logs first by lines and then by bytes.
const MaxTriageBytes = 60000

// TriageLogLines is how many of the last lines of a package's log a triage brief carries.
const TriageLogLines = 200

// PartPackages names the part of a triage brief that holds the packages that did not finish, for
// Output.Biggest, besides PartRunner (the header and the rules) and PartSection (the run's summary).
const PartPackages = "packages"

// TriagePackage is one package (or integration) of the run that did not finish, as a triage brief shows it.
type TriagePackage struct {
	ID       core.PackageID
	Status   string // failed | left | interrupted | ...
	FailedAt string // "<stage>: <reason>", "" when unknown
	Report   string // the package's report.md, "" when it wrote none
	Log      string // its log, rendered; the brief keeps the last TriageLogLines lines
	// CheckName and Check are the last failing check and its log; both "" when no check failed.
	CheckName, Check string
	Section          string // the package's section of the plan, "" when it was not found
	Memory           *MemoryEvidence
}

// MemoryEvidence is what wavego recorded of a package's kills for memory, or of a kill nobody can explain.
type MemoryEvidence struct {
	Kills []core.MemKillData // of its last session, oldest first
	End   string             // how that session ended, in wavego's words; "" when no kill ended it
	Cause string             // the kill cause of that end, one of core's Kill causes
}

// Named returns the last kill whose process is known.
func (m *MemoryEvidence) Named() (core.MemKillData, bool) {
	if m != nil {
		for i := len(m.Kills) - 1; i >= 0; i-- {
			if m.Kills[i].Process != "" {
				return m.Kills[i], true
			}
		}
	}
	return core.MemKillData{}, false
}

// Unknown reports whether the session ended by a kill and nothing says whose. It may have lived through others that
// are known.
func (m *MemoryEvidence) Unknown() bool { return m != nil && m.Cause == core.KillUnknown }

// text writes the evidence as a list.
func (m *MemoryEvidence) text() string {
	var b strings.Builder
	if m.End != "" {
		b.WriteString("- The session's end: " + oneLine(m.End) + "\n")
	}
	if m.Unknown() {
		b.WriteString("- What ended the session is not known. Say so, and do not blame wavego for it.\n")
	}
	const most = 5
	for i, k := range m.Kills {
		if i < len(m.Kills)-most {
			continue
		}
		fmt.Fprintf(&b, "- Kill %d: ", i+1)
		if k.Cause == core.KillMachine {
			fmt.Fprintf(&b, "the machine ran out of memory, not the session's cap of %s; ", config.FormatSize(k.Cap))
		} else {
			fmt.Fprintf(&b, "the session's cap of %s was reached; ", config.FormatSize(k.Cap))
		}
		if k.Process == "" {
			b.WriteString("the process is not known")
		} else {
			fmt.Fprintf(&b, "process `%s` (pid %d)", k.Process, k.PID)
			if k.Bytes > 0 {
				b.WriteString(" had " + config.FormatSize(k.Bytes))
			} else {
				b.WriteString(", its size is not known")
			}
		}
		if k.SampleAgeMS > 0 {
			fmt.Fprintf(&b, "; the last memory sample was %.1f s old and read %s", float64(k.SampleAgeMS)/1000, config.FormatSize(k.SampleBytes))
		}
		b.WriteString("\n")
		if k.Command != "" {
			b.WriteString("  The command it most likely came from: " + oneLine(tail(k.Command, 600)) + "\n")
		}
	}
	return b.String()
}

// TriageInput is what the brief of a run's triage session is made from (v2.0 SPEC §4).
type TriageInput struct {
	Run, Status, Repo  string // the run id, how it ended, and the run checkout the session runs in
	BriefPath, OutPath string // where the brief is written, and where wavego writes the diagnosis
	MaxTurns           int
	Timeout            time.Duration
	Summary            string // the run's summary
	Packages           []TriagePackage
}

// Triage builds the brief and prompt of a run's triage session: the rules (read only, the form of the
// diagnosis), the run's summary, and each package that did not finish with its report, the tail of its log,
// its failing check's tail and its section of the plan. The brief stays under MaxTriageBytes. The caller
// writes it to disk.
func Triage(in TriageInput) (Output, error) {
	if strings.TrimSpace(in.Run) == "" {
		return Output{}, errors.New("brief: the triage brief needs the run id")
	}
	for name, p := range map[string]string{"checkout": in.Repo, "brief path": in.BriefPath, "diagnosis path": in.OutPath} {
		if !filepath.IsAbs(p) {
			return Output{}, fmt.Errorf("brief: the %s %q is not an absolute path; pass an absolute one", name, p)
		}
	}
	status := in.Status
	if status == "" {
		status = "stopped"
	}

	var h strings.Builder
	fmt.Fprintf(&h, "# Triage brief: run %s\n\n", in.Run)
	fmt.Fprintf(&h, "- Run: `%s`, ended %s\n", in.Run, status)
	fmt.Fprintf(&h, "- Checkout: `%s` (read only)\n", in.Repo)
	fmt.Fprintf(&h, "- This brief: `%s`\n", in.BriefPath)
	fmt.Fprintf(&h, "- The diagnosis goes to: `%s` (wavego writes your final message there)\n", in.OutPath)
	rules := strings.NewReplacer(
		"{run}", in.Run,
		"{status}", status,
		"{repo}", in.Repo,
		"{out}", in.OutPath,
		"{turns}", strconv.Itoa(in.MaxTurns),
		"{timeout}", timeoutText(in.Timeout),
	).Replace(triageRules)
	head := strings.TrimSpace(h.String()) + "\n\n" + strings.TrimSpace(rules)

	summary := strings.TrimSpace(in.Summary)
	if summary == "" {
		summary = "(no summary)"
	}
	summary = "# The run's summary\n\n" + cutHead(summary, 8000)

	// What is left for the packages, shared out evenly; a package's share is split between its four parts.
	const margin = 1500
	avail := MaxTriageBytes - len(head) - len(summary) - margin
	n := len(in.Packages)
	shown := n
	const minShare = 2400
	if n > 0 && avail/n < minShare {
		shown = avail / minShare
		if shown < 1 {
			shown = 1
		}
	}
	share := 0
	if shown > 0 {
		share = avail / shown
	}

	var p strings.Builder
	p.WriteString("# Packages that did not finish")
	if n == 0 {
		p.WriteString("\n\nNone: every package finished or did not start. Look at the summary and its warnings.")
	}
	for _, pk := range in.Packages[:shown] {
		p.WriteString("\n\n" + triagePackage(pk, share))
	}
	if shown < n {
		var rest []string
		for _, pk := range in.Packages[shown:] {
			rest = append(rest, string(pk.ID))
		}
		fmt.Fprintf(&p, "\n\n%d more did not finish and are left out to keep this brief short: %s. Their reports are "+
			"in the run folder under packages/<id>/report.md.", n-shown, strings.Join(rest, ", "))
	}
	pkgs := p.String()

	text := head + "\n\n" + summary + "\n\n" + pkgs + "\n"
	sizes := map[string]int{PartRunner: len(head), PartSection: len(summary), PartPackages: len(pkgs)}
	best, most := "", -1
	for _, name := range []string{PartRunner, PartSection, PartPackages} {
		if sizes[name] > most {
			best, most = name, sizes[name]
		}
	}
	prompt := fmt.Sprintf("Diagnose why the wavego run %s ended %s. Read the brief at %s and follow it. You may only "+
		"read and search; change nothing. Your final message is the diagnosis, in the form the brief gives.",
		in.Run, status, in.BriefPath)
	return Output{Brief: text, Prompt: prompt, Bytes: len(text), Biggest: best}, nil
}

// triagePackage writes one package of a triage brief within about share bytes.
func triagePackage(pk TriagePackage, share int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Package %s (%s", pk.ID, orNone(pk.Status, "did not finish"))
	if pk.FailedAt != "" {
		b.WriteString(", at " + oneLine(pk.FailedAt))
	}
	b.WriteString(")\n\n")
	block := func(title, text, none string, max int, cut func(string, int) string) {
		b.WriteString("### " + title + "\n\n")
		text = strings.TrimSpace(text)
		if text == "" {
			b.WriteString(none + "\n\n")
			return
		}
		text = cut(text, max)
		f := fence(text)
		b.WriteString(f + "\n" + text + "\n" + f + "\n\n")
	}
	if pk.Memory != nil {
		b.WriteString("### Memory evidence, collected by wavego\n\n" + pk.Memory.text() + "\n")
	}
	body := share - b.Len() - 300
	if body < 800 {
		body = 800
	}
	block("Report", pk.Report, "(it wrote no report)", body*25/100, cutHead)
	block(fmt.Sprintf("Log, the last %d lines", TriageLogLines), lastLines(pk.Log, TriageLogLines),
		"(no log was found)", body*35/100, tail)
	if pk.CheckName != "" || pk.Check != "" {
		block("Failing check `"+orNone(pk.CheckName, "check")+"`", pk.Check, "(its log was not found)", body*20/100, tail)
	} else {
		b.WriteString("### Failing check\n\nNo check of this package failed.\n\n")
	}
	block("Its section of the plan", pk.Section, "(the section was not found)", body*20/100, cutHead)
	return strings.TrimRight(b.String(), "\n")
}

// lastLines returns the last n lines of s, with a note of how many were cut before them.
func lastLines(s string, n int) string {
	s = strings.TrimRight(s, "\n")
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	return fmt.Sprintf("[... the first %d lines of the log are cut ...]\n", len(lines)-n) + strings.Join(lines[len(lines)-n:], "\n")
}

// cutHead returns the first max bytes of s, ended on a line, with a note that the rest was cut.
func cutHead(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max < 0 {
		max = 0
	}
	t := s[:max]
	if i := strings.LastIndexByte(t, '\n'); i > 0 {
		t = t[:i]
	} else {
		for len(t) > 0 && !utf8.ValidString(t) {
			t = t[:len(t)-1]
		}
	}
	return t + fmt.Sprintf("\n[... the last %d bytes are cut ...]", len(s)-len(t))
}

func orNone(s, none string) string {
	if strings.TrimSpace(s) == "" {
		return none
	}
	return s
}

// timeoutText writes a session's time limit for the rules: "10 minutes", or "the run's time limit".
func timeoutText(d time.Duration) string {
	switch {
	case d <= 0:
		return "the time wavego gives you"
	case d%time.Minute == 0 && d >= time.Minute:
		m := int(d / time.Minute)
		if m == 1 {
			return "1 minute"
		}
		return strconv.Itoa(m) + " minutes"
	default:
		return d.String()
	}
}
