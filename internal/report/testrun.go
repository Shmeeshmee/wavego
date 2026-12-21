package report

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// A test run's report (v2.24 X3) has its own header and outcome: where it tested, the base URL, the commit,
// the areas and what it followed, then its findings and the issues they became. It has no plan, feature
// branch, integration or pull request.

// IsTest tells whether the view is of a test run (v2.23 T2).
func (v *View) IsTest() bool {
	return v.State.Kind == core.RunKindTest || core.RunKind(v.State.Prefix) == core.RunKindTest
}

// TestInfo is what a test run's report says of it, from run.json's options and the test.* events.
type TestInfo struct {
	Where   string   `json:"where,omitempty"` // local | staging
	BaseURL string   `json:"base_url,omitempty"`
	Commit  string   `json:"commit,omitempty"`
	Areas   []string `json:"areas"`
	// After is what the run followed ("deploy <id>", "land <id>", "flow <id>", "plan run <id>"); "" when not known.
	After string `json:"after,omitempty"`
	// Results holds each area's test.area, in the order they came.
	Results []core.TestAreaData `json:"results"`
	// Findings and Filed are test.finished's counts, else the sums of the events so far.
	Findings int `json:"findings"`
	Filed    int `json:"filed"`
	// Issues holds each test.filed: the issue or ticket a finding became, or the one it was commented on.
	Issues []core.TestFiledData `json:"issues"`
}

// Test returns the TestInfo of a test run.
func (v *View) Test() TestInfo {
	opts := runOptions(v.Dir)
	t := TestInfo{Where: opts["where"], BaseURL: opts["base_url"], Commit: opts["commit"], Areas: []string{},
		Results: []core.TestAreaData{}, Issues: []core.TestFiledData{}}
	if a := strings.TrimSpace(opts["areas"]); a != "" {
		for _, n := range strings.Split(a, ",") {
			if n = strings.TrimSpace(n); n != "" {
				t.Areas = append(t.Areas, n)
			}
		}
	}
	for _, k := range []struct{ key, label string }{{"after_deploy", "deploy"}, {"after_land", "land"},
		{"after_flow", "flow"}, {"after_plan_run", "plan run"}} {
		if id := opts[k.key]; id != "" {
			t.After = k.label + " " + id
			break
		}
	}
	finished := false
	for _, e := range v.Events {
		switch e.Type {
		case core.EvTestStarted:
			var d core.TestStartedData
			if e.Decode(&d) == nil {
				if t.Where == "" {
					t.Where = d.Where
				}
				if t.Commit == "" {
					t.Commit = d.Commit
				}
				if len(t.Areas) == 0 && len(d.Areas) > 0 {
					t.Areas = append(t.Areas, d.Areas...)
				}
			}
		case core.EvTestArea:
			var d core.TestAreaData
			if e.Decode(&d) == nil {
				t.Results = append(t.Results, d)
				if !finished {
					t.Findings += d.Findings
				}
			}
		case core.EvTestFiled:
			var d core.TestFiledData
			if e.Decode(&d) == nil {
				t.Issues = append(t.Issues, d)
			}
		case core.EvTestFinished:
			var d core.TestFinishedData
			if e.Decode(&d) == nil {
				t.Findings, t.Filed, finished = d.Findings, d.Filed, true
			}
		}
	}
	if !finished {
		t.Filed = len(t.Issues)
	}
	return t
}

// TestHeader returns the header lines of a test run's report, each without its "- ": where and the base URL,
// the commit, the areas, and what it followed when known.
func (v *View) TestHeader() []string {
	t := v.Test()
	where := dash(t.Where)
	if t.BaseURL != "" {
		where += " at " + t.BaseURL
	}
	out := []string{"Test on " + where, "Commit: " + dash(short(t.Commit)), "Areas: " + dash(strings.Join(t.Areas, ", "))}
	if t.After != "" {
		out = append(out, "After: "+t.After)
	}
	return out
}

// writeTestOutcome writes a test run's Outcome: each area's result, the findings, the issues they became,
// pressure stops and uncapped sessions, and the cost against the budget when the run has one.
func (v *View) writeTestOutcome(b *strings.Builder) {
	s := v.State
	t := v.Test()
	b.WriteString("\n## Outcome\n\n")
	var areas []string
	for _, r := range t.Results {
		areas = append(areas, fmt.Sprintf("%s %s (%s)", r.Area, r.Status, plural(r.Findings, "1 finding", fmt.Sprintf("%d findings", r.Findings))))
	}
	if len(areas) == 0 {
		areas = append(areas, "none ended yet")
	}
	fmt.Fprintf(b, "- Areas: %s\n", strings.Join(areas, ", "))
	fmt.Fprintf(b, "- Findings: %d\n", t.Findings)
	fmt.Fprintf(b, "- Filed issues: %d\n", t.Filed)
	for _, f := range t.Issues {
		again := ""
		if f.Again {
			again = ", already open: commented"
		}
		fmt.Fprintf(b, "  - %s (%s%s)\n", f.URL, dash(f.Area), again)
	}
	fmt.Fprintf(b, "- Pressure stops: %d\n", s.Outcome.PressureStops)
	fmt.Fprintf(b, "- Uncapped sessions: %d\n", s.Outcome.Uncapped)
	if s.Budget > 0 {
		fmt.Fprintf(b, "- Cost: %s\n", costOfCap(s.Usage().CostUSD, s.Budget)+partialOf(v.PartialCount()))
	}
}

// runOptions is the options of a run folder's run.json; empty when there is none.
func runOptions(dir string) map[string]string {
	var rf struct {
		Options map[string]string `json:"options"`
	}
	if dir != "" {
		if b, err := os.ReadFile(filepath.Join(dir, "run.json")); err == nil {
			_ = json.Unmarshal(b, &rf)
		}
	}
	if rf.Options == nil {
		return map[string]string{}
	}
	return rf.Options
}
