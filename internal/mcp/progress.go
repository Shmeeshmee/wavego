package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/progress"
	"github.com/Shmeeshmee/wavego/internal/shot"
)

// ToolProgress makes and reads the progress report of a project (v2.28 SPEC S8).
const ToolProgress = "wave_progress"

// progressWait is how long wave_progress waits for the numbers, which come without a session.
const progressWait = 30 * time.Second

// ProgressIn is the input of wave_progress.
type ProgressIn struct {
	Repo   string `json:"repo"`
	Days   int    `json:"days,omitempty"`
	From   string `json:"from,omitempty"`
	To     string `json:"to,omitempty"`
	Story  *bool  `json:"story,omitempty"`
	Report string `json:"report,omitempty"`
}

var progressDef = toolDef{ToolProgress, "A progress report of a repository's project: \"how is this project going?\". " +
	"Without report it makes one from wavego's own history and answers its numbers and its id at once, while one " +
	"read-only session writes the short story in the background; ask again with report, a few minutes later, for the " +
	"story and a picture of the report. The owner opens it on wavego's page under /reports.",
	json.RawMessage(`{"type":"object","properties":{` +
		`"repo":{"type":"string","description":"the repository, an absolute path listed in mcp.allow_repos"},` +
		`"days":{"type":"integer","minimum":1,"description":"how many days back from now; default 7"},` +
		`"from":{"type":"string","description":"the first day instead of days, such as 2026-12-01"},` +
		`"to":{"type":"string","description":"the last day, included; default now"},` +
		`"story":{"type":"boolean","description":"false: numbers and charts only, no session; default the setting progress.story"},` +
		`"report":{"type":"string","description":"the id of a report made before: answers its story and a picture"}` +
		`},"required":["repo"],"additionalProperties":false}`)}

// progressRe finds the report's id in the address `wavego progress` printed.
var progressRe = regexp.MustCompile(`/reports/\S+/(\d{8}-\d{6})\b`)

func (s *server) progress(ctx context.Context, in ProgressIn) ([]content, error) {
	repo, err := s.allowed(in.Repo)
	if err != nil {
		return nil, err
	}
	home, ok := s.d.Store.(interface{ Home() string })
	if !ok {
		return nil, errors.New("wave_progress: reports are not available in this server")
	}
	project, err := s.project(repo)
	if err != nil {
		return nil, err
	}
	st := progress.Store{Home: home.Home()}
	if in.Report != "" {
		if in.Days != 0 || in.From != "" || in.To != "" || in.Story != nil {
			return nil, errors.New("wave_progress: with report give only repo and report; without it a new report is made")
		}
		r, err := st.Load(project, in.Report)
		if err != nil {
			return nil, fmt.Errorf("wave_progress: %s has no report %q; the last %d are kept", project, in.Report, progress.KeepReports)
		}
		return s.progressAnswer(ctx, progress.Settled(r, time.Now())), nil
	}
	// The command would name every project of the machine to one it does not know: that is not for this answer.
	runs, err := s.d.Store.Runs(core.RunFilter{Projects: []string{project}, Limit: 1})
	if err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		return nil, fmt.Errorf("wave_progress: wavego has run nothing in %s yet, so there is nothing to report", repo)
	}
	args := []string{"progress", "--detach"}
	if in.Days != 0 {
		args = append(args, "--days="+strconv.Itoa(in.Days))
	}
	if in.From != "" {
		args = append(args, "--from="+in.From)
	}
	if in.To != "" {
		args = append(args, "--to="+in.To)
	}
	if in.Story != nil && !*in.Story {
		args = append(args, "--no-story")
	}
	res := s.execWait(ctx, repo, append(args, "--", project), progressWait)
	if !res.done {
		return []content{{Text: "the report of " + project + " is still being made; the owner finds it under /reports on wavego's page"}}, nil
	}
	// A report whose story could not be started is there too: its numbers are the answer.
	m := progressRe.FindStringSubmatch(res.stdout)
	if m == nil {
		return nil, fmt.Errorf("wavego progress failed (exit %d): %s", res.exit, res.message())
	}
	r, err := st.Load(project, m[1])
	if err != nil {
		return nil, fmt.Errorf("wave_progress: %w", err)
	}
	return []content{{Text: reportText(r)}}, nil
}

// progressAnswer is a report made before: its text and, when its story is no longer being written and there is a
// browser, a picture of it.
func (s *server) progressAnswer(ctx context.Context, r progress.Report) []content {
	text := content{Text: reportText(r)}
	if r.Story == nil || s.d.Page == nil {
		return []content{text}
	}
	shoot := s.d.Shoot
	if shoot == nil {
		browser, err := shot.Find(exec.LookPath)
		if err != nil {
			return []content{text}
		}
		shoot = shot.Taker{Browser: browser}.Take
	}
	base, stop, err := s.d.Page(ctx)
	if err != nil {
		return []content{text}
	}
	defer stop()
	img, err := shoot(ctx, base, shot.Page{Path: progressPath(r), Height: 2000})
	if err != nil {
		return []content{text}
	}
	return []content{{Image: img}, text}
}

func progressPath(r progress.Report) string {
	return "/reports/" + url.PathEscape(r.Data.Project) + "/" + r.ID
}

// reportText is a report in at most StatusLimit characters: the numbers, then the story or, without one, what
// runs and waits.
func reportText(r progress.Report) string {
	d := r.Data
	var b strings.Builder
	fmt.Fprintf(&b, "%s, %s. Report %s, on wavego's page at %s\n", d.Project, d.Range(), r.ID, progressPath(r))
	for _, f := range d.Facts {
		fmt.Fprintf(&b, "%s: %s (%s)\n", f.Label, f.Text, progress.BeforeText(f))
	}
	list := func(title string, items []string) {
		if len(items) == 0 {
			items = []string{"nothing"}
		}
		b.WriteString("\n" + title + ":\n")
		for i, x := range items {
			if i == 6 {
				fmt.Fprintf(&b, "- and %d more\n", len(items)-i)
				break
			}
			b.WriteString("- " + oneLine(x, 200) + "\n")
		}
	}
	if s := r.Story; s != nil && s.Missing == "" {
		list("What moved", s.Moved)
		list("What is stuck", s.Stuck)
		list("What is next", s.Next)
	} else {
		list("Runs now", d.Running)
		list("Waits on the owner", d.Waiting)
		list("Merged", d.Merged)
	}
	switch s := r.Story; {
	case s == nil:
		fmt.Fprintf(&b, "\nThe story is still being written; call wave_progress with report %q in a few minutes.\n", r.ID)
	case s.Missing != "":
		fmt.Fprintf(&b, "\nThere is no story: %s.\n", oneLine(s.Missing, 300))
	}
	if s := r.Story; s != nil && s.Left > 0 {
		fmt.Fprintf(&b, "Sentences left out for a number that is not in the data: %d.\n", s.Left)
	}
	return cut(strings.TrimSpace(b.String()), StatusLimit)
}
