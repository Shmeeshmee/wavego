package web

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestLookWords: the words the look review of v2.28 put in place of raw values.
func TestLookWords(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"1h54m53s": "1 h 54 min", "29h0m0s": "29 h", "25m0s": "25 min", "3s": "3 s",
		"250ms": "250 ms", "0s": "0 s", "": "", "not known": "not known"} {
		if got := tookText(in); got != want {
			t.Errorf("tookText(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{"github:19": "#19 · GitHub", "jira:APP-12": "APP-12 · Jira", "x": "x"} {
		if got := ticketIDText(in); got != want {
			t.Errorf("ticketIDText(%q) = %q, want %q", in, got, want)
		}
	}
	for kind, want := range map[string]string{core.RunKindTest: "2 areas", core.RunKindLand: "2 pull requests", "": "2 packages"} {
		if got := (NowCard{Run: RunRow{Kind: kind}, Total: 2}).TotalText(); got != want {
			t.Errorf("a run of kind %q counts %q, want %q", kind, got, want)
		}
	}
	if got := sideLabel("A title", "v1-x", "example-app", "finished", ""); !strings.HasPrefix(got, "A title · v1-x · ") {
		t.Errorf("the picker shows %q", got)
	}
	if got := sideLabel("v1-x", "v1-x", "", "", ""); got != "v1-x" {
		t.Errorf("a run without a title shows %q", got)
	}
	if got := (EstimateView{}).PeaksText(); got != "" {
		t.Errorf("no peaks show %q", got)
	}
}

// TestFlowPlanNamesItsRun: the table of a flow's plans shows a run by its title, and by its id once it is gone.
func TestFlowPlanNamesItsRun(t *testing.T) {
	t.Parallel()
	tm, err := flowsTemplates()
	if err != nil {
		t.Fatal(err)
	}
	h := func(title string) string {
		var b strings.Builder
		row := FlowRow{ID: "f1", Plans: []FlowPlanRow{{Name: "v1", Run: "v1-x", RunURL: "/runs/v1-x", RunTitle: title}}}
		if err := tm.ExecuteTemplate(&b, "flow-body", row); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	for title, want := range map[string]string{"A title": "A title", "": "v1-x"} {
		if w := `<a href="/runs/v1-x" title="v1-x">` + want + `</a>`; !strings.Contains(h(title), w) {
			t.Errorf("no %s", w)
		}
	}
}
