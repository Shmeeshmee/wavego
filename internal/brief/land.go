package brief

import (
	_ "embed"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

//go:embed land.md
var landRules string

// LandInput is what the brief of a land's fix session is made from (v1.4 INTERFACES §4).
type LandInput struct {
	PR                              core.PullRequest
	Decision                        landrule.Decision
	Logs                            map[string]string // check name -> log tail
	Worktree, ReportPath, BriefPath string
	Round                           int
	Note                            string // the owner's note for every fix session of the land (v2.16 SPEC N1); "" for none
	CINote                          string // what the land found about the failing checks before this session (v2.25 SPEC L4), such as "re-run failed again"; "" for none
}

// MaxLandNote is the most characters a land's note may have (v2.16 SPEC N1).
const MaxLandNote = 2000

// LandNote returns a land's note trimmed, "" for an empty one, or an error with its length when it is longer
// than MaxLandNote characters.
func LandNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if n := utf8.RuneCountInString(note); n > MaxLandNote {
		return "", fmt.Errorf("the note has %d characters; a land's note has at most %d, so shorten it", n, MaxLandNote)
	}
	return note, nil
}

// landNote is the "A note from the owner" section of a land brief; "" when note is empty.
func landNote(note string) string {
	note = strings.TrimSpace(note)
	if note == "" {
		return ""
	}
	return "## A note from the owner\n\nThe owner gave this land a note; take it into account for every comment and " +
		"check below. Where it and a comment disagree, the note wins.\n\n" + note
}

// Part names of a land brief, for Output.Biggest, besides PartRunner (the header and the land rules) and
// PartSection (the pull request's title and description).
const (
	PartComments = "comments" // comments to fix and suggestions
	PartLogs     = "logs"     // failing checks and their log tails
)

// MaxLogBytes is how much of a failing check's log a land brief carries: the tail, cut on a line start.
const MaxLogBytes = 4000

// Land builds the brief and prompt of a land's fix session: the pull request, each comment to deal with,
// the bot suggestions apart, each failing check with the tail of its log, and the rules of H5. The caller
// writes them to disk.
func Land(in LandInput) (Output, error) {
	if in.PR.Number <= 0 {
		return Output{}, errors.New("brief: the land brief needs a pull request number; read the pull request first")
	}
	for name, p := range map[string]string{"worktree": in.Worktree, "report path": in.ReportPath,
		"brief path": in.BriefPath} {
		if !filepath.IsAbs(p) {
			return Output{}, fmt.Errorf("brief: the %s %q is not an absolute path; pass an absolute one", name, p)
		}
	}
	round := in.Round
	if round < 1 {
		round = 1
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

	// The header.
	pr := in.PR
	title := oneLine(pr.Title)
	if title == "" {
		title = "(no title)"
	}
	var h strings.Builder
	fmt.Fprintf(&h, "# Land brief: pull request #%d %s\n\n", pr.Number, title)
	if pr.URL != "" {
		fmt.Fprintf(&h, "- Pull request: %s\n", pr.URL)
	}
	if pr.Author != "" {
		fmt.Fprintf(&h, "- Author: `%s`\n", pr.Author)
	}
	fmt.Fprintf(&h, "- Branch: `%s` into `%s`\n", pr.Head, pr.Base)
	fmt.Fprintf(&h, "- Round: %d\n", round)
	fmt.Fprintf(&h, "- Worktree: `%s`\n- Report: `%s`\n- This brief: `%s`\n", in.Worktree, in.ReportPath, in.BriefPath)
	if r := oneLine(in.Decision.Reason); r != "" {
		fmt.Fprintf(&h, "- Why this session: %s\n", r)
	}
	switch in.Decision.Answer {
	case landrule.AnswerChangesRequested, landrule.AnswerHold:
		h.WriteString("- After your fix the pull request is pushed and waits for the reviewer; it does not merge now.\n")
	case landrule.AnswerApproved, landrule.AnswerLand, landrule.AnswerNone:
		h.WriteString("- After your fix and green checks the pull request merges, unless you disagree with a comment.\n")
	case landrule.AnswerReviewed:
		h.WriteString("- Answer: " + landrule.SaySo + ". The owner reviewed this pull request and said so to wavego; " +
			"there is no answer on GitHub. Comments of review bots are comments to deal with, each with a REPLY line.\n")
		h.WriteString("- After your fix and green checks the pull request merges, unless you disagree with a comment.\n")
	}
	part(h.String())

	// The land rules.
	part(strings.NewReplacer(
		"{number}", strconv.Itoa(pr.Number),
		"{worktree}", in.Worktree,
		"{head}", pr.Head,
		"{report}", in.ReportPath,
	).Replace(landRules))

	// What failed after the earlier round.
	if round > 1 {
		var r strings.Builder
		if len(in.Decision.Failing) == 0 {
			fmt.Fprintf(&r, "# Round %d\n\nThe fix of round %d was pushed. This round is for what \"Why this session\" "+
				"above says, such as a base that changed and no longer merges; the commits of round %d are on the branch.",
				round, round-1, round-1)
		} else {
			fmt.Fprintf(&r, "# Round %d\n\nThe fix of round %d was pushed, and CI failed after it. ", round, round-1)
			r.WriteString("These checks failed after round " + strconv.Itoa(round-1) + ":\n")
			for _, c := range in.Decision.Failing {
				fmt.Fprintf(&r, "\n- `%s`", c.Name)
			}
			r.WriteString("\n\nThe commits of round " + strconv.Itoa(round-1) + " are on the branch; build on " +
				"them. Make these checks pass and change nothing else. Comments already answered in round " +
				strconv.Itoa(round-1) + " need no new REPLY line.")
		}
		part(r.String())
	}

	// The pull request itself.
	name = PartSection
	body := strings.TrimSpace(pr.Body)
	if body == "" {
		body = "(no description)"
	}
	part("# The pull request\n\nTitle: " + title + "\n\nDescription:\n\n" + quote(body))

	// The comments to deal with, and the suggestions apart, after the owner's note (v2.16 SPEC N1).
	name = PartComments
	part(landNote(in.Note))
	var c strings.Builder
	c.WriteString("# Comments to deal with\n\n")
	if len(in.Decision.Fix) == 0 {
		c.WriteString("None. No REPLY line is needed.")
	} else {
		c.WriteString("Each needs one REPLY line in the report, with its id exactly as given.")
		for _, cm := range in.Decision.Fix {
			c.WriteString("\n\n" + comment("Comment", cm))
		}
	}
	part(c.String())
	if len(in.Decision.Suggest) > 0 {
		var s strings.Builder
		s.WriteString("# Suggestions (from review bots, not a review)\n\nThese are not from a person. Take one " +
			"only when it is right and small; a suggestion needs no REPLY line.")
		for _, cm := range in.Decision.Suggest {
			s.WriteString("\n\n" + comment("Suggestion", cm))
		}
		part(s.String())
	}

	// The failing checks with the tail of each log.
	name = PartLogs
	if len(in.Decision.Failing) > 0 {
		var l strings.Builder
		l.WriteString("# Failing checks\n\nMake each pass. The log is the tail of the check's output.")
		if note := strings.TrimRight(oneLine(in.CINote), "."); note != "" {
			l.WriteString("\n\nWhat wavego found before this session: " + note + ". If the cause is outside this " +
				"pull request's changes, see \"When the failure is not in this pull request\" above.")
		}
		for _, ch := range in.Decision.Failing {
			fmt.Fprintf(&l, "\n\n## Check `%s`\n\n", ch.Name)
			log := strings.TrimSpace(in.Logs[ch.Name])
			if log == "" {
				l.WriteString("(no log was found; run the check yourself)")
				continue
			}
			log = tail(log, MaxLogBytes)
			f := fence(log)
			l.WriteString(f + "\n" + log + "\n" + f)
		}
		part(l.String())
	}

	text := b.String() + "\n"
	best, n := "", -1
	for _, p := range []string{PartRunner, PartSection, PartComments, PartLogs} {
		if sizes[p] > n {
			best, n = p, sizes[p]
		}
	}
	return Output{Brief: text, Prompt: landPrompt(in, round), Bytes: len(text), Biggest: best}, nil
}

// landPrompt is the short message that starts a land's fix session.
func landPrompt(in LandInput, round int) string {
	p := fmt.Sprintf("Fix pull request #%d (land, round %d). Read the brief at %s and follow it. "+
		"Work only in %s. Write the report to %s; your final message is the whole report.",
		in.PR.Number, round, in.BriefPath, in.Worktree, in.ReportPath)
	if strings.TrimSpace(in.Note) != "" {
		p += " The owner left a note for this land: read \"A note from the owner\" in the brief first."
	}
	return p
}

// comment writes one comment of a land brief: id, author, place and text.
func comment(kind string, c core.Comment) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## %s `%s`\n\n", kind, c.ID)
	fmt.Fprintf(&b, "- Id: `%s`\n", c.ID)
	author := c.Author
	if author == "" {
		author = "(unknown)"
	}
	if c.Bot {
		author += " (bot)"
	}
	fmt.Fprintf(&b, "- Author: `%s`\n", author)
	switch {
	case c.Path != "" && c.Line > 0:
		fmt.Fprintf(&b, "- File: `%s`, line %d\n", c.Path, c.Line)
	case c.Path != "":
		fmt.Fprintf(&b, "- File: `%s`\n", c.Path)
	default:
		b.WriteString("- On the conversation, not on a line\n")
	}
	body := strings.TrimSpace(c.Body)
	if body == "" {
		body = "(empty)"
	}
	b.WriteString("\n" + quote(body))
	return b.String()
}

// quote puts each line of s behind "> ".
func quote(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i, l := range lines {
		if l == "" {
			lines[i] = ">"
		} else {
			lines[i] = "> " + l
		}
	}
	return strings.Join(lines, "\n")
}

// tail returns the last max bytes of s, starting on a line, with a note that the start was cut.
func tail(s string, max int) string {
	if len(s) <= max {
		return s
	}
	t := s[len(s)-max:]
	if i := strings.IndexByte(t, '\n'); i >= 0 && i < len(t)-1 {
		t = t[i+1:]
	} else {
		// One long line: skip to a rune start.
		for len(t) > 0 && t[0]&0xC0 == 0x80 {
			t = t[1:]
		}
	}
	return fmt.Sprintf("[... the first %d bytes of the log are cut ...]\n", len(s)-len(t)) + t
}

// fence returns a backtick fence longer than any backtick run in s.
func fence(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	if longest < 3 {
		longest = 2
	}
	return strings.Repeat("`", longest+1)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Reply is one reply a land session asks to post. Verdict: "fixed" | "answered" | "disagree".
type Reply struct{ CommentID, Verdict, Text string }

// The verdicts of a Reply.
const (
	VerdictFixed    = "fixed"
	VerdictAnswered = "answered"
	VerdictDisagree = "disagree"
)

// LandReplies reads the report of a land session: lines "REPLY <comment id> <verdict>: <text>", the text
// running until the next REPLY line or a line starting with "STATUS:". A REPLY line that does not have this
// form, or names another verdict, is ignored (and still ends the text before it). When an id appears twice the
// last reply wins, in the place of the first.
func LandReplies(report string) []Reply {
	var out []Reply
	at := map[string]int{}
	cur := -1 // index in out of the reply whose text is being read; -1 for none
	var text []string
	flush := func() {
		if cur >= 0 {
			// A report wrapped in a code fence ends with the fence; it is not part of the text.
			for len(text) > 1 && (strings.TrimSpace(text[len(text)-1]) == "" || isFence(strings.TrimSpace(text[len(text)-1]))) {
				text = text[:len(text)-1]
			}
			out[cur].Text = strings.TrimSpace(strings.Join(text, "\n"))
		}
		cur, text = -1, nil
	}
	for _, line := range strings.Split(strings.ReplaceAll(report, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		lead := strings.TrimLeft(t, "-*> \t")
		lead = strings.TrimPrefix(lead, "**")
		if strings.HasPrefix(lead, "STATUS:") {
			flush()
			continue
		}
		if lead == "REPLY" || strings.HasPrefix(lead, "REPLY ") {
			flush()
			r, first, ok := parseReply(lead)
			if !ok {
				continue
			}
			if i, seen := at[r.CommentID]; seen {
				out[i] = r
				cur = i
			} else {
				at[r.CommentID] = len(out)
				out = append(out, r)
				cur = len(out) - 1
			}
			text = []string{first}
			continue
		}
		if cur >= 0 {
			text = append(text, strings.TrimRight(line, " \t"))
		}
	}
	flush()
	return out
}

// parseReply reads "REPLY <id> <verdict>: <text>" and returns the reply and the text on its line.
func parseReply(line string) (Reply, string, bool) {
	rest := strings.TrimSpace(strings.TrimPrefix(line, "REPLY"))
	colon := strings.IndexByte(rest, ':')
	if colon < 0 {
		return Reply{}, "", false
	}
	head := strings.Fields(rest[:colon])
	if len(head) != 2 {
		return Reply{}, "", false
	}
	id := strings.Trim(head[0], "`")
	verdict := strings.ToLower(strings.Trim(head[1], "`*"))
	if id == "" {
		return Reply{}, "", false
	}
	switch verdict {
	case VerdictFixed, VerdictAnswered, VerdictDisagree:
	default:
		return Reply{}, "", false
	}
	return Reply{CommentID: id, Verdict: verdict}, strings.TrimSpace(rest[colon+1:]), true
}
