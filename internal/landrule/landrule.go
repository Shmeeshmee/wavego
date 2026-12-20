// Package landrule decides what a land does with one pull request (v1.4 SPEC §3, INTERFACES §3).
package landrule

import (
	"fmt"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// Input is everything read of one pull request.
type Input struct {
	PR          core.PullRequest
	Me          string
	Reviewers   []string // empty: Me
	Reviews     []core.Review
	Comments    []core.Comment
	Checks      []core.Check
	LastPush    time.Time
	BotComments bool
	Reviewed    bool // the owner's say-so: no answer on GitHub counts as "reviewed" (v1.6 SPEC §9)
}

// Action is what to do with a pull request: "skip" | "merge" | "fix_merge" | "fix_wait".
type Action string

// The actions.
const (
	Skip     Action = "skip"
	Merge    Action = "merge"
	FixMerge Action = "fix_merge"
	FixWait  Action = "fix_wait"
)

// The answers a reviewer can give (Decision.Answer).
const (
	AnswerNone             = "none"
	AnswerApproved         = "approved"
	AnswerLand             = "land"
	AnswerChangesRequested = "changes_requested"
	AnswerHold             = "hold"
	AnswerReviewed         = "reviewed" // the owner's say-so (Input.Reviewed)
)

// SaySo is how the answer "reviewed" reads to a person: the approval came from the owner, not from GitHub.
const SaySo = "reviewed (say-so)"

// AnswerText is how an answer reads in a line for a person: "/land", "/hold", "changes requested",
// "reviewed (say-so)", else the answer itself.
func AnswerText(a string) string {
	switch a {
	case AnswerLand, AnswerHold:
		return "/" + a
	case AnswerChangesRequested:
		return "changes requested"
	case AnswerReviewed:
		return SaySo
	}
	return a
}

// Decision is what Decide made of an Input.
type Decision struct {
	Action  Action
	Answer  string         // "none" | "approved" | "land" | "changes_requested" | "hold" | "reviewed"
	Reason  string         // one line a person can read
	Fix     []core.Comment // what the session must deal with
	Suggest []core.Comment // bot comments, as suggestions
	Failing []core.Check
	WaitFor string // reviewer to ask again, for fix_wait
}

// Decide applies the table of SPEC §3. It is pure: no clock, no calls.
//
// A draft or a pull request from a fork is skipped. The answer is the newest of a review by a reviewer who is
// not the author ("approved" or "changes_requested"; bots never answer) and a comment by a reviewer with
// `/land` or `/hold` on its own line outside a code block. Open comments are the comments by reviewers that
// are newer than LastPush, not in a resolved thread and not only answer words. Bot comments under the same
// conditions are suggestions when the pull request is being fixed and BotComments is on. A check in state
// "fail" is failing and is fixed in the same session as the comments, unless it is blocked: it never ran.
//
// With Reviewed (the owner's say-so, v1.6 SPEC §9), a pull request without an answer on GitHub is answered
// "reviewed", which acts like `/land`, and the open bot comments are comments to fix, not suggestions. An
// answer on GitHub always wins over the say-so.
func Decide(in Input) Decision {
	d := Decision{Answer: AnswerNone}
	if in.PR.Draft {
		d.Action, d.Reason = Skip, "a draft"
		return d
	}
	if in.PR.FromFork {
		d.Action, d.Reason = Skip, "from a fork"
		return d
	}
	reviewers := in.Reviewers
	if len(reviewers) == 0 {
		reviewers = []string{in.Me}
	}
	isReviewer := func(login string) bool {
		for _, r := range reviewers {
			if r != "" && strings.EqualFold(r, login) {
				return true
			}
		}
		return false
	}

	// The answer: the newest word of a reviewer. On equal times the later one in the input wins.
	var answerAt time.Time
	var answerBy string
	found := false
	take := func(answer, by string, at time.Time) {
		if !found || !at.Before(answerAt) {
			d.Answer, answerBy, answerAt, found = answer, by, at, true
		}
	}
	for _, r := range in.Reviews {
		if r.Bot || !isReviewer(r.Author) || strings.EqualFold(r.Author, in.PR.Author) {
			continue
		}
		switch r.State {
		case "approved":
			take(AnswerApproved, r.Author, r.At)
		case "changes_requested":
			take(AnswerChangesRequested, r.Author, r.At)
		}
	}
	for _, c := range in.Comments {
		if c.Bot || !isReviewer(c.Author) {
			continue
		}
		if w := Word(c.Body); w != "" {
			take(w, c.Author, c.At)
		}
	}

	// Open comments and bot suggestions.
	var bots []core.Comment
	for _, c := range in.Comments {
		if c.Resolved || !c.At.After(in.LastPush) {
			continue
		}
		switch {
		case c.Bot:
			bots = append(bots, c)
		case isReviewer(c.Author) && !onlyWords(c.Body):
			d.Fix = append(d.Fix, c)
		}
	}
	for _, ch := range in.Checks {
		if ch.State == "fail" && !ch.Blocked { // a blocked check never ran: nothing to fix (v1.8)
			d.Failing = append(d.Failing, ch)
		}
	}

	if d.Answer == AnswerNone && in.Reviewed {
		d.Answer = AnswerReviewed
		d.Fix = append(d.Fix, bots...)
		bots = nil
	}

	var reason string
	switch d.Answer {
	case AnswerNone:
		if len(d.Fix) == 0 {
			d.Action, d.Fix, d.Failing = Skip, nil, nil
			d.Reason = "not reviewed"
			return d
		}
		d.Action, reason = FixMerge, "comments without an answer: fix, then merge"
	case AnswerApproved, AnswerLand, AnswerReviewed:
		word := "approved"
		switch d.Answer {
		case AnswerLand:
			word = "/land"
		case AnswerReviewed:
			word = SaySo
		}
		if len(d.Fix) == 0 && len(d.Failing) == 0 {
			d.Action, reason = Merge, word+": merge when CI is green"
		} else {
			d.Action, reason = FixMerge, word+": fix, then merge"
		}
	case AnswerChangesRequested, AnswerHold:
		word := "changes requested"
		if d.Answer == AnswerHold {
			word = "/hold"
		}
		if !strings.EqualFold(answerBy, in.PR.Author) {
			d.WaitFor = answerBy
		}
		if len(d.Fix) == 0 && len(d.Failing) == 0 {
			d.Action, d.WaitFor = Skip, ""
			d.Reason = word + " by " + answerBy + " and nothing open to fix: waits for the reviewer"
			return d
		}
		d.Action, reason = FixWait, word+" by "+answerBy+": fix, then wait for the reviewer"
	}
	if in.BotComments && d.Action != Merge {
		d.Suggest = bots
	}
	var parts []string
	if n := len(d.Fix); n > 0 {
		parts = append(parts, plural(n, "open comment"))
	}
	if n := len(d.Failing); n > 0 {
		parts = append(parts, plural(n, "failing check"))
	}
	if n := len(d.Suggest); n > 0 {
		parts = append(parts, plural(n, "bot suggestion"))
	}
	if in.PR.Mergeable == core.MergeableConflict {
		parts = append(parts, "a conflict with the base")
	}
	if len(parts) > 0 {
		reason += " (" + strings.Join(parts, ", ") + ")"
	}
	d.Reason = reason
	return d
}

func plural(n int, s string) string {
	if n == 1 {
		return "1 " + s
	}
	return fmt.Sprintf("%d %ss", n, s)
}

// Word returns the answer word of a comment body: AnswerLand for a line that is only `/land`, AnswerHold for
// one that is only `/hold`, the last such line winning, and "" when there is none. Lines in a fenced or
// indented code block do not count, nor does the word inside a sentence.
func Word(body string) string {
	w := ""
	for _, line := range wordLines(body) {
		switch line.text {
		case "/land":
			w = AnswerLand
		case "/hold":
			w = AnswerHold
		}
	}
	return w
}

// onlyWords reports whether every non-empty line of a body outside a code block is an answer word, so the
// comment asks for nothing to be fixed.
func onlyWords(body string) bool {
	words := 0
	for _, line := range wordLines(body) {
		switch {
		case line.text == "/land" || line.text == "/hold":
			words++
		case line.text != "" || line.code:
			return false
		}
	}
	return words > 0
}

type bodyLine struct {
	text string // trimmed; "" for a line in a code block
	code bool
}

func wordLines(body string) []bodyLine {
	var out []bodyLine
	fence := ""
	for _, raw := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		raw = strings.TrimRight(raw, " \t\r")
		trimmed := strings.TrimLeft(raw, " ")
		indent := len(raw) - len(trimmed)
		if fence != "" {
			if indent < 4 && strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
			out = append(out, bodyLine{code: true})
			continue
		}
		if indent < 4 && (strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")) {
			ch := trimmed[:1]
			n := len(trimmed) - len(strings.TrimLeft(trimmed, ch))
			fence = strings.Repeat(ch, n)
			out = append(out, bodyLine{code: true})
			continue
		}
		if indent >= 4 || strings.HasPrefix(trimmed, "\t") {
			out = append(out, bodyLine{code: trimmed != ""})
			continue
		}
		out = append(out, bodyLine{text: trimmed})
	}
	return out
}

// Order sorts pull requests so that a base comes before what is stacked on it, and returns for each number
// the number it depends on (0 for none). A pull request depends on the one whose head branch is its base.
// Otherwise the order given is kept; a cycle is broken where it is first met.
func Order(prs []core.PullRequest) (ordered []core.PullRequest, dependsOn map[int]int) {
	byHead := map[string]int{} // head branch -> index
	for i, p := range prs {
		if _, ok := byHead[p.Head]; !ok {
			byHead[p.Head] = i
		}
	}
	dependsOn = map[int]int{}
	parent := make([]int, len(prs))
	for i, p := range prs {
		parent[i] = -1
		dependsOn[p.Number] = 0
		if j, ok := byHead[p.Base]; ok && j != i {
			parent[i] = j
			dependsOn[p.Number] = prs[j].Number
		}
	}
	state := make([]int, len(prs)) // 0 new, 1 visiting, 2 done
	var visit func(i int)
	visit = func(i int) {
		if state[i] != 0 {
			return
		}
		state[i] = 1
		if j := parent[i]; j >= 0 {
			visit(j)
		}
		state[i] = 2
		ordered = append(ordered, prs[i])
	}
	for i := range prs {
		visit(i)
	}
	return ordered, dependsOn
}
