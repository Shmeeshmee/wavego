package jira_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/jira"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// The ticket flow does not import jira today; this external test package keeps it so if it ever does.

// ownComments are wavego's own ticket comments, filled in as the ticket flow fills them.
func ownComments() []string {
	foot := tickets.Footer("wgo-20261220-101500")
	return []string{
		fmt.Sprintf(tickets.CommentQuestion, "- Which repository holds the API?\n- Should `wavego check` run first?") + foot,
		fmt.Sprintf(tickets.CommentRunning, "Adds the export button.\n\nPackages:\n- 1.1 export handler\n- 1.2 button\n\n"+
			"Files:\n- `internal/export/export.go`\n- `web/button.js`\n\n"+fmt.Sprintf(tickets.CommentRunningAfter, "`wgo-20261219-090000`"), "wavego") + foot,
		fmt.Sprintf(tickets.CommentReview, 12, 3.46, fmt.Sprintf(tickets.CommentNotes, "- Open https://example.com/pr/12 and click Export.\n- Look at `export.go`."), "wavego:merge") + foot,
		fmt.Sprintf(tickets.CommentBlockedPlan, "the plan has 8 packages, more than 6", "wavego") + tickets.Footer(tickets.CommentNoRun),
		fmt.Sprintf(tickets.CommentBlockedRun, "Cause: `go vet` failed in 1.2.\nNext: fix the test, see https://example.atlassian.net/browse/APP-12.", "wavego") + foot,
		fmt.Sprintf(tickets.CommentGuard, 12, "It changes 900 lines, over tickets.max_lines (400).") + foot,
		fmt.Sprintf(tickets.CommentMerging, 12) + foot,
		fmt.Sprintf(tickets.CommentLandFailed, 12, "the checks failed", "wavego:merge") + foot,
		fmt.Sprintf(tickets.CommentMerged, 12) + foot,
	}
}

// node is the part of an ADF node the test looks at.
type node struct {
	Type    string `json:"type"`
	Content []node `json:"content"`
	Marks   []struct {
		Type string `json:"type"`
	} `json:"marks"`
}

// lines are the non-blank lines of s, trimmed.
func lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

var (
	backquoted = regexp.MustCompile("`[^`]+`")
	bareURL    = regexp.MustCompile(`https?://[^\s)]*[^\s).,]`)
)

// TestRoundTripOwnComments: wavego's comment texts, turned into ADF and read back, keep every line, list item,
// code mark and URL.
func TestRoundTripOwnComments(t *testing.T) {
	for i, text := range ownComments() {
		doc := jira.TextADF(text)
		back := jira.ADFText(doc)
		if a, b := strings.Join(lines(text), "\n"), strings.Join(lines(back), "\n"); a != b {
			t.Errorf("comment %d lines:\n%s\n--- back ---\n%s", i, a, b)
		}
		var marks struct{ code, link int }
		var items int
		var walk func(n node)
		walk = func(n node) {
			if n.Type == "listItem" {
				items++
			}
			for _, m := range n.Marks {
				switch m.Type {
				case "code":
					marks.code++
				case "link":
					marks.link++
				}
			}
			for _, c := range n.Content {
				walk(c)
			}
		}
		var root node
		if err := json.Unmarshal(doc, &root); err != nil {
			t.Fatal(err)
		}
		walk(root)
		if want := len(backquoted.FindAllString(text, -1)); marks.code != want {
			t.Errorf("comment %d: %d code marks, want %d", i, marks.code, want)
		}
		if want := len(bareURL.FindAllString(text, -1)); marks.link != want {
			t.Errorf("comment %d: %d links, want %d", i, marks.link, want)
		}
		wantItems := 0
		for _, l := range strings.Split(text, "\n") {
			if strings.HasPrefix(l, "- ") {
				wantItems++
			}
		}
		if items != wantItems {
			t.Errorf("comment %d: %d list items, want %d", i, items, wantItems)
		}
		for _, u := range bareURL.FindAllString(text, -1) {
			if !strings.Contains(back, u) {
				t.Errorf("comment %d lost %s", i, u)
			}
		}
	}
}
