package progress

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/title"
)

// DefaultDays is the length of a report's range when none is asked for (SPEC S8).
const DefaultDays = 7

// The names of the series Gather makes.
const (
	SeriesCost    = "Cost per day"
	SeriesDone    = "Packages done per day"
	SeriesNotDone = "Packages not done per day"
	SeriesPlans   = "Cost per plan"
)

const (
	maxDaily    = 62  // days; a longer range is charted by week
	runsAtOnce  = 500 // of one page of the history
	maxQuestion = 200 // characters of a question in Waiting
)

// Gather makes the data of a report from wavego's own history, with no session: the facts against the period of the
// same length before, the series of the charts, the plans that ran, and what runs, waits and was merged. flows and
// qs are every flow and every open question; those of other projects are left out. A zero To is now, a zero From is
// DefaultDays before To. A project with no history gives a Data whose facts are all zero, and no error.
//
// Runs, plans and merged pull requests count by the start of their run, packages and costs by the end of the
// package, as on the Overview. Runs removed from the board count.
func Gather(st core.Store, flows []flow.State, qs []core.Question, a Ask, now time.Time) (Data, error) {
	if a.Project == "" {
		return Data{}, errors.New("progress: no project was named")
	}
	if a.To.IsZero() || a.To.After(now) {
		a.To = now
	}
	if a.From.IsZero() {
		a.From = a.To.AddDate(0, 0, -DefaultDays)
	}
	if !a.From.Before(a.To) {
		return Data{}, fmt.Errorf("progress: the range ends (%s) before it starts (%s)", day(a.To), day(a.From))
	}
	loc := a.From.Location()
	d := Data{Project: a.Project, From: a.From, To: a.To.In(loc), Made: now.In(loc)}
	before := a.From.Add(-a.To.Sub(a.From))

	bucket := "day"
	if a.To.Sub(a.From) > maxDaily*24*time.Hour {
		bucket = "week"
	}
	ov, err := st.Query().Overview(core.RunFilter{Projects: []string{a.Project}, From: a.From, To: a.To}, bucket)
	if err != nil {
		return Data{}, fmt.Errorf("progress: %w", err)
	}
	runs, err := allRuns(st.Query(), a.Project)
	if err != nil {
		return Data{}, fmt.Errorf("progress: %w", err)
	}

	titles := map[string]string{}
	var this, last planSums
	for _, r := range runs {
		name := runTitle(r)
		titles[r.ID] = name
		wall := r.Ended.Sub(r.Started)
		if r.Ended.IsZero() {
			wall = now.Sub(r.Started)
		}
		wall = max(wall, 0)
		if active(r.Status) {
			d.Running = append(d.Running, fmt.Sprintf("\"%s\" is %s since %s: %d of %s done, %s so far.", name, r.Status,
				moment(r.Started.In(loc)), r.Done, many(r.Packages, "package"), valueText(r.Usage.CostUSD, usd)))
		}
		if r.Kind != core.RunKindPlan {
			continue
		}
		switch {
		case in(r.Started, a.From, a.To):
			this.add(r, wall)
		case in(r.Started, before, a.From):
			last.add(r, wall)
			continue
		default:
			continue
		}
		pr := prNumber(r.Outcome.PRURL)
		d.Plans = append(d.Plans, PlanLine{Title: name, Run: r.ID, Status: r.Status, Cost: r.Usage.CostUSD, Wall: wall,
			Done: r.Done, Packages: r.Packages, PR: pr})
		if r.Outcome.PRMerged {
			s := fmt.Sprintf("\"%s\" was merged.", name)
			if pr > 0 {
				s = fmt.Sprintf("\"%s\" was merged as pull request #%d.", name, pr)
			}
			d.Merged = append(d.Merged, s)
		}
	}

	var flowsNow, flowsBefore int
	for _, f := range flows {
		if f.Project != a.Project {
			continue
		}
		switch {
		case in(f.Created, a.From, a.To):
			flowsNow++
		case in(f.Created, before, a.From):
			flowsBefore++
		}
		merged := 0
		for _, p := range f.Plans {
			if p.State == flow.PlanMerged {
				merged++
			}
		}
		s := fmt.Sprintf("The flow \"%s\" is %s: %d of %s merged.", flowTitle(f, titles), f.Status, merged, many(len(f.Plans), "plan"))
		switch f.Status {
		case flow.FlowRunning, flow.FlowStopping:
			d.Running = append(d.Running, s)
		case flow.FlowStopped:
			d.Waiting = append(d.Waiting, s)
		}
	}
	d.Waiting = append(d.Waiting, waiting(a.Project, qs, titles)...)

	c, p := ov.Cards, ov.Previous
	counted := func(key, label string, v, b int) Fact {
		return Fact{Key: key, Label: label, Text: grouped(v), Value: float64(v), Before: float64(b)}
	}
	d.Facts = []Fact{
		{Key: "cost", Label: "Cost", Text: valueText(c.Cost, usd), Value: c.Cost, Before: p.Cost},
		counted("done", "Packages done", c.PackagesDone, p.PackagesDone),
		counted("not_done", "Packages not done", c.PackagesNotDone, p.PackagesNotDone),
		counted("merged", "Pull requests merged", c.MergedPRs, p.MergedPRs),
		counted("plans", "Plans run", this.n, last.n),
		counted("flows", "Flows started", flowsNow, flowsBefore),
		{Key: "plan_cost", Label: "Cost per plan", Text: valueText(this.meanCost(), usd), Value: this.meanCost(), Before: last.meanCost()},
		{Key: "plan_time", Label: "Time per plan", Text: spell(this.meanWall()), Value: this.meanWall().Seconds(), Before: last.meanWall().Seconds()},
	}

	names := []string{SeriesCost, SeriesDone, SeriesNotDone}
	if bucket == "week" {
		for i := range names {
			names[i] = strings.Replace(names[i], "per day", "per week", 1)
		}
	}
	cost, done, not := Series{Name: names[0], Unit: "usd"}, Series{Name: names[1], Unit: "count"}, Series{Name: names[2], Unit: "count"}
	for _, b := range ov.Buckets {
		l := day(b.Start)
		cost.Points = append(cost.Points, Point{l, b.Cost[a.Project]})
		done.Points = append(done.Points, Point{l, float64(b.Done)})
		not.Points = append(not.Points, Point{l, float64(b.NotDone)})
	}
	plans := Series{Name: SeriesPlans, Unit: "usd"}
	for _, l := range d.Plans {
		plans.Points = append(plans.Points, Point{l.Title, l.Cost})
	}
	sort.SliceStable(plans.Points, func(i, j int) bool { return plans.Points[i].Value > plans.Points[j].Value })
	d.Series = []Series{cost, done, not, plans}
	return d, nil
}

// planSums are the plan runs of one period.
type planSums struct {
	n, ended int
	cost     float64
	wall     time.Duration // of the ended ones
}

func (s *planSums) add(r core.RunSummary, wall time.Duration) {
	s.n++
	s.cost += r.Usage.CostUSD
	if !r.Ended.IsZero() {
		s.ended++
		s.wall += wall
	}
}

func (s planSums) meanCost() float64 {
	if s.n == 0 {
		return 0
	}
	return s.cost / float64(s.n)
}

func (s planSums) meanWall() time.Duration {
	if s.ended == 0 {
		return 0
	}
	return s.wall / time.Duration(s.ended)
}

// allRuns is every run of the project, newest first.
func allRuns(q core.Query, project string) ([]core.RunSummary, error) {
	var out []core.RunSummary
	for page := 1; ; page++ {
		rows, tot, err := q.RunsPage(core.RunFilter{Projects: []string{project}}, "-start", page, runsAtOnce)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
		if len(rows) == 0 || len(out) >= tot.Rows {
			return out, nil
		}
	}
}

// waiting is one sentence for each blocking question of the project, oldest first, and one for the defaults.
func waiting(project string, qs []core.Question, titles map[string]string) []string {
	var mine []core.Question
	defaults := 0
	for _, q := range qs {
		switch {
		case q.Project != project:
		case q.Kind == core.QuestionDefault:
			defaults++
		default:
			mine = append(mine, q)
		}
	}
	sort.SliceStable(mine, func(i, j int) bool { return mine[i].Asked.Before(mine[j].Asked) })
	var out []string
	for _, q := range mine {
		of := cmp.Or(titles[q.Run], q.Run)
		if of != "" {
			of = `"` + of + `"`
		}
		var who string
		switch {
		case q.Kind == core.QuestionTicket:
			who = fmt.Sprintf("Ticket #%d asks", q.Issue)
		case q.Kind == core.QuestionStopped && of != "":
			who = of + " stopped"
		case q.Pkg != "" && of != "":
			who = fmt.Sprintf("Package %s of %s asks", q.Pkg, of)
		case of != "":
			who = of + " asks"
		}
		s := clip(q.Text, maxQuestion)
		if who != "" {
			s = who + ": " + s
		}
		out = append(out, s)
	}
	switch {
	case defaults == 1:
		out = append(out, "1 default waits to be confirmed.")
	case defaults > 1:
		out = append(out, grouped(defaults)+" defaults wait to be confirmed.")
	}
	return out
}

// runTitle is what a run is about: the store's title, else its plan's name.
func runTitle(r core.RunSummary) string {
	return cmp.Or(r.Title, title.Plan(r.Project, r.Plan, ""), r.Feature, r.ID)
}

// flowTitle is what a flow is about; a plan that has not run yet is named as it is stored.
func flowTitle(f flow.State, titles map[string]string) string {
	var plans []string
	for _, p := range f.Plans {
		plans = append(plans, cmp.Or(titles[p.Run], title.Plan(f.Project, p.Name, "")))
	}
	main, _ := title.Flow(f.ID, f.Name, plans)
	return cmp.Or(main, f.ID)
}

func active(status string) bool {
	return status == core.RunRunning || status == core.RunWaiting || status == core.RunDraining
}

// in reports whether t is in [from, to).
func in(t, from, to time.Time) bool { return !t.Before(from) && t.Before(to) }

// moment is a time inside a sentence: "22 Dec 14:05".
func moment(t time.Time) string { return t.Format("2 Jan 15:04") }

func many(n int, one string) string {
	if n == 1 {
		return "1 " + one
	}
	return grouped(n) + " " + one + "s"
}

// grouped writes a count with commas: "1,234".
func grouped(n int) string {
	s := strconv.Itoa(int(math.Abs(float64(n))))
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if n < 0 {
		return "-" + s
	}
	return s
}

// prNumber is the number at the end of a pull request's address; 0: none.
func prNumber(url string) int {
	n, _ := strconv.Atoi(url[strings.LastIndexByte(url, '/')+1:])
	return max(n, 0)
}
