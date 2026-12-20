package ticketplan

import (
	_ "embed"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

//go:embed brief.md
var briefRules string

// The most of the issue and of CLAUDE.md that goes into the brief, in bytes; the rest is cut with a note.
const (
	maxIssueText  = 48 << 10
	maxClaudeText = 16 << 10
)

// BriefInput is what the planning brief is made of.
type BriefInput struct {
	Issue    core.Issue
	ClaudeMD string // the repository's CLAUDE.md at the base, "" when it has none
	Base     string // the branch the worktree is a detached copy of
	Worktree string // where the session runs
	Out      string // the only folder it may write into
	Turns    int    // its turn limit
}

// Brief returns the planning brief: the embedded rules with the issue, marked as data, and CLAUDE.md filled in.
func Brief(in BriefInput) string {
	ticket, header := "GitHub issue #"+strconv.Itoa(in.Issue.Number), "# issue:"
	if in.Issue.Key != "" {
		ticket, header = "Jira issue "+oneLine(in.Issue.Key), "# jira:"
	}
	r := strings.NewReplacer(
		"{ticket}", ticket,
		"{ticketheader}", header,
		"{base}", in.Base,
		"{worktree}", in.Worktree,
		"{out}", in.Out,
		"{turns}", strconv.Itoa(in.Turns),
		"{issue}", fenced("text", issueText(in.Issue, maxIssueText)),
		"{claude}", claudeText(in.ClaudeMD),
	)
	return r.Replace(briefRules)
}

// issueText is the issue as plain text: title, author, body and comments, cut to max bytes.
func issueText(is core.Issue, max int) string {
	var b strings.Builder
	if is.Key != "" {
		fmt.Fprintf(&b, "Key: %s\n", oneLine(is.Key))
	}
	fmt.Fprintf(&b, "Title: %s\n", oneLine(is.Title))
	if is.Author != "" {
		fmt.Fprintf(&b, "Opened by: %s\n", is.Author)
	}
	b.WriteString("\n")
	if body := strings.TrimSpace(is.Body); body != "" {
		b.WriteString(body + "\n")
	} else {
		b.WriteString("(no description)\n")
	}
	for _, c := range is.Comments {
		who := c.Author
		if who == "" {
			who = "someone"
		}
		if c.Bot {
			who += " (bot)"
		}
		when := ""
		if !c.At.IsZero() {
			when = ", " + c.At.UTC().Format(time.RFC3339)
		}
		fmt.Fprintf(&b, "\n--- comment by %s%s ---\n%s\n", who, when, strings.TrimSpace(c.Body))
	}
	return cut(b.String(), max, "the issue")
}

// claudeText is CLAUDE.md fenced, or a line saying there is none.
func claudeText(md string) string {
	if strings.TrimSpace(md) == "" {
		return "The repository has no CLAUDE.md at its root."
	}
	return fenced("markdown", cut(strings.TrimSpace(md)+"\n", maxClaudeText, "CLAUDE.md"))
}

// cut keeps the first max bytes of s, on a line boundary, with a note naming what was cut.
func cut(s string, max int, what string) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	if i := strings.LastIndexByte(s, '\n'); i > 0 {
		s = s[:i+1]
	}
	return s + fmt.Sprintf("\n(%s is longer; the rest is cut)\n", what)
}

// fenced puts s between backtick fences longer than any run of backticks in it, so nothing in s can end the
// fence early.
func fenced(lang, s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", max(3, longest+1))
	if !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	return fence + lang + "\n" + s + fence
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
