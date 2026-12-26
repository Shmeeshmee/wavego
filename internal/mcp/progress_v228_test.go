package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/progress"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

const reportID = "20261223-180000"

func keepReport(t *testing.T, e *env, project string, story *progress.Story, made time.Time) {
	t.Helper()
	d := progress.Data{Project: project, From: made.AddDate(0, 0, -7), To: made, Made: made,
		Facts: []progress.Fact{{Key: "cost", Label: "Cost", Text: "$45.53", Value: 45.53, Before: 30}}}
	for range 40 {
		d.Waiting = append(d.Waiting, strings.Repeat("a long question ", 30))
		d.Running = append(d.Running, strings.Repeat("a long run ", 30))
		d.Merged = append(d.Merged, strings.Repeat("a long title ", 30))
	}
	if err := (progress.Store{Home: e.st.Home()}).Save(progress.Report{ID: reportID, Data: d, Story: story}); err != nil {
		t.Fatal(err)
	}
}

// TestProgressAnswersAtOnce: the numbers and the id come from the detached command, while the story is written.
func TestProgressAnswersAtOnce(t *testing.T) {
	e := setup(t, 0)
	keepReport(t, e, storetest.ProjectB, nil, time.Now())
	e.runner.On("/bin/wavego progress", core.Response{Stdout: "beta\nreport: http://127.0.0.1:1/reports/beta/" + reportID + " (while wavego serve runs)\n"})
	out, isErr := e.call(ToolProgress, map[string]any{"repo": storetest.RepoB, "days": 14, "story": true})
	if isErr || !strings.Contains(out, "Cost: $45.53 ($30.00 before (+52%))") || !strings.Contains(out, reportID) || !strings.Contains(out, "still being written") {
		t.Fatalf("%v %s", isErr, out)
	}
	if n := len([]rune(out)); n > StatusLimit {
		t.Errorf("the answer has %d characters", n)
	}
	if got := e.runner.Calls()[0].Line(); got != "/bin/wavego progress --detach --days=14 -- beta" {
		t.Errorf("ran %q", got)
	}
	e.runner.On("/bin/wavego progress", core.Response{Stdout: "report: /reports/beta/" + reportID + "\n"})
	e.call(ToolProgress, map[string]any{"repo": storetest.RepoB, "from": "2026-12-01", "to": "2026-12-05", "story": false})
	if got := e.runner.Calls()[1].Line(); got != "/bin/wavego progress --detach --from=2026-12-01 --to=2026-12-05 --no-story -- beta" {
		t.Errorf("ran %q", got)
	}
	e.runner.On("/bin/wavego progress", core.Response{Stderr: "wavego: --from takes a day\n", Exit: 2})
	if out, isErr := e.call(ToolProgress, map[string]any{"repo": storetest.RepoB, "from": "x"}); !isErr || !strings.Contains(out, "takes a day") {
		t.Errorf("a failure: %v %s", isErr, out)
	}
}

func TestProgressOfAReport(t *testing.T) {
	e, f := setupLook(t)
	args := map[string]any{"repo": storetest.RepoB, "report": reportID}
	keepReport(t, e, storetest.ProjectB, nil, time.Now())
	if out, isErr := e.call(ToolProgress, args); isErr || !strings.Contains(out, "still being written") || f.started != 0 {
		t.Fatalf("%v %s, %d pictures", isErr, out, f.started)
	}
	keepReport(t, e, storetest.ProjectB, &progress.Story{Moved: []string{"The export moved."}, Left: 1}, time.Now())
	m := e.request("tools/call", map[string]any{"name": ToolProgress, "arguments": args})
	var res struct {
		Content []struct{ Type, Text string } `json:"content"`
		IsError bool                          `json:"isError"`
	}
	if err := json.Unmarshal(m.Result, &res); err != nil || res.IsError || len(res.Content) != 2 || res.Content[0].Type != "image" ||
		!strings.Contains(res.Content[1].Text, "The export moved.") || !strings.Contains(res.Content[1].Text, "not in the data: 1") {
		t.Fatalf("%v %s", err, m.raw)
	}
	if f.pages[0].Path != "/reports/beta/"+reportID || f.ended != 1 {
		t.Errorf("%+v, %d ended", f.pages, f.ended)
	}
	f.pageErr = context.DeadlineExceeded // no picture: the text is still there
	if out, isErr := e.call(ToolProgress, args); isErr || !strings.Contains(out, "The export moved.") {
		t.Errorf("%v %s", isErr, out)
	}
	if len(e.runner.Calls()) != 0 {
		t.Errorf("reading a report ran %v", e.runner.Lines())
	}
}

func TestProgressRefused(t *testing.T) {
	e := setup(t, 0)
	keepReport(t, e, storetest.ProjectA, nil, time.Now())
	for _, c := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"repo": storetest.RepoA}, "mcp.allow_repos"},
		{map[string]any{"repo": storetest.RepoA, "report": reportID}, "mcp.allow_repos"},
		{map[string]any{"repo": storetest.RepoB, "report": reportID}, "has no report"}, // it is alpha's
		{map[string]any{"repo": storetest.RepoB, "report": "../../alpha/reports/" + reportID}, "has no report"},
		{map[string]any{"repo": storetest.RepoB, "report": reportID, "days": 3}, "give only repo and report"},
		{map[string]any{"repo": e.repo}, "has run nothing"},
	} {
		if out, isErr := e.call(ToolProgress, c.args); !isErr || !strings.Contains(out, c.want) {
			t.Errorf("%v: %v %s", c.args, isErr, out)
		}
	}
	if len(e.runner.Calls()) != 0 {
		t.Errorf("a refused call ran %v", e.runner.Lines())
	}
}
