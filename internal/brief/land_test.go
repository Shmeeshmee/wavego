package brief

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

func landInput() LandInput {
	return LandInput{
		PR: core.PullRequest{Number: 42, URL: "https://github.com/octo-user/example-app/pull/42",
			Title: "Add the export button", Body: "Adds an export button.\n\nSecond paragraph.",
			Author: "octo-user", Head: "feat/demo", Base: "main"},
		Decision: landrule.Decision{
			Action: landrule.FixMerge, Answer: landrule.AnswerApproved, Reason: "approved with comments",
			Fix: []core.Comment{
				{ID: "c-101", ThreadID: "t-1", Author: "octo-user", Path: "web/export.go", Line: 17,
					Body: "Rename this to ExportCSV.\nAnd add a test."},
				{ID: "c-102", Author: "octo-user", Body: "Why is the button grey?"},
			},
			Suggest: []core.Comment{
				{ID: "c-900", ThreadID: "t-9", Author: "lint-bot[bot]", Bot: true, Path: "web/export.go", Line: 3,
					Body: "Consider a constant here."},
			},
			Failing: []core.Check{{Name: "test", State: core.CheckFail, RunID: "77"}},
		},
		Logs:       map[string]string{"test": "line one\nFAIL: TestExport\n"},
		Worktree:   "/home/user/github.com/example-app-land-42",
		ReportPath: "/home/user/.local/share/wavego/projects/example-app/runs/land-20261205-120000/prs/42/report.md",
		BriefPath:  "/home/user/.local/share/wavego/projects/example-app/runs/land-20261205-120000/prs/42/brief.md",
		Round:      1,
	}
}

func mustLand(t *testing.T, in LandInput) Output {
	t.Helper()
	out, err := Land(in)
	if err != nil {
		t.Fatalf("Land: %v", err)
	}
	return out
}

func wantIn(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(text, p) {
			t.Errorf("missing %q in:\n%s", p, text)
		}
	}
}

func TestLandListsComments(t *testing.T) {
	out := mustLand(t, landInput())
	b := out.Brief
	wantIn(t, b,
		"# Land brief: pull request #42 Add the export button",
		"> Adds an export button.", "> Second paragraph.",
		"## Comment `c-101`", "- Id: `c-101`", "- Author: `octo-user`", "- File: `web/export.go`, line 17",
		"> Rename this to ExportCSV.\n> And add a test.",
		"## Comment `c-102`", "- On the conversation, not on a line", "> Why is the button grey?",
	)
	if out.Bytes != len(b) {
		t.Errorf("Bytes = %d, want %d", out.Bytes, len(b))
	}
}

func TestLandSuggestionsApartAndMarked(t *testing.T) {
	b := mustLand(t, landInput()).Brief
	comments := strings.Index(b, "# Comments to deal with")
	sugg := strings.Index(b, "# Suggestions (from review bots, not a review)")
	if comments < 0 || sugg < 0 || sugg < comments {
		t.Fatalf("suggestions not in their own section after the comments:\n%s", b)
	}
	if i := strings.Index(b, "c-900"); i < sugg {
		t.Errorf("the bot comment appears before the suggestions section")
	}
	wantIn(t, b[sugg:], "## Suggestion `c-900`", "- Author: `lint-bot[bot] (bot)`", "- File: `web/export.go`, line 3",
		"> Consider a constant here.", "needs no REPLY line")
	if strings.Contains(b[comments:sugg], "c-900") {
		t.Errorf("the bot comment is listed as a comment to fix")
	}

	in := landInput()
	in.Decision.Suggest = nil
	if b := mustLand(t, in).Brief; strings.Contains(b, "# Suggestions") {
		t.Errorf("a suggestions section with no suggestions")
	}
}

func TestLandFailingChecksWithLogTail(t *testing.T) {
	in := landInput()
	var log strings.Builder
	log.WriteString("FIRST-LINE-OF-LOG\n")
	for log.Len() < 3*MaxLogBytes {
		log.WriteString("noise noise noise noise noise noise noise noise\n")
	}
	log.WriteString("FAIL: TestExport (0.01s)\n```\nnot a fence of the brief\n")
	in.Logs = map[string]string{"test": log.String()}
	in.Decision.Failing = append(in.Decision.Failing, core.Check{Name: "lint", State: core.CheckFail})
	b := mustLand(t, in).Brief

	i := strings.Index(b, "# Failing checks")
	if i < 0 {
		t.Fatalf("no failing checks section:\n%s", b)
	}
	sec := b[i:]
	wantIn(t, sec, "## Check `test`", "FAIL: TestExport (0.01s)", "of the log are cut", "````\n",
		"## Check `lint`", "(no log was found; run the check yourself)")
	if strings.Contains(sec, "FIRST-LINE-OF-LOG") {
		t.Errorf("the head of a long log was kept")
	}
	if len(sec) > MaxLogBytes+1000 {
		t.Errorf("the failing checks section is %d bytes; the log was not cut to size", len(sec))
	}

	in.Decision.Failing = nil
	if b := mustLand(t, in).Brief; strings.Contains(b, "# Failing checks") {
		t.Errorf("a failing checks section with no failing check")
	}
}

func TestLandRules(t *testing.T) {
	b := mustLand(t, landInput()).Brief
	wantIn(t, b,
		"Change nothing beyond what is asked",
		"## When you disagree", "`disagree` reply", "waits for the reviewer instead of merging",
		"REPLY <comment id> fixed: <what you changed>",
		"REPLY <comment id> answered: <the answer>",
		"REPLY <comment id> disagree: <why you changed nothing>",
		"STATUS: done | stopped",
		"pull request #42", "`/home/user/github.com/example-app-land-42`", "branch `feat/demo`",
	)
	for _, p := range []string{"{number}", "{worktree}", "{head}", "{report}"} {
		if strings.Contains(b, p) {
			t.Errorf("placeholder %s left in the brief", p)
		}
	}
}

func TestLandRoundTwo(t *testing.T) {
	in := landInput()
	if b := mustLand(t, in).Brief; strings.Contains(b, "# Round") {
		t.Errorf("round 1 has a round section")
	}
	in.Round = 2
	in.Decision.Fix = nil
	in.Decision.Suggest = nil
	b := mustLand(t, in).Brief
	wantIn(t, b, "- Round: 2", "# Round 2", "The fix of round 1 was pushed, and CI failed after it",
		"These checks failed after round 1:\n\n- `test`", "# Comments to deal with\n\nNone.")
}

func TestLandPromptShort(t *testing.T) {
	in := landInput()
	out := mustLand(t, in)
	if n := len(out.Prompt); n >= 600 {
		t.Errorf("prompt is %d characters, want under 600: %s", n, out.Prompt)
	}
	wantIn(t, out.Prompt, "#42", in.BriefPath, in.Worktree, in.ReportPath, "round 1")
}

func TestLandErrors(t *testing.T) {
	in := landInput()
	in.PR.Number = 0
	if _, err := Land(in); err == nil {
		t.Errorf("no error without a number")
	}
	in = landInput()
	in.Worktree = "relative/path"
	if _, err := Land(in); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("err = %v, want one about an absolute path", err)
	}
}

func TestTail(t *testing.T) {
	if got := tail("short", 10); got != "short" {
		t.Errorf("tail of a short log = %q", got)
	}
	got := tail("aaaa\nbbbb\ncccc\n", 8)
	if !strings.HasSuffix(got, "\ncccc\n") || strings.Contains(got, "bbbb") {
		t.Errorf("tail = %q, want it to start on a line", got)
	}
	got = tail(strings.Repeat("é", 20), 9)
	if !strings.HasSuffix(got, "éééé") || strings.ContainsRune(got, '�') {
		t.Errorf("tail cut a rune: %q", got)
	}
}

func TestLandReplies(t *testing.T) {
	report := "Some words before.\n" +
		"REPLY c-101 fixed: Renamed to ExportCSV\n" +
		"and added TestExportCSV.\n" +
		"\n" +
		"REPLY c-102 answered: It is grey while the export runs.\n" +
		"REPLY c-103 disagree: The name is used by the public API;\n" +
		"renaming it would break callers.\n" +
		"REPLY broken line without a colon\n" +
		"this line belongs to no reply\n" +
		"REPLY c-104 maybe: not a verdict\n" +
		"REPLY c-105: no verdict\n" +
		"REPLY c-101 fixed: Renamed to ExportCSV, second try.\n" +
		"STATUS: done\n" +
		"COMMIT: abc1234\n" +
		"CHECKS: make test passed\n"
	got := LandReplies(report)
	want := []Reply{
		{CommentID: "c-101", Verdict: VerdictFixed, Text: "Renamed to ExportCSV, second try."},
		{CommentID: "c-102", Verdict: VerdictAnswered, Text: "It is grey while the export runs."},
		{CommentID: "c-103", Verdict: VerdictDisagree, Text: "The name is used by the public API;\nrenaming it would break callers."},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("LandReplies =\n%#v\nwant\n%#v", got, want)
	}
}

func TestLandRepliesFencedAndEmpty(t *testing.T) {
	report := "```\nSTATUS: done\nREPLY 2001 Fixed: Done.\nMore text.\n```\n"
	got := LandReplies(report)
	want := []Reply{{CommentID: "2001", Verdict: VerdictFixed, Text: "Done.\nMore text."}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("LandReplies = %#v, want %#v", got, want)
	}
	if got := LandReplies("STATUS: stopped\n"); len(got) != 0 {
		t.Errorf("replies from a report with none: %#v", got)
	}
}

// TestLandReviewedBotCommentsToFix: with the owner's say-so the brief says where the answer came from, and the
// bot comments are comments to deal with (each needs a REPLY line), not suggestions.
func TestLandReviewedBotCommentsToFix(t *testing.T) {
	in := landInput()
	bot := core.Comment{ID: "c-900", ThreadID: "t-9", Author: "lint-bot[bot]", Bot: true, Path: "web/export.go", Line: 3,
		Body: "Consider a constant here."}
	in.Decision.Answer = landrule.AnswerReviewed
	in.Decision.Fix = append(in.Decision.Fix, bot)
	in.Decision.Suggest = nil
	b := mustLand(t, in).Brief
	wantIn(t, b, "- Answer: reviewed (say-so).", "Comments of review bots are comments to deal with",
		"## Comment `c-900`", "- Author: `lint-bot[bot] (bot)`", "the pull request merges")
	if strings.Contains(b, "# Suggestions") {
		t.Errorf("a bot comment to fix is listed as a suggestion:\n%s", b)
	}
}

// TestLandSharedDocument: the land rules say what to do with a conflict in a shared document (v2.26 SPEC S1).
func TestLandSharedDocument(t *testing.T) {
	wantIn(t, mustLand(t, landInput()).Brief,
		"shared document both plans changed", "both plans' additions, in a sensible order, and drop neither.")
}
