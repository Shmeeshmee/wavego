package triage

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/brief"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// nextWithNote is the first line of a next step that resumes a run with a note about a killed command.
const nextWithNote = "resume with a note"

// hold corrects a diagnosis the memory evidence contradicts, and returns the text to write with it; changed is
// false when the diagnosis stands. A named process never gets a plain resume, which would run into the same
// kill; a kill nobody can explain is not called a memory problem.
func hold(r Result, run string, pkgs []brief.TriagePackage) (out Result, text string, changed bool) {
	unknown, explained := "", false
	for _, p := range pkgs {
		if k, ok := p.Memory.Named(); ok && plainResume(r.Next) {
			r.Next, changed = noteNext(r.Next, run, p.ID, k), true
		}
		switch {
		case p.Memory == nil:
		case !p.Memory.Unknown():
			explained = true // this package's kills are for memory, so the kind may well be memory
		case unknown == "":
			unknown = fmt.Sprintf("What killed the session of %s is not known (%s).", p.ID, strings.Join(strings.Fields(p.Memory.End), " "))
		}
	}
	if unknown != "" && !explained && r.Kind == KindMemory {
		r.Kind, r.Cause, changed = KindUnknown, unknown+" The session that looked at it thought:\n\n"+r.Cause, true
	}
	if !changed {
		return r, "", false
	}
	conf := r.Confidence
	if conf == "" {
		conf = "low"
	}
	return r, fmt.Sprintf("## Cause\n\n%s\n\n## Kind\n\n%s\n\n## Next step\n\n%s\n\n## Confidence\n\n%s\n", r.Cause, r.Kind, r.Next, conf), true
}

// plainResume reports whether next begins by resuming the run without a note or a change first.
func plainResume(next string) bool {
	l := strings.ToLower(strings.Trim(firstLine(next), "*_`.:;- "))
	return strings.HasPrefix(l, "resume") && !strings.HasPrefix(l, nextWithNote) ||
		strings.HasPrefix(l, "wavego resume") && !strings.Contains(l, "--note")
}

// barePlain is a plain resume at the start of a next step that says nothing more: "resume", "Resume the run.",
// "**resume as it is**", "`wavego resume <run>`".
var barePlain = regexp.MustCompile("(?i)^[*_`]*(?:wavego resume [^\\s`]+|resume(?: as it is| the run| it| now| again)*)[*_`]*[ \\t]*(?:[.:;,!]|\n|$)[*_`]*")

// noteNext is the next step that replaces next: a resume with a note naming the command and the process. What the
// diagnosis added to its plain resume is kept, without its own resume command.
func noteNext(next, run string, pkg core.PackageID, k core.MemKillData) string {
	where := fmt.Sprintf("the session's memory cap of %s was reached", config.FormatSize(k.Cap))
	if k.Cause == core.KillMachine {
		where = "the machine ran out of memory"
	}
	size := ""
	if k.Bytes > 0 {
		size = " with " + config.FormatSize(k.Bytes)
	}
	note := fmt.Sprintf("Package %s: %s (pid %d) was killed%s when %s.", pkg, k.Process, k.PID, size, where)
	if c := commandLine(k); c != "" {
		note += " It most likely came from this command: " + c + " ."
	}
	note += " Do not run it again unchanged: find out first why it needs that much memory, then run it through wavego check."
	out := nextWithNote + "\n`wavego resume " + run + " --note '" + strings.ReplaceAll(note, "'", `'\''`) + "'`"
	rest := barePlain.ReplaceAllString(strings.TrimSpace(next), "")
	rest = strings.ReplaceAll(rest, "`wavego resume "+run+"`", "the command above")
	if rest = strings.TrimSpace(rest); rest != "" {
		out += "\n\n" + rest
	}
	return out
}

// commandLine is the line of a kill's command that names its process, else its last line, short enough for a note.
func commandLine(k core.MemKillData) string {
	lines := strings.Split(strings.TrimSpace(k.Command), "\n")
	line := lines[len(lines)-1]
	for _, l := range lines {
		if strings.Contains(l, k.Process) {
			line = l
		}
	}
	// A backtick would end the command line the note stands in.
	return clip(strings.ReplaceAll(line, "`", ""), 300)
}
