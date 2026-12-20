package landrule

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func at(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }

func pr() core.PullRequest {
	return core.PullRequest{Number: 7, Title: "Add the thing", Author: "octo-user", Head: "feat/demo", Base: "main",
		HeadSHA: "abc", Mergeable: core.MergeableYes}
}

func review(author, state string, min int) core.Review {
	return core.Review{Author: author, State: state, At: at(min)}
}

func comment(id, author, body string, min int) core.Comment {
	return core.Comment{ID: id, ThreadID: "t-" + id, Author: author, Path: "main.go", Line: 3, Body: body, At: at(min)}
}

func ids(cs []core.Comment) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out
}

func TestDecide(t *testing.T) {
	failing := core.Check{Name: "test", State: "fail", RunID: "9"}
	bot := comment("b1", "lint-bot", "consider renaming", 20)
	bot.Bot = true
	resolved := comment("c9", "reviewer", "rename this", 20)
	resolved.Resolved = true
	conflict := pr()
	conflict.Mergeable = core.MergeableConflict
	draft := pr()
	draft.Draft = true
	fork := pr()
	fork.FromFork = true

	cases := []struct {
		name    string
		in      Input
		action  Action
		answer  string
		fix     []string
		suggest []string
		failing int
		waitFor string
		reason  string // a part of the reason
	}{
		// The rows of SPEC §3.
		{name: "row 1: no answer, no comments", in: Input{PR: pr(), Me: "octo-user", Reviewers: []string{"reviewer"}},
			action: Skip, answer: AnswerNone, reason: "not reviewed"},
		{name: "row 1: no answer, failing checks are not touched",
			in:     Input{PR: pr(), Me: "octo-user", Reviewers: []string{"reviewer"}, Checks: []core.Check{failing}},
			action: Skip, answer: AnswerNone, reason: "not reviewed"},
		{name: "row 2: approved, nothing open",
			in:     Input{PR: pr(), Me: "octo-user", Reviewers: []string{"reviewer"}, Reviews: []core.Review{review("reviewer", "approved", 5)}},
			action: Merge, answer: AnswerApproved, reason: "approved"},
		{name: "row 2: /land, nothing open",
			in:     Input{PR: pr(), Me: "octo-user", Reviewers: []string{"reviewer"}, Comments: []core.Comment{comment("c1", "reviewer", "/land", 5)}},
			action: Merge, answer: AnswerLand, reason: "/land"},
		{name: "row 3: approved with comments",
			in: Input{PR: pr(), Me: "octo-user", Reviewers: []string{"reviewer"}, LastPush: at(1),
				Reviews:  []core.Review{review("reviewer", "approved", 5)},
				Comments: []core.Comment{comment("c1", "reviewer", "rename this", 4)}},
			action: FixMerge, answer: AnswerApproved, fix: []string{"c1"}, reason: "1 open comment"},
		{name: "row 3: /land with comments",
			in: Input{PR: pr(), Me: "octo-user", Reviewers: []string{"reviewer"}, LastPush: at(1),
				Comments: []core.Comment{comment("c1", "reviewer", "rename this", 4), comment("c2", "reviewer", "/land", 5)}},
			action: FixMerge, answer: AnswerLand, fix: []string{"c1"}},
		{name: "row 4: no answer with comments",
			in: Input{PR: pr(), Me: "octo-user", Reviewers: []string{"reviewer"},
				Comments: []core.Comment{comment("c1", "reviewer", "rename this", 4)}},
			action: FixMerge, answer: AnswerNone, fix: []string{"c1"}},
		{name: "row 5: changes requested with comments",
			in: Input{PR: pr(), Me: "octo-user", Reviewers: []string{"reviewer"},
				Reviews:  []core.Review{review("reviewer", "changes_requested", 5)},
				Comments: []core.Comment{comment("c1", "reviewer", "rename this", 4)}},
			action: FixWait, answer: AnswerChangesRequested, fix: []string{"c1"}, waitFor: "reviewer"},
		{name: "row 5: /hold with comments",
			in: Input{PR: pr(), Me: "octo-user", Reviewers: []string{"reviewer"},
				Comments: []core.Comment{comment("c1", "reviewer", "rename this", 4), comment("c2", "reviewer", "/hold", 5)}},
			action: FixWait, answer: AnswerHold, fix: []string{"c1"}, waitFor: "reviewer"},
		{name: "row 5: changes requested, nothing open, waits",
			in:     Input{PR: pr(), Me: "octo-user", Reviewers: []string{"reviewer"}, Reviews: []core.Review{review("reviewer", "changes_requested", 5)}},
			action: Skip, answer: AnswerChangesRequested, reason: "waits for the reviewer"},
		{name: "row 6: approved, checks failing",
			in: Input{PR: pr(), Me: "octo-user", Reviewers: []string{"reviewer"}, Reviews: []core.Review{review("reviewer", "approved", 5)},
				Checks: []core.Check{{Name: "lint", State: "pass"}, failing, {Name: "e2e", State: "pending"}}},
			action: FixMerge, answer: AnswerApproved, failing: 1, reason: "1 failing check"},
		{name: "row 6: changes requested, checks failing",
			in: Input{PR: pr(), Me: "octo-user", Reviewers: []string{"reviewer"}, Reviews: []core.Review{review("reviewer", "changes_requested", 5)},
				Checks: []core.Check{failing}},
			action: FixWait, answer: AnswerChangesRequested, failing: 1, waitFor: "reviewer"},
		{name: "row 7: approved, conflict with the base",
			in:     Input{PR: conflict, Me: "octo-user", Reviewers: []string{"reviewer"}, Reviews: []core.Review{review("reviewer", "approved", 5)}},
			action: Merge, answer: AnswerApproved, reason: "a conflict with the base"},

		// The author is the only reviewer.
		{name: "author only reviewer: /land", in: Input{PR: pr(), Me: "octo-user",
			Comments: []core.Comment{comment("c1", "octo-user", "/land", 5)}},
			action: Merge, answer: AnswerLand},
		{name: "author only reviewer: /hold with comments, nobody to ask", in: Input{PR: pr(), Me: "octo-user",
			Comments: []core.Comment{comment("c1", "octo-user", "fix the typo", 4), comment("c2", "octo-user", "/hold", 5)}},
			action: FixWait, answer: AnswerHold, fix: []string{"c1"}, waitFor: ""},
		{name: "author only reviewer: plain comments", in: Input{PR: pr(), Me: "octo-user",
			Comments: []core.Comment{comment("c1", "octo-user", "fix the typo", 4)}},
			action: FixMerge, answer: AnswerNone, fix: []string{"c1"}},
		{name: "author's own review is not an answer", in: Input{PR: pr(), Me: "octo-user",
			Reviews: []core.Review{review("octo-user", "approved", 5)}},
			action: Skip, answer: AnswerNone, reason: "not reviewed"},

		// Newest wins.
		{name: "/hold then a later /land", in: Input{PR: pr(), Me: "octo-user",
			Comments: []core.Comment{comment("c1", "octo-user", "/hold", 4), comment("c2", "octo-user", "/land", 6)}},
			action: Merge, answer: AnswerLand},
		{name: "approval then a later change request by the same reviewer", in: Input{PR: pr(), Me: "octo-user",
			Reviewers: []string{"reviewer"}, Comments: []core.Comment{comment("c1", "reviewer", "and this", 7)},
			Reviews: []core.Review{review("reviewer", "approved", 5), review("reviewer", "changes_requested", 6)}},
			action: FixWait, answer: AnswerChangesRequested, fix: []string{"c1"}, waitFor: "reviewer"},
		{name: "reviews out of order: the newest counts", in: Input{PR: pr(), Me: "octo-user",
			Reviewers: []string{"reviewer"},
			Reviews:   []core.Review{review("reviewer", "approved", 9), review("reviewer", "changes_requested", 6)}},
			action: Merge, answer: AnswerApproved},
		{name: "a commented review is not an answer", in: Input{PR: pr(), Me: "octo-user",
			Reviewers: []string{"reviewer"}, Reviews: []core.Review{review("reviewer", "commented", 5)}},
			action: Skip, answer: AnswerNone},

		// What is open.
		{name: "comments older than the last push are not open", in: Input{PR: pr(), Me: "octo-user",
			Reviewers: []string{"reviewer"}, LastPush: at(10), Reviews: []core.Review{review("reviewer", "approved", 12)},
			Comments: []core.Comment{comment("c1", "reviewer", "rename this", 4), comment("c2", "reviewer", "and that", 11)}},
			action: FixMerge, answer: AnswerApproved, fix: []string{"c2"}},
		{name: "resolved threads are not open", in: Input{PR: pr(), Me: "octo-user",
			Reviewers: []string{"reviewer"}, Reviews: []core.Review{review("reviewer", "approved", 25)},
			Comments: []core.Comment{resolved}},
			action: Merge, answer: AnswerApproved},
		{name: "comments by others are not open", in: Input{PR: pr(), Me: "octo-user",
			Reviewers: []string{"reviewer"}, Reviews: []core.Review{review("reviewer", "approved", 25)},
			Comments: []core.Comment{comment("c1", "passer-by", "rename this", 4), comment("c2", "passer-by", "/hold", 30)}},
			action: Merge, answer: AnswerApproved},
		{name: "reviewer logins match without case", in: Input{PR: pr(), Me: "octo-user",
			Reviewers: []string{"Reviewer"}, Reviews: []core.Review{review("reviewer", "approved", 5)}},
			action: Merge, answer: AnswerApproved},

		// Bots.
		{name: "a bot's approval is not an answer", in: Input{PR: pr(), Me: "octo-user",
			Reviewers: []string{"lint-bot"}, Reviews: []core.Review{{Author: "lint-bot", Bot: true, State: "approved", At: at(5)}}},
			action: Skip, answer: AnswerNone, reason: "not reviewed"},
		{name: "bot comments alone are not a review", in: Input{PR: pr(), Me: "octo-user", BotComments: true,
			Comments: []core.Comment{bot}},
			action: Skip, answer: AnswerNone, reason: "not reviewed"},
		{name: "bot comments not suggested on a plain merge", in: Input{PR: pr(), Me: "octo-user", BotComments: true,
			Reviews: []core.Review{review("reviewer", "approved", 5)}, Reviewers: []string{"reviewer"},
			Comments: []core.Comment{bot}},
			action: Merge, answer: AnswerApproved},
		{name: "bot comments suggested while fixing", in: Input{PR: pr(), Me: "octo-user", BotComments: true,
			Reviews: []core.Review{review("reviewer", "approved", 5)}, Reviewers: []string{"reviewer"},
			Comments: []core.Comment{bot, comment("c1", "reviewer", "rename this", 4)}},
			action: FixMerge, answer: AnswerApproved, fix: []string{"c1"}, suggest: []string{"b1"}, reason: "1 bot suggestion"},
		{name: "bot comments not suggested when the setting is off", in: Input{PR: pr(), Me: "octo-user",
			Reviews: []core.Review{review("reviewer", "approved", 5)}, Reviewers: []string{"reviewer"},
			Comments: []core.Comment{bot, comment("c1", "reviewer", "rename this", 4)}},
			action: FixMerge, answer: AnswerApproved, fix: []string{"c1"}},

		// Skipped outright.
		{name: "a draft is skipped", in: Input{PR: draft, Me: "octo-user", Comments: []core.Comment{comment("c1", "octo-user", "/land", 5)}},
			action: Skip, answer: AnswerNone, reason: "draft"},
		{name: "a fork is skipped", in: Input{PR: fork, Me: "octo-user", Comments: []core.Comment{comment("c1", "octo-user", "/land", 5)}},
			action: Skip, answer: AnswerNone, reason: "fork"},

		// The word.
		{name: "/land inside a sentence is not the word", in: Input{PR: pr(), Me: "octo-user",
			Comments: []core.Comment{comment("c1", "octo-user", "I will /land this later", 5)}},
			action: FixMerge, answer: AnswerNone, fix: []string{"c1"}},
		{name: "/land inside a code block is not the word", in: Input{PR: pr(), Me: "octo-user",
			Comments: []core.Comment{comment("c1", "octo-user", "type this:\n```\n/land\n```", 5)}},
			action: FixMerge, answer: AnswerNone, fix: []string{"c1"}},
		{name: "/land in an indented code block is not the word", in: Input{PR: pr(), Me: "octo-user",
			Comments: []core.Comment{comment("c1", "octo-user", "type this:\n\n    /land", 5)}},
			action: FixMerge, answer: AnswerNone, fix: []string{"c1"}},
		{name: "/land on its own line among text", in: Input{PR: pr(), Me: "octo-user",
			Comments: []core.Comment{comment("c1", "octo-user", "one small thing below\r\n  /land  \r\n", 5)}},
			action: FixMerge, answer: AnswerLand, fix: []string{"c1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := Decide(c.in)
			if d.Action != c.action || d.Answer != c.answer {
				t.Fatalf("got %s/%s, want %s/%s (%s)", d.Action, d.Answer, c.action, c.answer, d.Reason)
			}
			if !reflect.DeepEqual(ids(d.Fix), c.fix) {
				t.Errorf("fix %v, want %v", ids(d.Fix), c.fix)
			}
			if !reflect.DeepEqual(ids(d.Suggest), c.suggest) {
				t.Errorf("suggest %v, want %v", ids(d.Suggest), c.suggest)
			}
			if len(d.Failing) != c.failing {
				t.Errorf("failing %v, want %d", d.Failing, c.failing)
			}
			if d.WaitFor != c.waitFor {
				t.Errorf("wait for %q, want %q", d.WaitFor, c.waitFor)
			}
			if d.Reason == "" || strings.Contains(d.Reason, "\n") || !strings.Contains(d.Reason, c.reason) {
				t.Errorf("reason %q, want one line with %q", d.Reason, c.reason)
			}
		})
	}
}

func TestDecideIsPure(t *testing.T) {
	in := Input{PR: pr(), Me: "octo-user", Comments: []core.Comment{comment("c1", "octo-user", "fix it", 4)}}
	a, b := Decide(in), Decide(in)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("two calls differ: %+v %+v", a, b)
	}
}

func TestWord(t *testing.T) {
	for body, want := range map[string]string{
		"/land":                       AnswerLand,
		"/hold":                       AnswerHold,
		"/hold\n/land":                AnswerLand,
		"> /land":                     "",
		"/landing":                    "",
		"~~~\n/land\n~~~\n/hold":      AnswerHold,
		"````\n```\n/land\n```\n````": "",
		"\t/land":                     "",
		"":                            "",
	} {
		if got := Word(body); got != want {
			t.Errorf("Word(%q) = %q, want %q", body, got, want)
		}
	}
}

func TestOrder(t *testing.T) {
	p := func(n int, head, base string) core.PullRequest {
		return core.PullRequest{Number: n, Head: head, Base: base}
	}
	// A three-deep stack given top down, and one unrelated pull request.
	in := []core.PullRequest{p(3, "feat/c", "feat/b"), p(9, "feat/x", "main"), p(2, "feat/b", "feat/a"), p(1, "feat/a", "main")}
	ordered, deps := Order(in)
	var nums []int
	for _, o := range ordered {
		nums = append(nums, o.Number)
	}
	if want := []int{1, 2, 3, 9}; !reflect.DeepEqual(nums, want) {
		t.Errorf("order %v, want %v", nums, want)
	}
	if want := map[int]int{1: 0, 2: 1, 3: 2, 9: 0}; !reflect.DeepEqual(deps, want) {
		t.Errorf("depends on %v, want %v", deps, want)
	}
	if in[0].Number != 3 {
		t.Error("the input was changed")
	}

	// A cycle does not hang and keeps every pull request.
	ordered, _ = Order([]core.PullRequest{p(1, "a", "b"), p(2, "b", "a")})
	if len(ordered) != 2 {
		t.Errorf("cycle: %v", ordered)
	}
	ordered, deps = Order(nil)
	if len(ordered) != 0 || len(deps) != 0 {
		t.Errorf("empty: %v %v", ordered, deps)
	}
}

// TestDecideReviewed: the owner's say-so (v1.6 SPEC §9). No answer on GitHub is answered "reviewed" and acts
// like /land, with bot comments to fix; an answer on GitHub wins; nothing else is loosened.
func TestDecideReviewed(t *testing.T) {
	failing := core.Check{Name: "test", State: "fail", RunID: "9"}
	pending := core.Check{Name: "e2e", State: "pending"}
	bot1 := comment("b1", "lint-bot", "consider renaming", 20)
	bot1.Bot = true
	bot2 := comment("b2", "review-bot", "this can be nil", 21)
	bot2.Bot = true
	oldBot := comment("b0", "review-bot", "fixed already", 1)
	oldBot.Bot = true
	conflict := pr()
	conflict.Mergeable = core.MergeableConflict
	draft := pr()
	draft.Draft = true
	base := func() Input {
		return Input{PR: pr(), Me: "octo-user", Reviewers: []string{"reviewer"}, Reviewed: true, LastPush: at(2)}
	}
	with := func(f func(*Input)) Input { in := base(); f(&in); return in }

	cases := []struct {
		name    string
		in      Input
		action  Action
		answer  string
		fix     []string
		suggest []string
		failing int
		waitFor string
		reason  string
	}{
		{name: "no answer, nothing open: merge", in: base(),
			action: Merge, answer: AnswerReviewed, reason: "reviewed (say-so): merge when CI is green"},
		{name: "no answer, bot comments are comments to fix",
			in:     with(func(in *Input) { in.Comments = []core.Comment{bot1, bot2, oldBot} }),
			action: FixMerge, answer: AnswerReviewed, fix: []string{"b1", "b2"}, reason: "reviewed (say-so): fix, then merge (2 open comments)"},
		{name: "no answer, bot comments to fix even with suggestions on",
			in:     with(func(in *Input) { in.BotComments = true; in.Comments = []core.Comment{bot1} }),
			action: FixMerge, answer: AnswerReviewed, fix: []string{"b1"}},
		{name: "no answer, a reviewer's comment and a bot's",
			in:     with(func(in *Input) { in.Comments = []core.Comment{comment("c1", "reviewer", "rename this", 4), bot1} }),
			action: FixMerge, answer: AnswerReviewed, fix: []string{"c1", "b1"}},
		{name: "no answer, a failing check is fixed",
			in:     with(func(in *Input) { in.Checks = []core.Check{failing} }),
			action: FixMerge, answer: AnswerReviewed, failing: 1, reason: "1 failing check"},
		{name: "no answer, a pending check: merge only when CI is green",
			in:     with(func(in *Input) { in.Checks = []core.Check{pending} }),
			action: Merge, answer: AnswerReviewed, reason: "merge when CI is green"},
		{name: "no answer, a conflict: brought in before the merge",
			in:     with(func(in *Input) { in.PR = conflict }),
			action: Merge, answer: AnswerReviewed, reason: "a conflict with the base"},
		{name: "a draft is still skipped",
			in:     with(func(in *Input) { in.PR = draft }),
			action: Skip, answer: AnswerNone, reason: "draft"},
		{name: "/hold wins over the say-so",
			in: with(func(in *Input) {
				in.Comments = []core.Comment{comment("c1", "reviewer", "rename this", 4), comment("c2", "reviewer", "/hold", 5)}
			}),
			action: FixWait, answer: AnswerHold, fix: []string{"c1"}, waitFor: "reviewer"},
		{name: "a change request wins over the say-so",
			in: with(func(in *Input) {
				in.Reviews = []core.Review{review("reviewer", "changes_requested", 5)}
				in.Checks = []core.Check{failing}
			}),
			action: FixWait, answer: AnswerChangesRequested, failing: 1, waitFor: "reviewer"},
		{name: "a change request with nothing open still waits",
			in:     with(func(in *Input) { in.Reviews = []core.Review{review("reviewer", "changes_requested", 5)} }),
			action: Skip, answer: AnswerChangesRequested, reason: "waits for the reviewer"},
		{name: "an approval is unchanged: bot comments stay suggestions",
			in: with(func(in *Input) {
				in.BotComments = true
				in.Reviews = []core.Review{review("reviewer", "approved", 5)}
				in.Comments = []core.Comment{bot1, comment("c1", "reviewer", "rename this", 4)}
			}),
			action: FixMerge, answer: AnswerApproved, fix: []string{"c1"}, suggest: []string{"b1"}},
		{name: "/land is unchanged: a plain merge leaves bot comments alone",
			in: with(func(in *Input) {
				in.BotComments = true
				in.Comments = []core.Comment{bot1, comment("c2", "reviewer", "/land", 5)}
			}),
			action: Merge, answer: AnswerLand, reason: "/land"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := Decide(c.in)
			if d.Action != c.action || d.Answer != c.answer {
				t.Fatalf("got %s/%s, want %s/%s (%s)", d.Action, d.Answer, c.action, c.answer, d.Reason)
			}
			if !reflect.DeepEqual(ids(d.Fix), c.fix) {
				t.Errorf("fix %v, want %v", ids(d.Fix), c.fix)
			}
			if !reflect.DeepEqual(ids(d.Suggest), c.suggest) {
				t.Errorf("suggest %v, want %v", ids(d.Suggest), c.suggest)
			}
			if len(d.Failing) != c.failing {
				t.Errorf("failing %v, want %d", d.Failing, c.failing)
			}
			if d.WaitFor != c.waitFor {
				t.Errorf("wait for %q, want %q", d.WaitFor, c.waitFor)
			}
			if d.Reason == "" || strings.Contains(d.Reason, "\n") || !strings.Contains(d.Reason, c.reason) {
				t.Errorf("reason %q, want one line with %q", d.Reason, c.reason)
			}
			if c.in.PR.Mergeable == core.MergeableConflict || len(c.in.Checks) > 0 || c.in.PR.Draft {
				if d.Action == Merge && !strings.Contains(d.Reason, "when CI is green") {
					t.Errorf("a plain merge with a check, a conflict or a draft: %q", d.Reason)
				}
			}
		})
	}
	// Without the say-so the same pull request is not reviewed.
	if d := Decide(with(func(in *Input) { in.Reviewed = false })); d.Action != Skip || d.Answer != AnswerNone {
		t.Fatalf("without Reviewed: %+v", d)
	}
}

func TestAnswerText(t *testing.T) {
	for a, want := range map[string]string{AnswerReviewed: "reviewed (say-so)", AnswerLand: "/land", AnswerHold: "/hold",
		AnswerChangesRequested: "changes requested", AnswerApproved: "approved", AnswerNone: "none"} {
		if got := AnswerText(a); got != want {
			t.Errorf("AnswerText(%q) = %q, want %q", a, got, want)
		}
	}
}

// TestDecideBlockedIsNotFailing: a check that never ran for an account reason is nothing for a session to
// fix; a check that ran and failed still is (v1.8).
func TestDecideBlockedIsNotFailing(t *testing.T) {
	in := Input{PR: pr(), Me: "octo-user", LastPush: at(0),
		Reviews: []core.Review{review("reviewer", "approved", 5)}, Reviewers: []string{"reviewer"},
		Checks: []core.Check{{Name: "build", State: core.CheckFail, Blocked: true, BlockedReason: "billing"}}}
	if d := Decide(in); d.Action != Merge || len(d.Failing) != 0 {
		t.Fatalf("blocked only: %+v", d)
	}
	in.Checks = append(in.Checks, core.Check{Name: "test", State: core.CheckFail})
	if d := Decide(in); d.Action != FixMerge || len(d.Failing) != 1 || d.Failing[0].Name != "test" {
		t.Fatalf("blocked and failed: %+v", d)
	}
}
