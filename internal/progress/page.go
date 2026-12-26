package progress

import (
	"bytes"
	"fmt"
	"html/template"
	"strings"
)

// chartView is one chart on the page with its values as a table.
type chartView struct {
	Title, Note string
	Legend      [][2]string // class, name
	SVG         template.HTML
	Head        []string
	Rows        [][]string
	Wide        bool
}

type factView struct{ Label, Text, Before string }

type planView struct {
	PlanLine
	CostText, Time string
}

type listView struct {
	Title, None string
	Items       []string
}

type pageView struct {
	Report
	Range, Made, StoryNote string
	Quiet                  bool // nothing ran, runs or waits
	Writing                bool
	Facts                  []factView
	Story                  []listView
	Charts                 []chartView
	Plans                  []planView
	Lists                  []listView
}

// Page is a report as one HTML file: its style and charts are inside, it runs no script and names no other host.
// Every text of the data and the story is escaped.
func Page(r Report) []byte {
	d := r.Data
	v := pageView{Report: r, Range: d.Range(), Made: d.Made.Format("2 January 2006, 15:04"), Writing: r.Story == nil}
	v.Quiet = len(d.Plans)+len(d.Running)+len(d.Waiting)+len(d.Merged) == 0
	for _, f := range d.Facts {
		v.Quiet = v.Quiet && f.Value == 0
		v.Facts = append(v.Facts, factView{f.Label, f.Text, BeforeText(f)})
	}
	if s := r.Story; s != nil {
		if s.Missing != "" {
			v.StoryNote = "There is no story: " + strings.TrimSuffix(s.Missing, ".") + "."
		} else {
			v.Story = []listView{{"What moved", "Nothing.", s.Moved}, {"What is stuck", "Nothing.", s.Stuck}, {"What is next", "Nothing.", s.Next}}
		}
		if s.Left > 0 {
			were := "sentences were"
			if s.Left == 1 {
				were = "sentence was"
			}
			v.StoryNote = strings.TrimSpace(fmt.Sprintf("%s %d %s left out for a number that is not in the data.", v.StoryNote, s.Left, were))
		}
	}
	v.Charts = charts(d)
	for _, p := range d.Plans {
		v.Plans = append(v.Plans, planView{p, valueText(p.Cost, usd), spell(p.Wall)})
	}
	v.Lists = []listView{{"Runs now", "Nothing runs.", d.Running}, {"Waits on you", "Nothing waits on you.", d.Waiting},
		{"Merged", "Nothing was merged.", d.Merged}}
	var b bytes.Buffer
	if err := pageTemplate.Execute(&b, v); err != nil {
		return []byte("<!doctype html><title>Progress report</title><p>The report could not be drawn: " + template.HTMLEscapeString(err.Error()))
	}
	return b.Bytes()
}

// charts are the report's charts; one without any value is left out.
func charts(d Data) []chartView {
	by := map[string]Series{}
	per := "day"
	for _, s := range d.Series {
		if strings.HasSuffix(s.Name, " per week") {
			per = "week"
		}
		by[strings.Replace(s.Name, " per week", " per day", 1)] = s
	}
	var out []chartView
	if s := by[SeriesCost]; some(s) {
		c := chartView{Title: s.Name, Head: []string{per, "Cost"}, SVG: template.HTML(dayChart(summary(s), usd, bars{class: "c-cost", name: "cost", points: s.Points}))}
		for _, p := range s.Points {
			c.Rows = append(c.Rows, []string{shortDay(p.Label), valueText(p.Value, usd)})
		}
		out = append(out, c)
	}
	done, not := by[SeriesDone], by[SeriesNotDone]
	if (some(done) || some(not)) && len(done.Points) == len(not.Points) {
		c := chartView{Title: "Packages done and not done per " + per, Head: []string{per, "Done", "Not done"},
			Legend: [][2]string{{"c-done", "Done, above the line"}, {"c-not", "Not done, below it"}},
			SVG: template.HTML(dayChart(summary(done)+"; "+summary(not), count, bars{class: "c-done", name: "done", points: done.Points},
				bars{class: "c-not", name: "not done", points: not.Points, down: true}))}
		for i, p := range done.Points {
			c.Rows = append(c.Rows, []string{shortDay(p.Label), valueText(p.Value, count), valueText(not.Points[i].Value, count)})
		}
		out = append(out, c)
	}
	if s := by[SeriesPlans]; some(s) {
		c := chartView{Title: s.Name, Head: []string{"Plan", "Cost"}, Wide: true, Note: restOfPlans(s.Points),
			SVG: template.HTML(planChart(summary(s), s.Points))}
		for _, p := range s.Points {
			c.Rows = append(c.Rows, []string{p.Label, valueText(p.Value, usd)})
		}
		out = append(out, c)
	}
	return out
}

func some(s Series) bool {
	for _, p := range s.Points {
		if p.Value > 0 {
			return true
		}
	}
	return false
}

// BeforeText compares a fact with the period before, in words: more is not judged (SPEC S4).
func BeforeText(f Fact) string {
	if f.Before == 0 {
		if f.Value == 0 {
			return "none before either"
		}
		return "none in the period before"
	}
	s := valueText(f.Before, unitOf(f.Text)) + " before"
	if p, ok := change(f); ok && p != 0 {
		s += fmt.Sprintf(" (%+.0f%%)", p)
	}
	return s
}

// Range is the days of the report: "16 December to 23 December 2026".
func (d Data) Range() string {
	from, to := d.From, d.To
	if from.Year() != to.Year() {
		return from.Format("2 January 2006") + " to " + to.Format("2 January 2006")
	}
	return from.Format("2 January") + " to " + to.Format("2 January 2006")
}

var pageTemplate = template.Must(template.New("report").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Data.Project}}: progress, {{.Range}}</title>
<style>
:root { color-scheme: dark; --bg: #0b0f17; --surface: #121826; --line: #253047; --fg: #e8ecf4; --muted: #9aa6bb; --accent: #5cc8f5; --done: #4ade80; --failed: #f87171; }
@media print { :root { color-scheme: light; --bg: #fff; --surface: #fff; --line: #ccd3de; --fg: #14181f; --muted: #4d5767; --accent: #0369a1; --done: #15803d; --failed: #b91c1c; } }
* { box-sizing: border-box; }
html { background: var(--bg); }
body { margin: 0 auto; max-width: 1100px; padding: 32px 20px 48px; color: var(--fg); font: 15px/1.5 system-ui, -apple-system, "Segoe UI", sans-serif; overflow-wrap: anywhere; }
h1 { font-size: 26px; line-height: 1.25; margin: 0; }
h2 { font-size: 18px; margin: 0 0 12px; }
h3 { font-size: 15px; margin: 0 0 6px; }
p { margin: 0; }
section { margin-top: 32px; }
.muted, .sub { color: var(--muted); }
.sub { font-size: 13px; margin-top: 4px; }
.card { background: var(--surface); border: 1px solid var(--line); border-radius: 12px; padding: 20px; min-width: 0; }
.facts { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(200px, 45%), 1fr)); gap: 12px; margin: 24px 0 0; }
.facts .card { padding: 14px 16px; }
.facts dt { color: var(--muted); font-size: 13px; }
.facts dd { margin: 0; }
.facts .big { font-size: 26px; font-weight: 600; }
.three { display: grid; grid-template-columns: repeat(auto-fit, minmax(260px, 1fr)); gap: 24px; }
.charts { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 440px), 1fr)); gap: 24px; }
.wide { grid-column: 1 / -1; }
.plot { overflow-x: auto; }
.plot svg { display: block; width: 100%; min-width: 440px; height: auto; }
.wide .plot svg { min-width: 620px; max-width: 760px; }
.wide td:first-child { white-space: normal; }
svg text { font: 12px system-ui, -apple-system, "Segoe UI", sans-serif; fill: var(--muted); }
svg .name, svg .value { font-size: 13px; fill: var(--fg); }
svg .grid { stroke: var(--line); }
svg .zero { stroke: var(--muted); }
.c-cost { fill: var(--accent); background: var(--accent); }
.c-done { fill: var(--done); background: var(--done); }
.c-not { fill: var(--failed); background: var(--failed); }
.legend { display: flex; flex-wrap: wrap; gap: 4px 16px; font-size: 13px; color: var(--muted); margin-bottom: 8px; }
.legend i { display: inline-block; width: 10px; height: 10px; border-radius: 3px; margin-right: 6px; }
ul { margin: 0; padding-left: 18px; }
li + li { margin-top: 6px; }
details { margin-top: 12px; font-size: 13px; }
summary { cursor: pointer; color: var(--muted); }
.rows { overflow-x: auto; }
table { width: 100%; border-collapse: collapse; font-size: 14px; }
th, td { text-align: left; vertical-align: top; padding: 9px 12px 9px 0; border-bottom: 1px solid var(--line); }
th, td { white-space: nowrap; }
th { color: var(--muted); font-weight: 500; }
.num { text-align: right; white-space: nowrap; font-variant-numeric: tabular-nums; }
.t { min-width: 200px; white-space: normal; }
.three + .sub { margin-top: 16px; }
@media print { body { padding: 0; max-width: none; } details { display: none; } .card, tr { break-inside: avoid; } .c-cost, .c-done, .c-not { print-color-adjust: exact; -webkit-print-color-adjust: exact; } }
</style>
</head>
<body>
<header>
<h1>{{.Data.Project}}</h1>
<p>Progress from {{.Range}}</p>
<p class="sub">Made {{.Made}} by wavego from its own history. Each number is compared with the period of the same length before.</p>
</header>
<main>
{{if .Quiet}}<section class="card"><p>Nothing ran in {{.Data.Project}} in this range, and nothing runs or waits now.</p></section>
{{else}}<dl class="facts">
{{range .Facts}}<div class="card"><dt>{{.Label}}</dt><dd class="big">{{.Text}}</dd><dd class="sub">{{.Before}}</dd></div>
{{end}}</dl>
<section class="card"><h2>The story</h2>
{{if .Writing}}<p class="muted">The story is still being written. Open this page again in a few minutes.</p>
{{end}}{{if .Story}}<div class="three">{{range .Story}}<div><h3>{{.Title}}</h3>{{template "items" .}}</div>{{end}}</div>
{{end}}{{with .StoryNote}}<p class="sub">{{.}}</p>
{{end}}</section>
{{if .Charts}}<section class="charts">
{{range .Charts}}<div class="card{{if .Wide}} wide{{end}}"><h2>{{.Title}}</h2>
{{if .Legend}}<div class="legend">{{range .Legend}}<span><i class="{{index . 0}}"></i>{{index . 1}}</span>{{end}}</div>
{{end}}<div class="plot">{{.SVG}}</div>
{{with .Note}}<p class="sub">{{.}}</p>
{{end}}<details><summary>The values</summary><div class="rows"><table><thead><tr>{{range $i, $h := .Head}}<th{{if $i}} class="num"{{end}}>{{$h}}</th>{{end}}</tr></thead><tbody>
{{range .Rows}}<tr>{{range $i, $c := .}}<td{{if $i}} class="num"{{end}}>{{$c}}</td>{{end}}</tr>
{{end}}</tbody></table></div></details></div>
{{end}}</section>
{{end}}<section class="card"><h2>Plans</h2>
{{if .Plans}}<div class="rows"><table><thead><tr><th>Plan</th><th>Status</th><th class="num">Packages</th><th class="num">Time</th><th class="num">Cost</th><th class="num">Pull request</th></tr></thead><tbody>
{{range .Plans}}<tr><td class="t" title="{{.Run}}">{{.Title}}</td><td>{{.Status}}</td><td class="num">{{.Done}} of {{.Packages}}</td><td class="num">{{.Time}}</td><td class="num">{{.CostText}}</td><td class="num">{{if .PR}}#{{.PR}}{{end}}</td></tr>
{{end}}</tbody></table></div>{{else}}<p class="muted">No plan ran in this range.</p>{{end}}
</section>
<section class="three">
{{range .Lists}}<div class="card"><h2>{{.Title}}</h2>{{template "items" .}}</div>
{{end}}</section>
{{end}}</main>
</body>
</html>
{{define "items"}}{{if .Items}}<ul>{{range .Items}}<li>{{.}}</li>{{end}}</ul>{{else}}<p class="muted">{{.None}}</p>{{end}}{{end}}`))
