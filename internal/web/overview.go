package web

import (
	"cmp"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/filterq"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// The filter language and the range come from filterq; tests put fakes in their place.
var (
	parseFilter  = filterq.Parse
	toggleTerm   = filterq.Toggle
	resolveRange = filterq.Range
)

const (
	runsPageSize  = 25 // rows of the runs table per page
	tableRowsPage = 25 // rows of a chart's table per page
	defaultTop    = 10 // series or rows a chart shows before the rest is summed as "other"
	otherColor    = "#8a8f98"
)

// The colours of the charts by meaning (v2.28 SPEC S4), the values of style.css: a test keeps them equal. What is
// neither a project, a model nor a type is drawn in one calm pair, accent and muted.
const (
	doneColor   = "#4ade80" // --done: finished, passed
	failedColor = "#f87171" // --failed: not finished, failed
	accentColor = "#5cc8f5" // --accent: the value a chart is about
	mutedColor  = "#9aa6bb" // --muted: what it is compared with
)

// seriesColors are the colours of models and types, in their fixed order: none is a status or project colour.
// Next to each other they stay apart for colour-blind readers too, on the page's --surface.
var seriesColors = [...]string{"#338ced", "#e76624", "#00a888", "#d28e05", "#e24d8b", "#9887ef"}

// seriesColor is the colour of the i-th model; past the last one it is the grey of "other", never one again.
func seriesColor(i int) string {
	if i < 0 || i >= len(seriesColors) {
		return otherColor
	}
	return seriesColors[i]
}

// topChoices are the values of a chart's "top N" control.
var topChoices = []int{5, 10, 25}

// ---- the page's data

// OverviewPage is everything the Overview page and /api/overview show for one range and filter.
type OverviewPage struct {
	From, To         time.Time
	Bucket           string // hour | day | week
	Range            string // the preset, or "" for from/to
	Q                string
	Problems         []filterq.Problem
	Chips            []ovLink
	Hidden           []ovParam // the request's range, kept by the filter box's form
	BoxKeep          []ovParam // the request's filter, kept by the date fields' form
	FromDate, ToDate string
	Presets          []ovLink
	Buckets          []ovLink
	Trail            []ovLink
	Panel            []ovGroup
	Side             ovSide // the side panel's chips and its Clear all link
	Cards            []ovCard
	Panels           []ovPanel
	Runs             ovRuns
	Insights         ovInsights
	Core             core.Overview
	ShowDiff         bool
	Empty            string    // the sentence when nothing ran in the range
	Views            []ovView  // the saved views, by name (v2.0 SPEC §5)
	ViewsNote        string    // the sentence when the saved views cannot be read
	Save             []ovParam // what "Save current view" keeps: the request's filter, range and steps
}

// ovView is a saved view in the row under the bar; Here marks the one the page shows.
type ovView struct {
	Name, Link string
	Here       bool
}

func (OverviewPage) head() (string, string, bool) { return "Overview", "overview", false }

// ovParam is one hidden field of a form.
type ovParam struct{ Name, Value string }

// ovLink is a link with its label; Here marks the one the page shows now.
type ovLink struct {
	Label, Link string
	Here        bool
}

// ovCard is one summary card.
type ovCard struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Value string `json:"value"`
	Delta string `json:"delta,omitempty"` // the change against the period before
	Trend string `json:"trend,omitempty"` // up | down | same | new (nothing to compare against)
	Note  string `json:"note,omitempty"`
	Exact string `json:"exact,omitempty"` // the exact figure of a shortened value, shown as its title
}

// Judged tells whether a change of the card is good or bad, not only more or less: rates and values per unit,
// where less is better. More cost, tokens or hours is not worse, so every other card's change is grey (v2.28).
func (c ovCard) Judged() bool {
	return c.ID == "failure" || c.ID == "per_pr" || c.ID == "queue" || c.ID == "peak"
}

// ovInsights is the Insights part of the page: its cards and charts, or the sentence that says why there are none.
type ovInsights struct {
	Cards  []ovCard
	Panels []ovPanel
	Empty  string
	Causes []ovCause
}

// ovCause is one cause of /api/overview, failed checks (check) included, which the chart leaves out.
type ovCause struct {
	Cause   string  `json:"cause"`
	Count   int     `json:"count"`
	Cost    float64 `json:"cost"`
	Seconds float64 `json:"seconds"`
}

// ovPanel is one cell of the chart grid: one chart, or two that belong together.
type ovPanel struct {
	ID, Title string
	Charts    []*ovChart
}

// ovSeries is one series of a chart.
type ovSeries struct {
	Name  string    `json:"name"`
	Color string    `json:"color,omitempty"`
	Link  string    `json:"link,omitempty"` // adds the series' project or model to the filter
	Off   string    `json:"off,omitempty"`  // switches the series' project off: the legend's link
	Data  []float64 `json:"data"`
}

// ovChart is one chart: what the script draws, and the table under it.
type ovChart struct {
	ID     string     `json:"id"`
	Title  string     `json:"title"`
	Kind   string     `json:"kind"` // bar | stacked | line | hbar | hstacked
	Unit   string     `json:"unit"` // usd | count | tokens | seconds | bytes
	Axis   string     `json:"axis"` // the label column's name
	Labels []string   `json:"labels"`
	Links  []string   `json:"links"`          // per label: the drill-down or the filter term
	Open   []string   `json:"open,omitempty"` // per label: the page the row leads to
	Series []ovSeries `json:"series"`
	Top    int        `json:"top,omitempty"` // 0: the chart shows everything
	Empty  string     `json:"empty,omitempty"`

	Note string `json:"note,omitempty"` // a sentence shown under the chart

	Tops  []ovLink  `json:"-"`
	Modes []ovLink  `json:"-"`
	Table ovTable   `json:"-"`
	Extra []ovExtra `json:"-"` // columns of the table that the chart does not draw
	Sub   bool      `json:"-"` // one of several charts of its panel: it shows its own title
	Card  string    `json:"-"` // the panel's title, in the chart's head when the chart is alone in its panel
	Deep  bool      `json:"-"` // its panel's title is a third-level heading
}

// ovExtra is one column of a chart's table that the chart does not draw: one text per label.
type ovExtra struct {
	Name  string
	Cells []string
}

// ovTable is the table under a chart, one page of it.
type ovTable struct {
	Open  bool
	Head  []ovCell
	Rows  [][]ovCell
	Pager Pager
}

// ovCell is one cell of a table.
type ovCell struct {
	Text, Link, Color string
	Num               bool
}

// ovRuns is the runs table.
type ovRuns struct {
	Head  []ovLink // the sortable headers link to their sort
	Rows  []ovRun
	Pager Pager
	Empty string
	// Total is the total row over every run of the range and filter, not only the page's (v2.4 SPEC §2).
	Total *TotalRow
}

// ovRun is one row of the runs table.
type ovRun struct {
	ID, Link, Project, ProjectLink, Color, Status, Badge, Duration, Packages, Cost string

	Name    Heading // the title, linking to the run, its id as small print
	Started Ago
}

// ---- the request

// ovReq is one request of the page: its parameters and what they resolve to.
type ovReq struct {
	vals       url.Values
	now        time.Time
	loc        *time.Location
	q          string
	rng        string
	start, end time.Time
	size       string
	f          core.RunFilter
	probs      []filterq.Problem
	sort, by   string
	page       int
	per        int                 // runs a page: per= when it is one of PageSizes, else runsPageSize
	r          *http.Request       // the request, for the pagers (NewPager)
	explicit   bool                // from= or to= given
	types      []string            // the package types the insights met, for the Type picker
	color      func(string) string // a project's colour (Server.color)
}

// keptParams are the parameters a link of the page carries over.
var keptParams = regexp.MustCompile(`^(q|range|from|to|bucket|sort|page|per|by|top_[a-z_-]+|rows_[a-z_-]+|(per|page)_[a-z0-9_-]+)$`)

// link is the page's address with the given parameters set (pairs of name, value; an empty value removes).
func (o *ovReq) link(set ...string) string {
	v := url.Values{}
	for k, vs := range o.vals {
		if keptParams.MatchString(k) && len(vs) > 0 && vs[0] != "" {
			v.Set(k, vs[0])
		}
	}
	for i := 0; i+1 < len(set); i += 2 {
		if set[i+1] == "" {
			v.Del(set[i])
		} else {
			v.Set(set[i], set[i+1])
		}
	}
	if len(v) == 0 {
		return "/overview"
	}
	return "/overview?" + v.Encode()
}

// tablePage is the pager of a table of the page (NewPager): table is its key, "" for the runs table; its links
// are addresses of the Overview that keep the page's parameters (keptParams).
func (o *ovReq) tablePage(table string, defaultPer, total int) Pager {
	p := NewPager(o.r, table, defaultPer, total)
	perKey, pageKey := p.PerParam(), p.Param
	p.Link = func(page, per int) string {
		pg, pr := "", ""
		if page > 1 {
			pg = strconv.Itoa(page)
		}
		if per != defaultPer {
			pr = strconv.Itoa(per)
		}
		return o.link(pageKey, pg, perKey, pr)
	}
	p.Prev, p.Next = "", ""
	p.links()
	return p
}

// filterLink is the page with the filter q, back on the first page of runs.
func (o *ovReq) filterLink(q string) string { return o.link("q", strings.TrimSpace(q), "page", "") }

// toggle is the page with key:value added to or removed from the filter.
func (o *ovReq) toggle(key, value string, negate bool) string {
	return o.filterLink(toggleTerm(o.q, key, value, negate))
}

// rangeLink is the page narrowed to [start, end) in buckets of size.
func (o *ovReq) rangeLink(start, end time.Time, size string) string {
	return o.link("range", "", "from", start.In(o.loc).Format(time.RFC3339), "to", end.In(o.loc).Format(time.RFC3339),
		"bucket", size, "page", "")
}

func (s *Server) readOverview(r *http.Request) (*ovReq, error) {
	if err := r.ParseForm(); err != nil {
		return nil, badRequest{"The address of this page cannot be read: " + err.Error() + "."}
	}
	v := r.Form
	o := &ovReq{vals: v, now: s.clk.Now(), loc: time.Local, q: strings.TrimSpace(v.Get("q")), rng: v.Get("range"), r: r, color: s.color}
	from, to, bucket := v.Get("from"), v.Get("to"), v.Get("bucket")
	o.explicit = from != "" || to != ""
	start, end, size, rng, one, err := ovRange(o.now, o.loc, o.rng, from, to, bucket)
	if err != nil {
		return nil, err
	}
	// A plural step is read as its singular, and kept singular in the links the page writes.
	if one != bucket {
		v.Set("bucket", one)
	}
	o.rng = rng
	o.start, o.end, o.size = start, end, size
	o.f, o.probs = parseFilter(o.q)
	o.f.From, o.f.To = start, end

	o.sort = v.Get("sort")
	if o.sort == "" {
		o.sort = "-start"
	}
	switch strings.TrimPrefix(o.sort, "-") {
	case "start", "duration", "cost", "packages":
	default:
		return nil, badRequest{"The runs can be sorted by start, duration, cost or packages, not by " + strconv.Quote(o.sort) + "."}
	}
	o.page = 1
	if p := v.Get("page"); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 {
			return nil, badRequest{"The page of runs must be a whole number from 1, not " + strconv.Quote(p) + "."}
		}
		o.page = n
	}
	o.per = runsPageSize
	if n, err := strconv.Atoi(v.Get("per")); err == nil && slices.Contains(PageSizes, n) {
		o.per = n
	}
	o.by = v.Get("by")
	if o.by == "" {
		o.by = "cost"
	}
	if o.by != "cost" && o.by != "duration" && o.by != "tokens" {
		return nil, badRequest{"The most expensive packages can be ranked by cost, duration or tokens, not by " + strconv.Quote(o.by) + "."}
	}
	for k, vs := range v {
		if strings.HasPrefix(k, "top_") && len(vs) > 0 && vs[0] != "" {
			if n, err := strconv.Atoi(vs[0]); err != nil || (n != 5 && n != 10 && n != 25) {
				return nil, badRequest{"A chart shows the top 5, 10 or 25, not " + strconv.Quote(vs[0]) + "."}
			}
		}
		if strings.HasPrefix(k, "rows_") && len(vs) > 0 && vs[0] != "" {
			if n, err := strconv.Atoi(vs[0]); err != nil || n < 1 {
				return nil, badRequest{"The page of a chart's table must be a whole number from 1, not " + strconv.Quote(vs[0]) + "."}
			}
		}
	}
	return o, nil
}

// sentence ends a message with a full stop.
func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasSuffix(s, ".") || strings.HasSuffix(s, "?") || strings.HasSuffix(s, "!") {
		return s
	}
	return s + "."
}

func (o *ovReq) top(id string) int {
	if n, err := strconv.Atoi(o.vals.Get("top_" + id)); err == nil {
		return n
	}
	return defaultTop
}

// tableOpen tells whether the address asks for the table under chart id: one of its page parameters is set.
func (o *ovReq) tableOpen(id string) bool {
	return o.vals.Get("rows_"+id) != "" || o.vals.Get("per_"+id) != "" || o.vals.Get("page_"+id) != ""
}

// ---- the handlers

// overviewPage answers GET /overview: the overview of every run in one range and filter.
func (s *Server) overviewPage(w http.ResponseWriter, r *http.Request) {
	p, err := s.overviewData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	t, err := s.overviewTemplate()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pd := pageData{API: "/api/overview", D: p}
	s.frame(&pd)
	if r.URL.RawQuery != "" {
		pd.API += "?" + r.URL.RawQuery
	}
	pd.Title, pd.Nav, pd.Live = p.head()
	var b strings.Builder
	if err := t.Execute(&b, pd); err != nil {
		http.Error(w, "web: render overview: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}

// overviewAPI answers GET /api/overview: the numbers behind the overview page.
func (s *Server) overviewAPI(w http.ResponseWriter, r *http.Request) {
	p, err := s.overviewData(r)
	if err != nil {
		failJSON(w, err)
		return
	}
	writeJSON(w, http.StatusOK, overviewJSON(p))
}

// OverviewJSON is the answer of /api/overview.
type OverviewJSON struct {
	From     time.Time         `json:"from"`
	To       time.Time         `json:"to"`
	Bucket   string            `json:"bucket"`
	Range    string            `json:"range,omitempty"`
	Q        string            `json:"q"`
	Problems []filterq.Problem `json:"problems"`
	Cards    []ovCard          `json:"cards"`
	Totals   core.Cards        `json:"totals"`
	Previous *core.Cards       `json:"previous,omitempty"` // absent with range=all
	Charts   []*ovChart        `json:"charts"`
	Projects []string          `json:"projects"`
	Models   []string          `json:"models"`
	// Facets are the values of each filter key with their counts (core.FacetKeys); every key is present.
	Facets map[string][]core.FacetValue `json:"facets"`
	Empty  string                       `json:"empty,omitempty"`
	// InsightsEmpty says why the Insights show nothing; their charts and cards are then absent.
	InsightsEmpty string `json:"insights_empty,omitempty"`
	// Causes are the causes of a stop, and the failed checks (check), which the chart causes has as its note.
	Causes []ovCause `json:"causes"`
}

func overviewJSON(p *OverviewPage) OverviewJSON {
	j := OverviewJSON{From: p.From, To: p.To, Bucket: p.Bucket, Range: p.Range, Q: p.Q, Problems: p.Problems,
		Cards: p.Cards, Totals: p.Core.Cards, Projects: p.Core.Projects, Models: p.Core.Models, Empty: p.Empty,
		Charts: []*ovChart{}, InsightsEmpty: p.Insights.Empty, Facets: core.EmptyFacets(),
		Causes: append([]ovCause{}, p.Insights.Causes...)}
	for k, vs := range p.Core.Facets {
		if vs != nil {
			j.Facets[k] = vs
		}
	}
	j.Cards = append(append([]ovCard{}, p.Cards...), p.Insights.Cards...)
	if j.Problems == nil {
		j.Problems = []filterq.Problem{}
	}
	if p.ShowDiff {
		prev := p.Core.Previous
		j.Previous = &prev
	}
	panels := p.Panels
	if p.Insights.Empty == "" {
		panels = append(append([]ovPanel{}, p.Panels...), p.Insights.Panels...)
	}
	for _, pn := range panels {
		j.Charts = append(j.Charts, pn.Charts...)
	}
	return j
}

func (s *Server) overviewTemplate() (*template.Template, error) {
	return s.pageTemplate(template.FuncMap{"dotClass": dotClass}, "templates/overview.html",
		"templates/ov_bar.html", "templates/ov_side.html", "templates/ov_body.html")
}

// dotClass is the class of static/overview.css that gives a dot its colour: p0 to p11 for the project colours, s0
// to s5 for those of models and types, one word for a colour by meaning, po for any other.
func dotClass(c string) string {
	switch strings.ToLower(c) {
	case doneColor:
		return "c-done"
	case failedColor:
		return "c-failed"
	case accentColor:
		return "c-accent"
	case mutedColor:
		return "c-muted"
	}
	for i, sc := range seriesColors {
		if strings.EqualFold(sc, c) {
			return "s" + strconv.Itoa(i)
		}
	}
	for i, pc := range projectColors {
		if strings.EqualFold(pc, c) {
			return "p" + strconv.Itoa(i)
		}
	}
	return "po"
}

func (s *Server) overviewData(r *http.Request) (*OverviewPage, error) {
	o, err := s.readOverview(r)
	if err != nil {
		return nil, err
	}
	q := s.st.Query()
	ov, err := q.Overview(o.f, o.size)
	if err != nil {
		return nil, err
	}
	if ov.Facets == nil {
		ov.Facets = core.EmptyFacets()
	}
	runs, totals, err := q.RunsPage(o.f, o.sort, o.page, o.per)
	if err != nil {
		return nil, err
	}
	if last := pages(totals.Rows, o.per); totals.Rows > 0 && o.page > last {
		o.page = last
		if runs, totals, err = q.RunsPage(o.f, o.sort, o.page, o.per); err != nil {
			return nil, err
		}
	}
	topRows, other, err := q.TopPackages(o.f, o.by, o.top("expensive"))
	if err != nil {
		return nil, err
	}
	p := &OverviewPage{From: o.start, To: o.end, Bucket: o.size, Range: o.rng, Q: o.q, Problems: o.probs, Core: ov,
		ShowDiff: o.rng != "all" && !o.start.IsZero()}
	if ov.Cards.Runs == 0 && len(runs) == 0 {
		p.Empty = "No run started in this range with this filter. Choose a longer range or remove a filter term."
	}
	p.Chips = o.chips()
	for _, k := range []string{"range", "from", "to", "bucket"} {
		if val := o.vals.Get(k); val != "" {
			p.Hidden = append(p.Hidden, ovParam{k, val})
		}
	}
	if o.q != "" {
		p.BoxKeep = append(p.BoxKeep, ovParam{"q", o.q})
	}
	if b := o.vals.Get("bucket"); b != "" {
		p.BoxKeep = append(p.BoxKeep, ovParam{"bucket", b})
	}
	p.FromDate, p.ToDate = dateField(o.vals.Get("from"), o.start, o.loc, false), dateField(o.vals.Get("to"), o.end, o.loc, true)
	p.Presets = o.presets()
	p.Buckets = o.bucketChoices()
	p.Trail = o.trail()
	p.Cards = cards(ov, p.ShowDiff)
	p.Panels = o.charts(ov, topRows, other)
	p.Runs = o.runsTable(runs, totals)
	p.Insights = o.insights(q, p.ShowDiff)
	p.Panel = o.panel(ov) // after the insights: they name the package types of the range
	p.Side = o.side(p.Chips)
	p.Save = []ovParam{{"query", o.q}}
	for _, k := range []string{"range", "from", "to", "bucket"} {
		p.Save = append(p.Save, ovParam{k, o.vals.Get(k)})
	}
	if vs, err := q.Views(); err != nil {
		p.ViewsNote = "The saved views cannot be read: " + sentence(err.Error())
	} else {
		for _, v := range vs {
			p.Views = append(p.Views, ovView{Name: v.Name, Link: viewLink(v), Here: sameView(v, o)})
		}
	}
	return p, nil
}

// dateField is the value of a date field: the given date, else the day of t.
func dateField(given string, t time.Time, loc *time.Location, end bool) string {
	if len(given) == 10 {
		return given
	}
	if t.IsZero() {
		return ""
	}
	t = t.In(loc)
	if end && t.Hour() == 0 && t.Minute() == 0 && t.Second() == 0 {
		t = t.Add(-time.Second) // an end at midnight is the day before
	}
	return t.Format("2006-01-02")
}

func pages(total, size int) int {
	if total <= 0 {
		return 1
	}
	return (total + size - 1) / size
}

// ---- the bar

func (o *ovReq) chips() []ovLink {
	var out []ovLink
	terms := splitTerms(o.q)
	for i, t := range terms {
		rest := append(append([]string{}, terms[:i]...), terms[i+1:]...)
		out = append(out, ovLink{Label: t, Link: o.filterLink(strings.Join(rest, " "))})
	}
	return out
}

// splitTerms splits a filter into its terms, keeping quoted values together.
func splitTerms(q string) []string {
	var out []string
	var b strings.Builder
	quoted := false
	for _, c := range q {
		switch {
		case c == '"':
			quoted = !quoted
			b.WriteRune(c)
		case (c == ' ' || c == '\t') && !quoted:
			if b.Len() > 0 {
				out = append(out, b.String())
				b.Reset()
			}
		default:
			b.WriteRune(c)
		}
	}
	if b.Len() > 0 {
		out = append(out, b.String())
	}
	return out
}

var presetNames = []struct{ Key, Label string }{
	{"24h", "last 24 hours"}, {"7d", "last 7 days"}, {"30d", "last 30 days"}, {"90d", "last 90 days"}, {"all", "all time"},
}

func (o *ovReq) presets() []ovLink {
	var out []ovLink
	for _, p := range presetNames {
		out = append(out, ovLink{Label: p.Label, Link: o.link("range", p.Key, "from", "", "to", "", "bucket", "", "page", ""),
			Here: !o.explicit && o.rng == p.Key})
	}
	return out
}

func (o *ovReq) bucketChoices() []ovLink {
	cur := o.vals.Get("bucket")
	if cur == "" {
		cur = "auto"
	}
	var out []ovLink
	for _, b := range []string{"auto", "hour", "day", "week"} {
		val := b
		if b == "auto" {
			val = ""
		}
		out = append(out, ovLink{Label: map[string]string{"auto": "automatic", "hour": "hours", "day": "days", "week": "weeks"}[b],
			Link: o.link("bucket", val), Here: cur == b})
	}
	return out
}

// trail leads from all time down to the range shown: all time › week 49 › 3 Dec.
func (o *ovReq) trail() []ovLink {
	all := ovLink{Label: "all time", Link: o.link("range", "all", "from", "", "to", "", "bucket", "", "page", "")}
	if !o.explicit {
		if o.rng == "all" {
			all.Here, all.Link = true, ""
			return []ovLink{all}
		}
		label := o.rng
		for _, p := range presetNames {
			if p.Key == o.rng {
				label = p.Label
			}
		}
		return []ovLink{all, {Label: label, Here: true}}
	}
	out := []ovLink{all}
	start, end := o.start.In(o.loc), o.end.In(o.loc)
	if start.IsZero() || end.IsZero() {
		return append(out, ovLink{Label: rangeLabel(start, end), Here: true})
	}
	span := end.Sub(start)
	if span > 8*24*time.Hour {
		return append(out, ovLink{Label: rangeLabel(start, end), Here: true})
	}
	ws := weekStart(start)
	we := ws.AddDate(0, 0, 7)
	if !end.After(we) {
		_, wn := ws.ISOWeek()
		label := "week " + strconv.Itoa(wn)
		if ws.Year() != o.now.In(o.loc).Year() {
			label += " of " + strconv.Itoa(ws.Year())
		}
		if start.Equal(ws) && end.Equal(we) {
			return append(out, ovLink{Label: label, Here: true})
		}
		out = append(out, ovLink{Label: label, Link: o.rangeLink(ws, we, "day")})
	} else {
		return append(out, ovLink{Label: rangeLabel(start, end), Here: true})
	}
	ds := dayStart(start)
	de := ds.AddDate(0, 0, 1)
	if !end.After(de) {
		label := ds.Format("2 Jan")
		if start.Equal(ds) && end.Equal(de) {
			return append(out, ovLink{Label: label, Here: true})
		}
		out = append(out, ovLink{Label: label, Link: o.rangeLink(ds, de, "hour")})
		return append(out, ovLink{Label: start.Format("15:04") + " to " + end.Format("15:04"), Here: true})
	}
	return append(out, ovLink{Label: rangeLabel(start, end), Here: true})
}

func rangeLabel(start, end time.Time) string {
	switch {
	case start.IsZero() && end.IsZero():
		return "all time"
	case start.IsZero():
		return "until " + end.Format("2 Jan 2006 15:04")
	case end.IsZero():
		return "since " + start.Format("2 Jan 2006 15:04")
	}
	return start.Format("2 Jan 2006 15:04") + " to " + end.Format("2 Jan 2006 15:04")
}

func dayStart(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location())
}

// weekStart is the Monday that begins t's ISO week.
func weekStart(t time.Time) time.Time {
	d := dayStart(t)
	wd := (int(d.Weekday()) + 6) % 7
	return d.AddDate(0, 0, -wd)
}

// ---- the cards

func cards(ov core.Overview, diff bool) []ovCard {
	c, p := ov.Cards, ov.Previous
	tok := func(u core.Usage) int64 { return u.Input + u.Output + u.CacheRead + u.CacheWrite }
	out := []ovCard{
		{ID: "runs", Label: "Runs", Value: fmtInt(int64(c.Runs))},
		{ID: "packages", Label: "Packages finished", Value: fmtInt(int64(c.PackagesDone)),
			Note: fmtInt(int64(c.PackagesNotDone)) + " not finished"},
		{ID: "failure", Label: "Failure rate", Value: fmtPct(c.FailureRate)},
		{ID: "cost", Label: "Cost", Value: fmtUSD(c.Cost)},
		{ID: "tokens", Label: "Tokens", Value: fmtInt(tok(c.Tokens)),
			Note: fmt.Sprintf("%s in, %s out, %s cache read, %s cache write", fmtInt(c.Tokens.Input), fmtInt(c.Tokens.Output),
				fmtInt(c.Tokens.CacheRead), fmtInt(c.Tokens.CacheWrite))},
		{ID: "hours", Label: "Session hours", Value: strconv.FormatFloat(c.SessionHours, 'f', 1, 64) + " h"},
		{ID: "per_pr", Label: "Cost per merged pull request", Value: fmtUSD(c.CostPerMergedPR),
			Note: fmtInt(int64(c.MergedPRs)) + " merged"},
		{ID: "queue", Label: "Median queue wait", Value: fmtWait(c.QueueWaitMedian)},
		{ID: "peak", Label: "Highest memory peak", Value: fmtPeak(c.PeakBytes)},
	}
	if c.MergedPRs == 0 {
		out[6].Value, out[6].Note = "none merged", "No pull request of this range is merged yet."
	}
	// the counts: a large one is written short, the exact figure in its title
	for i, n := range map[int]int64{0: int64(c.Runs), 1: int64(c.PackagesDone), 4: tok(c.Tokens)} {
		if short := fmtShort(n); short != out[i].Value {
			out[i].Value, out[i].Exact = short, out[i].Value
		}
	}
	if !diff {
		return out
	}
	rel := func(i int, cur, prev float64) { out[i].Delta, out[i].Trend = relDelta(cur, prev) }
	rel(0, float64(c.Runs), float64(p.Runs))
	rel(1, float64(c.PackagesDone), float64(p.PackagesDone))
	d := (c.FailureRate - p.FailureRate) * 100
	out[2].Delta, out[2].Trend = fmt.Sprintf("%+.1f points against the period before", d), trend(d)
	if p.PackagesDone+p.PackagesNotDone == 0 {
		out[2].Delta, out[2].Trend = "the same as the period before", "same"
		if c.PackagesDone+c.PackagesNotDone > 0 {
			out[2].Delta, out[2].Trend = newDelta, "new"
		}
	}
	rel(3, c.Cost, p.Cost)
	rel(4, float64(tok(c.Tokens)), float64(tok(p.Tokens)))
	rel(5, c.SessionHours, p.SessionHours)
	if c.MergedPRs > 0 && p.MergedPRs > 0 {
		rel(6, c.CostPerMergedPR, p.CostPerMergedPR)
	} else if c.MergedPRs > 0 {
		out[6].Delta, out[6].Trend = newDelta, "new"
	}
	rel(7, float64(c.QueueWaitMedian), float64(p.QueueWaitMedian))
	rel(8, float64(c.PeakBytes), float64(p.PeakBytes))
	return out
}

func trend(d float64) string {
	switch {
	case d > 0:
		return "up"
	case d < 0:
		return "down"
	}
	return "same"
}

// newDelta is the change of a card that has a value now and none in the period before: nothing to compare
// against, so neither better nor worse (its pill is grey, without an arrow).
const newDelta = "new in this range"

// relDelta is the change of cur against prev in per cent, as words.
func relDelta(cur, prev float64) (string, string) {
	switch {
	case prev == 0 && cur == 0:
		return "the same as the period before", "same"
	case prev == 0:
		return newDelta, "new"
	}
	d := (cur - prev) / prev * 100
	if d > -0.05 && d < 0.05 {
		return "the same as the period before", "same"
	}
	return fmt.Sprintf("%+.0f%% against the period before", d), trend(d)
}

// fmtShort writes a large count short, with one decimal at most: 994.5M, 1.2B, 250K; below 100,000 it is
// exact (12,345).
func fmtShort(n int64) string {
	a := math.Abs(float64(n))
	if a < 1e5 {
		return fmtInt(n)
	}
	steps := []struct {
		v    float64
		unit string
	}{{1e3, "K"}, {1e6, "M"}, {1e9, "B"}, {1e12, "T"}}
	i := 0
	for i+1 < len(steps) && a >= steps[i+1].v {
		i++
	}
	x := math.Round(float64(n)/steps[i].v*10) / 10
	if math.Abs(x) >= 1000 && i+1 < len(steps) { // 999,960 rounds to 1000.0K: that is 1M
		i++
		x = math.Round(float64(n)/steps[i].v*10) / 10
	}
	return strings.TrimSuffix(strconv.FormatFloat(x, 'f', 1, 64), ".0") + steps[i].unit
}

func fmtPct(f float64) string { return strconv.FormatFloat(f*100, 'f', 1, 64) + "%" }
func fmtUSD(c float64) string { return fmt.Sprintf("$%.2f", c) }
func fmtPeak(n int64) string {
	if n <= 0 {
		return "not measured"
	}
	return ovBytes(float64(n))
}

// ovBytes writes a size in binary units, as the script does: 512 B, 1.5 GiB.
func ovBytes(n float64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	i := 0
	for n >= 1024 && i < len(units)-1 {
		n /= 1024
		i++
	}
	if i == 0 {
		return strconv.FormatFloat(n, 'f', 0, 64) + " B"
	}
	return strconv.FormatFloat(n, 'f', 1, 64) + " " + units[i]
}

func fmtWait(d time.Duration) string {
	if d <= 0 {
		return "0 s"
	}
	return fmtSecs(d.Seconds())
}

// fmtSecs writes seconds as a duration with its unit: 42 s, 3 min 5 s, 2 h 10 min.
func fmtSecs(s float64) string {
	switch {
	case s < 10:
		return strconv.FormatFloat(s, 'f', 1, 64) + " s"
	case s < 60:
		return strconv.FormatFloat(s, 'f', 0, 64) + " s"
	case s < 3600:
		m := int(s) / 60
		return fmt.Sprintf("%d min %d s", m, int(s)%60)
	}
	h := int(s) / 3600
	return fmt.Sprintf("%d h %d min", h, (int(s)%3600)/60)
}

// fmtUnit writes a chart's number with its unit.
func fmtUnit(unit string, v float64) string {
	switch unit {
	case "usd":
		return fmtUSD(v)
	case "seconds":
		return fmtSecs(v)
	case "bytes":
		return ovBytes(v)
	case "tokens":
		return fmtInt(int64(v)) + " tokens"
	}
	return fmtInt(int64(v))
}

// ---- the charts

func (o *ovReq) charts(ov core.Overview, top []core.PackageRow, other core.PackageRow) []ovPanel {
	ps := []ovPanel{
		{ID: "cost", Title: "Cost over time, by project", Charts: []*ovChart{o.costChart(ov)}},
		{ID: "packages", Title: "Packages finished and not finished", Charts: []*ovChart{o.packagesChart(ov)}},
		{ID: "tokens", Title: "Tokens over time, by model", Charts: []*ovChart{o.tokensChart(ov)}},
		{ID: "tools", Title: "Time by tool, checks apart", Charts: []*ovChart{o.toolsChart(ov)}},
		{ID: "checks", Title: "Checks", Charts: []*ovChart{o.checksSlowChart(ov), o.checksFailingChart(ov)}},
		{ID: "expensive", Title: "The most expensive packages", Charts: []*ovChart{o.packagesTopChart(top, other)}},
		{ID: "memory", Title: "Memory: estimated against measured, by project and class", Charts: []*ovChart{o.memoryChart(ov)}},
		{ID: "queue", Title: "Queue wait over time", Charts: []*ovChart{o.queueChart(ov)}},
		{ID: "outcomes", Title: "Runs by outcome", Charts: []*ovChart{o.outcomesChart(ov)}},
	}
	for _, p := range ps {
		for _, c := range p.Charts {
			c.Sub = len(p.Charts) > 1
			if !c.Sub {
				c.Card = p.Title
			}
			o.finish(c)
		}
	}
	return ps
}

// finish fills a chart's controls and table and empties it when it has nothing to draw.
func (o *ovReq) finish(c *ovChart) {
	if c.Labels == nil {
		c.Labels = []string{}
	}
	if c.Links == nil {
		c.Links = make([]string, len(c.Labels))
	}
	if c.Series == nil {
		c.Series = []ovSeries{}
	}
	if c.Empty == "" && !hasData(c) {
		c.Empty = "Nothing to show in this range."
	}
	if !hasData(c) {
		c.Labels, c.Links, c.Open, c.Series = []string{}, []string{}, nil, []ovSeries{}
		return
	}
	c.Empty = ""
	if c.Top > 0 {
		for _, n := range topChoices {
			c.Tops = append(c.Tops, ovLink{Label: strconv.Itoa(n), Link: o.link("top_"+c.ID, strconv.Itoa(n)), Here: n == c.Top})
		}
	}
	c.Table = o.table(c)
}

func hasData(c *ovChart) bool {
	for _, s := range c.Series {
		for _, v := range s.Data {
			if v != 0 {
				return true
			}
		}
	}
	return false
}

// table is one page of the numbers of a chart.
func (o *ovReq) table(c *ovChart) ovTable {
	t := ovTable{Head: []ovCell{{Text: c.Axis}}}
	stacked := c.Kind == "stacked" || c.Kind == "hstacked"
	for _, s := range c.Series {
		t.Head = append(t.Head, ovCell{Text: s.Name, Link: s.Link, Color: s.Color, Num: true})
	}
	if stacked && len(c.Series) > 1 {
		t.Head = append(t.Head, ovCell{Text: "total", Num: true})
	}
	for _, e := range c.Extra {
		t.Head = append(t.Head, ovCell{Text: e.Name, Num: true})
	}
	if c.Open != nil {
		t.Head = append(t.Head, ovCell{Text: ""})
	}
	t.Pager = o.tablePage(c.ID, tableRowsPage, len(c.Labels))
	t.Open = o.tableOpen(c.ID)
	for i := t.Pager.From; i < t.Pager.To; i++ {
		row := []ovCell{{Text: c.Labels[i], Link: c.Links[i]}}
		sum := 0.0
		for _, s := range c.Series {
			row = append(row, ovCell{Text: fmtUnit(c.Unit, s.Data[i]), Num: true})
			sum += s.Data[i]
		}
		if stacked && len(c.Series) > 1 {
			row = append(row, ovCell{Text: fmtUnit(c.Unit, sum), Num: true})
		}
		for _, e := range c.Extra {
			cell := ovCell{Num: true}
			if i < len(e.Cells) {
				cell.Text = e.Cells[i]
			}
			row = append(row, cell)
		}
		if c.Open != nil {
			cell := ovCell{}
			if c.Open[i] != "" {
				cell = ovCell{Text: "open", Link: c.Open[i]}
			}
			row = append(row, cell)
		}
		t.Rows = append(t.Rows, row)
	}
	return t
}

// finer is the bucket size a drilled bucket is shown in.
func finer(size string) string {
	if size == "week" {
		return "day"
	}
	return "hour"
}

func bucketEnd(start time.Time, size string) time.Time {
	switch size {
	case "week":
		return start.AddDate(0, 0, 7)
	case "day":
		return start.AddDate(0, 0, 1)
	}
	return start.Add(time.Hour)
}

func (o *ovReq) bucketLabel(t time.Time, size string, multiDay bool) string {
	t = t.In(o.loc)
	switch size {
	case "week":
		_, w := t.ISOWeek()
		return "week " + strconv.Itoa(w) + " (" + t.Format("2 Jan") + ")"
	case "day":
		return t.Format("Mon 2 Jan")
	}
	if multiDay {
		return t.Format("2 Jan 15:04")
	}
	return t.Format("15:04")
}

// timeAxis gives the labels and drill-down links of the buckets.
func (o *ovReq) timeAxis(ov core.Overview) ([]string, []string) {
	size := ov.Bucket
	if size == "" {
		size = o.size
	}
	multi := len(ov.Buckets) > 0 && ov.Buckets[len(ov.Buckets)-1].Start.Sub(ov.Buckets[0].Start) >= 24*time.Hour
	labels := make([]string, len(ov.Buckets))
	links := make([]string, len(ov.Buckets))
	for i, b := range ov.Buckets {
		end := bucketEnd(b.Start, size)
		if i+1 < len(ov.Buckets) {
			end = ov.Buckets[i+1].Start
		}
		labels[i] = o.bucketLabel(b.Start, size, multi)
		links[i] = o.rangeLink(b.Start, end, finer(size))
	}
	return labels, links
}

// topKeys orders keys by their total, largest first, and keeps n; the rest are returned apart.
func topKeys(totals map[string]float64, n int) (keep, rest []string) {
	keys := make([]string, 0, len(totals))
	for k := range totals {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if totals[keys[i]] != totals[keys[j]] {
			return totals[keys[i]] > totals[keys[j]]
		}
		return keys[i] < keys[j]
	})
	if len(keys) <= n {
		return keys, nil
	}
	return keys[:n], keys[n:]
}

// bySeries makes one series per key of the buckets' maps, the top n by total, the rest summed as "other".
func (o *ovReq) bySeries(ov core.Overview, n int, val func(core.Bucket) map[string]float64, key string) []ovSeries {
	totals := map[string]float64{}
	for _, b := range ov.Buckets {
		for k, v := range val(b) {
			totals[k] += v
		}
	}
	keep, rest := topKeys(totals, n)
	// a model's colour goes by its name among all of the range, so ranking or filtering does not repaint it
	names := slices.Clone(ov.Models)
	for k := range totals {
		names = append(names, k)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	var out []ovSeries
	for _, k := range keep {
		s := ovSeries{Name: k, Data: make([]float64, len(ov.Buckets))}
		if key == "project" {
			s.Color, s.Link, s.Off = o.color(k), o.toggle("project", k, false), o.toggle("project", k, true)
		} else {
			s.Color, s.Link = seriesColor(slices.Index(names, k)), o.toggle(key, k, false)
		}
		for i, b := range ov.Buckets {
			s.Data[i] = val(b)[k]
		}
		out = append(out, s)
	}
	if len(rest) > 0 {
		s := ovSeries{Name: "other", Color: otherColor, Data: make([]float64, len(ov.Buckets))}
		for i, b := range ov.Buckets {
			m := val(b)
			for _, k := range rest {
				s.Data[i] += m[k]
			}
		}
		out = append(out, s)
	}
	return out
}

func (o *ovReq) costChart(ov core.Overview) *ovChart {
	c := &ovChart{ID: "cost", Title: "Cost by project", Kind: "stacked", Unit: "usd", Axis: "Period", Top: o.top("cost"),
		Empty: "No run cost anything in this range."}
	c.Labels, c.Links = o.timeAxis(ov)
	c.Series = o.bySeries(ov, c.Top, func(b core.Bucket) map[string]float64 { return b.Cost }, "project")
	return c
}

func (o *ovReq) packagesChart(ov core.Overview) *ovChart {
	c := &ovChart{ID: "packages", Title: "Packages that ended", Kind: "stacked", Unit: "count", Axis: "Period",
		Empty: "No package ended in this range."}
	c.Labels, c.Links = o.timeAxis(ov)
	done := ovSeries{Name: "finished", Color: doneColor, Data: make([]float64, len(ov.Buckets))}
	not := ovSeries{Name: "not finished", Color: failedColor, Data: make([]float64, len(ov.Buckets))}
	for i, b := range ov.Buckets {
		done.Data[i], not.Data[i] = float64(b.Done), float64(b.NotDone)
	}
	c.Series = []ovSeries{done, not}
	return c
}

func (o *ovReq) tokensChart(ov core.Overview) *ovChart {
	c := &ovChart{ID: "tokens", Title: "Tokens by model", Kind: "stacked", Unit: "tokens", Axis: "Period", Top: o.top("tokens"),
		Empty: "No tokens were used in this range."}
	c.Labels, c.Links = o.timeAxis(ov)
	c.Series = o.bySeries(ov, c.Top, func(b core.Bucket) map[string]float64 {
		m := make(map[string]float64, len(b.Tokens))
		for k, v := range b.Tokens {
			m[k] = float64(v)
		}
		return m
	}, "model")
	return c
}

func (o *ovReq) toolsChart(ov core.Overview) *ovChart {
	c := &ovChart{ID: "tools", Title: "Time by tool", Kind: "hstacked", Unit: "seconds", Axis: "Tool", Top: o.top("tools"),
		Empty: "No tool call was recorded in this range."}
	var tools []core.NamedDur
	var check *core.NamedDur
	for i, t := range ov.Tools {
		if t.Name == "check" {
			check = &ov.Tools[i]
			continue
		}
		tools = append(tools, t)
	}
	sort.SliceStable(tools, func(i, j int) bool { return tools[i].Total > tools[j].Total })
	tool := ovSeries{Name: "tools", Color: accentColor}
	checks := ovSeries{Name: "checks", Color: mutedColor}
	add := func(label string, d time.Duration, isCheck bool) {
		c.Labels = append(c.Labels, label)
		if isCheck {
			tool.Data, checks.Data = append(tool.Data, 0), append(checks.Data, d.Seconds())
		} else {
			tool.Data, checks.Data = append(tool.Data, d.Seconds()), append(checks.Data, 0)
		}
	}
	var rest time.Duration
	for i, t := range tools {
		if i < c.Top {
			add(t.Name, t.Total, false)
		} else {
			rest += t.Total
		}
	}
	if len(tools) > c.Top {
		add("other", rest, false)
	}
	if check != nil {
		add("checks (wavego check)", check.Total, true)
	}
	c.Series = []ovSeries{tool, checks}
	return c
}

func (o *ovReq) checksSlowChart(ov core.Overview) *ovChart {
	c := &ovChart{ID: "checks_slow", Title: "The slowest checks", Kind: "hbar", Unit: "seconds", Axis: "Check", Top: o.top("checks_slow"),
		Empty: "No check ran in this range."}
	mean := ovSeries{Name: "mean", Color: accentColor}
	max := ovSeries{Name: "longest", Color: mutedColor}
	var other core.CheckStat
	var otherSum time.Duration
	for i, s := range ov.ChecksSlow {
		if i >= c.Top {
			other.Runs += s.Runs
			otherSum += s.Mean * time.Duration(s.Runs)
			if s.Max > other.Max {
				other.Max = s.Max
			}
			continue
		}
		c.Labels = append(c.Labels, s.Name)
		mean.Data, max.Data = append(mean.Data, s.Mean.Seconds()), append(max.Data, s.Max.Seconds())
	}
	if len(ov.ChecksSlow) > c.Top {
		if other.Runs > 0 {
			other.Mean = otherSum / time.Duration(other.Runs)
		}
		c.Labels = append(c.Labels, "other")
		mean.Data, max.Data = append(mean.Data, other.Mean.Seconds()), append(max.Data, other.Max.Seconds())
	}
	c.Series = []ovSeries{mean, max}
	return c
}

func (o *ovReq) checksFailingChart(ov core.Overview) *ovChart {
	c := &ovChart{ID: "checks_failing", Title: "The checks that fail most", Kind: "hstacked", Unit: "count", Axis: "Check",
		Top: o.top("checks_failing"), Empty: "No check failed in this range."}
	failed := ovSeries{Name: "failed", Color: failedColor}
	passed := ovSeries{Name: "passed", Color: doneColor}
	var of, op int
	for i, s := range ov.ChecksFailing {
		if i >= c.Top {
			of += s.Failed
			op += s.Runs - s.Failed
			continue
		}
		c.Labels = append(c.Labels, s.Name)
		failed.Data, passed.Data = append(failed.Data, float64(s.Failed)), append(passed.Data, float64(s.Runs-s.Failed))
	}
	if len(ov.ChecksFailing) > c.Top {
		c.Labels = append(c.Labels, "other")
		failed.Data, passed.Data = append(failed.Data, float64(of)), append(passed.Data, float64(op))
	}
	c.Series = []ovSeries{failed, passed}
	if !anyNonZero(failed.Data) {
		c.Series = nil
		c.Labels = nil
	}
	return c
}

func anyNonZero(v []float64) bool {
	for _, x := range v {
		if x != 0 {
			return true
		}
	}
	return false
}

func (o *ovReq) packagesTopChart(rows []core.PackageRow, other core.PackageRow) *ovChart {
	unit := map[string]string{"cost": "usd", "duration": "seconds", "tokens": "tokens"}[o.by]
	c := &ovChart{ID: "expensive", Title: "The most expensive packages", Kind: "hbar", Unit: unit, Axis: "Package", Top: o.top("expensive"),
		Empty: "No package ended in this range."}
	val := func(r core.PackageRow) float64 {
		switch o.by {
		case "duration":
			return r.Duration.Seconds()
		case "tokens":
			return float64(r.Tokens)
		}
		return r.Cost
	}
	s := ovSeries{Name: map[string]string{"cost": "cost", "duration": "duration", "tokens": "tokens"}[o.by], Color: accentColor}
	model := ovExtra{Name: "model"}
	c.Open = []string{}
	for _, r := range rows {
		m := r.Model
		if m != "" && r.Effort != "" {
			m += ", " + r.Effort
		}
		model.Cells = append(model.Cells, m)
		c.Labels = append(c.Labels, string(r.Pkg)+" · "+cmp.Or(r.Title, r.Run))
		c.Links = append(c.Links, o.toggle("pkg", string(r.Pkg), false))
		c.Open = append(c.Open, "/runs/"+url.PathEscape(r.Run)+"/"+url.PathEscape(string(r.Pkg)))
		s.Data = append(s.Data, val(r))
	}
	if v := val(other); v != 0 {
		c.Note = othersNote(o.by, other.Packages, fmtUnit(unit, v))
	}
	c.Series = []ovSeries{s}
	c.Extra = []ovExtra{model}
	for _, b := range []struct{ key, label string }{{"cost", "by cost"}, {"duration", "by duration"}, {"tokens", "by tokens"}} {
		c.Modes = append(c.Modes, ovLink{Label: b.label, Link: o.link("by", b.key), Here: o.by == b.key})
	}
	return c
}

// othersNote says what the packages under the shown ones come to; as a bar their sum would flatten every other.
func othersNote(by string, n int, sum string) string {
	verb := map[string]string{"cost": "cost", "duration": "took", "tokens": "used"}[by]
	if n == 1 {
		return "The other package " + verb + " " + sum + "."
	}
	return "The other " + fmtInt(int64(n)) + " packages " + verb + " " + sum + " together."
}

func (o *ovReq) memoryChart(ov core.Overview) *ovChart {
	c := &ovChart{ID: "memory", Title: "Memory by project and class", Kind: "hbar", Unit: "bytes", Axis: "Project and class", Top: o.top("memory"),
		Empty: "No memory was measured in this range."}
	mem := append([]core.MemStat(nil), ov.Memory...)
	sort.SliceStable(mem, func(i, j int) bool { return mem[i].MaxPeak > mem[j].MaxPeak })
	est := ovSeries{Name: "estimate", Color: mutedColor}
	mean := ovSeries{Name: "mean peak", Color: accentColor}
	max := ovSeries{Name: "highest peak", Color: seriesColors[5]}
	var other core.MemStat
	var sumEst, sumMean float64
	for i, m := range mem {
		if i >= c.Top {
			other.Sessions += m.Sessions
			sumEst += float64(m.Estimate) * float64(m.Sessions)
			sumMean += float64(m.MeanPeak) * float64(m.Sessions)
			if m.MaxPeak > other.MaxPeak {
				other.MaxPeak = m.MaxPeak
			}
			continue
		}
		c.Labels = append(c.Labels, m.Project+" · "+m.Class)
		c.Links = append(c.Links, o.toggle("project", m.Project, false))
		est.Data = append(est.Data, float64(m.Estimate))
		mean.Data = append(mean.Data, float64(m.MeanPeak))
		max.Data = append(max.Data, float64(m.MaxPeak))
	}
	if len(mem) > c.Top {
		c.Labels = append(c.Labels, "other")
		c.Links = append(c.Links, "")
		if other.Sessions > 0 {
			sumEst /= float64(other.Sessions)
			sumMean /= float64(other.Sessions)
		}
		est.Data = append(est.Data, sumEst)
		mean.Data = append(mean.Data, sumMean)
		max.Data = append(max.Data, float64(other.MaxPeak))
	}
	c.Series = []ovSeries{est, mean, max}
	return c
}

func (o *ovReq) queueChart(ov core.Overview) *ovChart {
	c := &ovChart{ID: "queue", Title: "Mean queue wait", Kind: "line", Unit: "seconds", Axis: "Period",
		Empty: "No package waited in the queue in this range."}
	c.Labels, c.Links = o.timeAxis(ov)
	s := ovSeries{Name: "mean wait", Color: accentColor, Data: make([]float64, len(ov.Buckets))}
	for i, b := range ov.Buckets {
		s.Data[i] = b.QueueWaitMean.Seconds()
	}
	c.Series = []ovSeries{s}
	return c
}

func (o *ovReq) outcomesChart(ov core.Overview) *ovChart {
	c := &ovChart{ID: "outcomes", Title: "Runs by outcome", Kind: "bar", Unit: "count", Axis: "Outcome",
		Empty: "No run ended in this range."}
	keys := []string{"finished", "stopped", "interrupted", "cancelled"}
	var extra []string
	for k := range ov.Outcomes {
		if !has(keys, k) {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	s := ovSeries{Name: "runs", Color: accentColor}
	for _, k := range append(keys, extra...) {
		c.Labels = append(c.Labels, k)
		c.Links = append(c.Links, o.toggle("status", k, false))
		s.Data = append(s.Data, float64(ov.Outcomes[k]))
	}
	c.Series = []ovSeries{s}
	return c
}

// ---- the insights

// causeWords are the causes of a stop as the page writes them, in the order of SPEC §6.
var causeWords = []struct{ Key, Words string }{
	{"check", "failed check"}, {"verify", "failed verify"}, {"timeout", "timeout"}, {"oom", "out of memory"},
	{"pressure", "memory pressure stop"}, {"ratelimit", "rate-limit pause"}, {"integration", "failed integration"},
	{"budget", "budget reached"}, {"interrupted", "interrupted"}, {"stopped", "stopped by the owner"},
}

func causeLabel(c string) string {
	for _, w := range causeWords {
		if w.Key == c {
			return w.Words
		}
	}
	return c
}

// insightsEmpty is true when the insights have nothing at all to show.
func insightsEmpty(in core.Insights) bool {
	return len(in.Accuracy) == 0 && len(in.Causes) == 0 && len(in.Parallel) == 0 && in.Rework.Cost == 0 &&
		in.Rework.Sessions == 0 && in.Rework.Unknown == 0 && in.CacheShare == 0 &&
		len(in.Models) == 0 && len(in.Context) == 0 && in.ContextUnknown == 0
}

// insights asks the store what the runs of the range and filter teach and makes the Insights part of the page.
// With diff, the same filter over the period before gives each card its change.
func (o *ovReq) insights(q core.Query, diff bool) ovInsights {
	in, err := q.Insights(o.f)
	empty := ""
	switch {
	case err != nil:
		empty = "The insights cannot be shown now: " + sentence(err.Error())
		in = core.Insights{}
	case insightsEmpty(in):
		empty = "No run finished in this range with this filter, so there is nothing to learn from yet. " +
			"Choose a longer range or remove a filter term."
	}
	bs, budgets := budgetsOf(q, o.f)
	contextCharts := []*ovChart{o.contextChart(in)}
	if budgets {
		contextCharts = append(contextCharts, o.budgetChart(bs))
	}
	out := ovInsights{Empty: empty, Panels: []ovPanel{
		{ID: "accuracy", Title: "Forecast against actual", Charts: []*ovChart{o.accuracyCostChart(in), o.accuracyDurationChart(in)}},
		{ID: "causes", Title: "Why packages stop", Charts: []*ovChart{o.causesChart(in)}},
		{ID: "rework", Title: "Cost of rework, by project", Charts: []*ovChart{o.reworkChart(in)}},
		{ID: "parallel", Title: "How parallel the runs were", Charts: []*ovChart{o.parallelChart(in)}},
		{ID: "models", Title: "Models by type", Charts: []*ovChart{o.modelsChart(in)}},
		{ID: "context", Title: "Context per turn", Charts: contextCharts},
	}}
	if budgets {
		out.Panels = append(out.Panels, ovPanel{ID: "inlined", Title: "Inlined and never used", Charts: []*ovChart{o.inlinedChart(bs)}})
	}
	for _, c := range in.Causes {
		out.Causes = append(out.Causes, ovCause{c.Cause, c.Count, c.Cost, c.Time.Seconds()})
	}
	for _, m := range in.Models {
		o.types = append(o.types, m.Type)
	}
	for _, r := range in.Context {
		o.types = append(o.types, r.Type)
	}
	for _, p := range out.Panels {
		for _, c := range p.Charts {
			c.Sub, c.Deep = len(p.Charts) > 1, true
			if !c.Sub {
				c.Card = p.Title
			}
			if empty != "" {
				c.Labels, c.Series, c.Empty, c.Note = nil, nil, empty, ""
			}
			o.finish(c)
		}
	}
	if empty != "" {
		return out
	}
	var prev *core.Insights
	if diff {
		pf := o.f
		pf.From, pf.To = o.f.From.Add(-o.f.To.Sub(o.f.From)), o.f.From
		if pi, err := q.Insights(pf); err == nil {
			prev = &pi
		}
	}
	out.Cards = append(insightCards(in, prev, diff), contextCards(in, prev, diff)...)
	if budgets {
		out.Cards = append(out.Cards, budgetCard(bs))
	}
	return out
}

// insightCards are the four cards of the insights; prev, when known, gives their change.
func insightCards(in core.Insights, prev *core.Insights, diff bool) []ovCard {
	fe := ovCard{ID: "forecast-error", Label: "Forecast error, median", Value: "no forecast yet",
		Note: "No run that finished in this range had a forecast."}
	if n := forecastRuns(in); n > 0 {
		fe.Value = fmt.Sprintf("%.0f%% on cost", in.CostErrMedian)
		fe.Note = fmt.Sprintf("%.0f%% on duration, over %s", in.DurationErrMedian, plural(n, "run"))
	}
	rw := ovCard{ID: "rework", Label: "Cost of rework", Value: fmtUSD(in.Rework.Cost),
		Note: fmt.Sprintf("%s of all cost, %s", fmtPct(in.Rework.Share), plural(in.Rework.Sessions, "session"))}
	if u := in.Rework.Unknown; u > 0 {
		rw.Note += "; " + reworkUnknown(u)
	}
	sp := ovCard{ID: "speedup", Label: "Mean speed-up", Value: "no finished run",
		Note: "No run finished in this range."}
	if len(in.Parallel) > 0 {
		sp.Value = strconv.FormatFloat(in.SpeedupMean, 'f', 1, 64) + " times"
		sp.Note = "session time over wall time, over " + plural(len(in.Parallel), "run")
	}
	ca := ovCard{ID: "cache", Label: "Input read from cache", Value: fmtPct(in.CacheShare),
		Note: "the share of all input tokens that were read from cache"}
	if !diff {
		return []ovCard{fe, rw, sp, ca}
	}
	d := (in.CacheShare - in.CacheSharePrevious) * 100
	ca.Delta, ca.Trend = fmt.Sprintf("%+.1f points against the period before", d), trend(d)
	if in.CacheSharePrevious == 0 {
		ca.Delta, ca.Trend = "nothing read from cache in the period before", ""
	}
	switch {
	case prev == nil:
		for _, c := range []*ovCard{&fe, &rw, &sp} {
			c.Delta = "the period before cannot be read"
		}
	default:
		if forecastRuns(in) > 0 {
			if forecastRuns(*prev) == 0 {
				fe.Delta = "no forecast in the period before"
			} else {
				dc, dd := in.CostErrMedian-prev.CostErrMedian, in.DurationErrMedian-prev.DurationErrMedian
				fe.Delta, fe.Trend = fmt.Sprintf("%+.0f points on cost, %+.0f on duration against the period before", dc, dd), trend(dc)
			}
		}
		rw.Delta, rw.Trend = relDelta(in.Rework.Cost, prev.Rework.Cost)
		if len(in.Parallel) > 0 {
			if len(prev.Parallel) == 0 {
				sp.Delta = "no finished run in the period before"
			} else {
				sp.Delta, sp.Trend = relDelta(in.SpeedupMean, prev.SpeedupMean)
			}
		}
	}
	return []ovCard{fe, rw, sp, ca}
}

// forecastRuns counts the finished runs that had a forecast.
func forecastRuns(in core.Insights) int {
	n := 0
	for _, a := range in.Accuracy {
		if a.Basis > 0 || a.ForecastCost > 0 || a.ForecastDuration > 0 {
			n++
		}
	}
	return n
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmtInt(int64(n)) + " " + word + "s"
}

// reworkUnknown says in words how many packages of older history have no cost per session.
func reworkUnknown(n int) string {
	if n == 1 {
		return "1 package is unknown: older history has no cost per session for it, so it is left out"
	}
	return fmtInt(int64(n)) + " packages are unknown: older history has no cost per session for them, so they are left out"
}

// errPct is how far actual came from forecast, in per cent of the forecast.
func errPct(forecast, actual float64) string {
	if forecast <= 0 {
		return "no forecast"
	}
	return fmt.Sprintf("%+.0f%%", (actual-forecast)/forecast*100)
}

// newest keeps the first n rows (the store gives them newest first).
func newest[T any](rows []T, n int) []T {
	if len(rows) > n {
		return rows[:n]
	}
	return rows
}

func runLink(run string) string { return "/runs/" + url.PathEscape(run) }

func (o *ovReq) accuracyCostChart(in core.Insights) *ovChart {
	c := &ovChart{ID: "accuracy-cost", Title: "Cost: forecast and actual, newest runs", Kind: "bar", Unit: "usd", Axis: "Run",
		Top: o.top("accuracy-cost"), Empty: "No run finished in this range."}
	fc, ac := ovSeries{Name: "forecast", Color: mutedColor}, ovSeries{Name: "actual", Color: accentColor}
	e := ovExtra{Name: "actual against forecast"}
	est, peak := ovExtra{Name: "memory estimate"}, ovExtra{Name: "memory peak"}
	basis := ovExtra{Name: "forecast based on"}
	for _, a := range newest(in.Accuracy, c.Top) {
		c.Labels = append(c.Labels, a.Run)
		c.Links = append(c.Links, runLink(a.Run))
		fc.Data, ac.Data = append(fc.Data, a.ForecastCost), append(ac.Data, a.Cost)
		e.Cells = append(e.Cells, errPct(a.ForecastCost, a.Cost))
		est.Cells, peak.Cells = append(est.Cells, fmtEstimate(a.Estimate)), append(peak.Cells, fmtPeak(a.Peak))
		b := "no forecast"
		if a.Basis > 0 {
			b = plural(a.Basis, "package")
		}
		basis.Cells = append(basis.Cells, b)
	}
	c.Series = []ovSeries{fc, ac}
	c.Extra = []ovExtra{e, est, peak, basis}
	return c
}

func fmtEstimate(n int64) string {
	if n <= 0 {
		return "none"
	}
	return ovBytes(float64(n))
}

func (o *ovReq) accuracyDurationChart(in core.Insights) *ovChart {
	c := &ovChart{ID: "accuracy-duration", Title: "Duration: forecast and actual, newest runs", Kind: "bar", Unit: "seconds", Axis: "Run",
		Top: o.top("accuracy-duration"), Empty: "No run finished in this range."}
	fc, ac := ovSeries{Name: "forecast", Color: mutedColor}, ovSeries{Name: "actual", Color: accentColor}
	e := ovExtra{Name: "actual against forecast"}
	for _, a := range newest(in.Accuracy, c.Top) {
		c.Labels = append(c.Labels, a.Run)
		c.Links = append(c.Links, runLink(a.Run))
		fc.Data, ac.Data = append(fc.Data, a.ForecastDuration.Seconds()), append(ac.Data, a.Duration.Seconds())
		e.Cells = append(e.Cells, errPct(a.ForecastDuration.Seconds(), a.Duration.Seconds()))
	}
	c.Series = []ovSeries{fc, ac}
	c.Extra = []ovExtra{e}
	return c
}

func (o *ovReq) causesChart(in core.Insights) *ovChart {
	c := &ovChart{ID: "causes", Title: "Why packages stop", Kind: "hbar", Unit: "count", Axis: "Cause", Top: o.top("causes"),
		Empty: "No package stopped in this range."}
	var causes []core.CauseStat
	for _, s := range in.Causes {
		if s.Cause == store.CauseCheck { // the session goes on after one: no stop
			c.Note = failedChecksNote(s.Count, in.ChecksFixed)
			continue
		}
		causes = append(causes, s)
	}
	sort.SliceStable(causes, func(i, j int) bool { return causes[i].Count > causes[j].Count })
	n := ovSeries{Name: "stops", Color: accentColor}
	cost, tm := ovExtra{Name: "cost"}, ovExtra{Name: "time"}
	var other core.CauseStat
	for i, s := range causes {
		if i >= c.Top {
			other.Count += s.Count
			other.Cost += s.Cost
			other.Time += s.Time
			continue
		}
		c.Labels = append(c.Labels, causeLabel(s.Cause))
		n.Data = append(n.Data, float64(s.Count))
		cost.Cells, tm.Cells = append(cost.Cells, fmtUSD(s.Cost)), append(tm.Cells, fmtWait(s.Time))
	}
	if len(causes) > c.Top {
		c.Labels = append(c.Labels, "other")
		n.Data = append(n.Data, float64(other.Count))
		cost.Cells, tm.Cells = append(cost.Cells, fmtUSD(other.Cost)), append(tm.Cells, fmtWait(other.Time))
	}
	c.Series = []ovSeries{n}
	c.Extra = []ovExtra{cost, tm}
	return c
}

// failedChecksNote says how many checks failed, and how many of them in packages that were done in the end.
func failedChecksNote(failed, fixed int) string {
	left := failed - fixed
	checks := func(n int) string { return plural(n, "check") + " failed" }
	switch {
	case failed <= 0:
		return ""
	case left <= 0 && failed == 1:
		return "1 check failed and was fixed in the session."
	case left <= 0:
		return checks(failed) + " and were fixed in the session."
	case fixed <= 0:
		return checks(failed) + " in packages that did not finish."
	}
	was := " and were"
	if fixed == 1 {
		was = " and was"
	}
	return checks(fixed) + was + " fixed in the session; " + fmtInt(int64(left)) + " more failed in packages that did not finish."
}

func (o *ovReq) reworkChart(in core.Insights) *ovChart {
	c := &ovChart{ID: "rework", Title: "Cost of rework, by project", Kind: "hbar", Unit: "usd", Axis: "Project", Top: o.top("rework"),
		Empty: "No session was spent again on a package in this range."}
	keep, rest := topKeys(in.Rework.ByProject, c.Top)
	s := ovSeries{Name: "rework", Color: accentColor}
	for _, p := range keep {
		c.Labels = append(c.Labels, p)
		c.Links = append(c.Links, o.toggle("project", p, false))
		s.Data = append(s.Data, in.Rework.ByProject[p])
	}
	if len(rest) > 0 {
		sum := 0.0
		for _, p := range rest {
			sum += in.Rework.ByProject[p]
		}
		c.Labels = append(c.Labels, "other")
		c.Links = append(c.Links, "")
		s.Data = append(s.Data, sum)
	}
	c.Series = []ovSeries{s}
	c.Note = fmt.Sprintf("%s in all, %s of all cost, over %s.", fmtUSD(in.Rework.Cost), fmtPct(in.Rework.Share),
		plural(in.Rework.Sessions, "session"))
	if u := in.Rework.Unknown; u > 0 {
		c.Note += " " + strings.ToUpper(reworkUnknown(u)[:1]) + reworkUnknown(u)[1:] + "."
	}
	return c
}

func (o *ovReq) parallelChart(in core.Insights) *ovChart {
	c := &ovChart{ID: "parallel", Title: "Wall time, session time and queue wait, newest runs", Kind: "bar", Unit: "seconds", Axis: "Run",
		Top: o.top("parallel"), Empty: "No run finished in this range."}
	wall, sess, wait := ovSeries{Name: "wall time", Color: accentColor}, ovSeries{Name: "session time", Color: mutedColor},
		ovSeries{Name: "queue wait", Color: seriesColors[5]}
	mean, max := ovExtra{Name: "mean sessions at once"}, ovExtra{Name: "most sessions at once"}
	for _, r := range newest(in.Parallel, c.Top) {
		c.Labels = append(c.Labels, r.Run)
		c.Links = append(c.Links, runLink(r.Run))
		wall.Data, sess.Data, wait.Data = append(wall.Data, r.Wall.Seconds()), append(sess.Data, r.Sessions.Seconds()), append(wait.Data, r.QueueWait.Seconds())
		mean.Cells = append(mean.Cells, strconv.FormatFloat(r.Mean, 'f', 1, 64)+" sessions")
		max.Cells = append(max.Cells, plural(r.Max, "session"))
	}
	c.Series = []ovSeries{wall, sess, wait}
	c.Extra = []ovExtra{mean, max}
	return c
}

// typeLabel is a package type in words.
func typeLabel(t string) string {
	if t == "" {
		return "no type"
	}
	return t
}

// fewPackages is the count under which a model's row is marked "few" (SPEC §5).
const fewPackages = 5

// modelsChart is how each model did on each type of package, the rows with the most packages first.
func (o *ovReq) modelsChart(in core.Insights) *ovChart {
	c := &ovChart{ID: "models", Title: "Cost per package, by model and type", Kind: "hbar", Unit: "usd", Axis: "Model and type",
		Top: o.top("models"), Empty: "No package with a known model ended in this range."}
	rows := append([]core.ModelStat(nil), in.Models...)
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Packages != rows[j].Packages {
			return rows[i].Packages > rows[j].Packages
		}
		if rows[i].Model != rows[j].Model {
			return rows[i].Model < rows[j].Model
		}
		return rows[i].Type < rows[j].Type
	})
	mean, median := ovSeries{Name: "mean cost", Color: seriesColors[0]}, ovSeries{Name: "median cost", Color: seriesColors[1]}
	pk, first := ovExtra{Name: "packages"}, ovExtra{Name: "finished on the first session"}
	dur, turns, sample := ovExtra{Name: "mean duration"}, ovExtra{Name: "mean turns"}, ovExtra{Name: "sample"}
	for i, m := range rows {
		if i >= c.Top {
			break
		}
		label := m.Model + ", " + typeLabel(m.Type)
		few := m.Few || m.Packages < fewPackages
		if few {
			label += " (few)"
		}
		c.Labels = append(c.Labels, label)
		c.Links = append(c.Links, o.toggle("model", m.Model, false))
		mean.Data, median.Data = append(mean.Data, m.CostMean), append(median.Data, m.CostMedian)
		pk.Cells = append(pk.Cells, plural(m.Packages, "package"))
		first.Cells = append(first.Cells, fmtPct(m.FirstTime))
		dur.Cells = append(dur.Cells, fmtWait(m.DurationMean))
		turns.Cells = append(turns.Cells, strconv.FormatFloat(m.TurnsMean, 'f', 1, 64)+" turns")
		s := "enough"
		if few {
			s = fmt.Sprintf("few: under %d packages, read with care", fewPackages)
		}
		sample.Cells = append(sample.Cells, s)
	}
	c.Series = []ovSeries{mean, median}
	c.Extra = []ovExtra{pk, first, dur, turns, sample}
	var notes []string
	if n := len(rows) - c.Top; n > 0 {
		notes = append(notes, fmt.Sprintf("%s with fewer packages are not shown; choose a larger top to see them.", plural(n, "more row")))
	}
	if u := in.ContextUnknown; u > 0 {
		notes = append(notes, upFirst(typeUnknown(u))+".")
	}
	c.Note = strings.Join(notes, " ")
	return c
}

// contextChart is the context each of the most expensive packages carried per turn.
func (o *ovReq) contextChart(in core.Insights) *ovChart {
	c := &ovChart{ID: "context", Title: "Context per turn, the most expensive packages", Kind: "hbar", Unit: "tokens", Axis: "Package",
		Top: o.top("context"), Empty: "No package of this range has its turns recorded."}
	rows := append([]core.ContextRow(nil), in.Context...)
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Cost > rows[j].Cost })
	per := ovSeries{Name: "context per turn", Color: accentColor}
	turns, cost := ovExtra{Name: "turns"}, ovExtra{Name: "cost"}
	model, typ := ovExtra{Name: "model"}, ovExtra{Name: "type"}
	c.Open = []string{}
	for i, r := range rows {
		if i >= c.Top {
			break
		}
		c.Labels = append(c.Labels, string(r.Pkg)+" of "+r.Run)
		c.Links = append(c.Links, o.toggle("pkg", string(r.Pkg), false))
		c.Open = append(c.Open, "/runs/"+url.PathEscape(r.Run)+"/"+url.PathEscape(string(r.Pkg)))
		per.Data = append(per.Data, float64(r.PerTurn))
		turns.Cells = append(turns.Cells, plural(r.Turns, "turn"))
		cost.Cells = append(cost.Cells, fmtUSD(r.Cost))
		m := r.Model
		if m == "" {
			m = "unknown"
		}
		model.Cells, typ.Cells = append(model.Cells, m), append(typ.Cells, typeLabel(r.Type))
	}
	c.Series = []ovSeries{per}
	c.Extra = []ovExtra{turns, cost, model, typ}
	if len(rows) > 0 {
		c.Note = fmt.Sprintf("Median %s per turn and %s per package, over %s; context is cache read plus input, divided by turns.",
			fmtUnit("tokens", float64(in.ContextMedian)), plural(in.TurnsMedian, "turn"), plural(len(rows), "package"))
	}
	if u := in.ContextUnknown; u > 0 {
		c.Note = strings.TrimSpace(c.Note + " " + upFirst(turnsUnknown(u)) + ".")
	}
	return c
}

func upFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// turnsUnknown says in words how many packages of older history have no turns.
func turnsUnknown(n int) string {
	if n == 1 {
		return "1 package is unknown: older history has no turns for it, so it is left out"
	}
	return fmtInt(int64(n)) + " packages are unknown: older history has no turns for them, so they are left out"
}

// typeUnknown says in words how many packages of older history have no turns, type or model to judge by.
func typeUnknown(n int) string {
	if n == 1 {
		return "1 package is unknown: older history has no turns or type for it, so it is left out"
	}
	return fmtInt(int64(n)) + " packages are unknown: older history has no turns or type for them, so they are left out"
}

// contextCards are the cards of the median context per turn and the median turns; prev gives their change.
func contextCards(in core.Insights, prev *core.Insights, diff bool) []ovCard {
	ctx := ovCard{ID: "context-per-turn", Label: "Context per turn, median", Value: "no turns yet",
		Note: "No package of this range has its turns recorded."}
	tn := ovCard{ID: "turns", Label: "Turns per package, median", Value: "no turns yet",
		Note: "No package of this range has its turns recorded."}
	known := len(in.Context) > 0
	if known {
		ctx.Value = fmtUnit("tokens", float64(in.ContextMedian))
		ctx.Note = "cache read plus input, divided by turns, over " + plural(len(in.Context), "package")
		tn.Value = plural(in.TurnsMedian, "turn")
		tn.Note = "the median of " + plural(len(in.Context), "package")
	}
	if u := in.ContextUnknown; u > 0 {
		ctx.Note += "; " + turnsUnknown(u)
		tn.Note += "; " + turnsUnknown(u)
	}
	if !diff || !known {
		return []ovCard{ctx, tn}
	}
	switch {
	case prev == nil:
		ctx.Delta, tn.Delta = "the period before cannot be read", "the period before cannot be read"
	case len(prev.Context) == 0:
		ctx.Delta, tn.Delta = "no turns recorded in the period before", "no turns recorded in the period before"
	default:
		ctx.Delta, ctx.Trend = relDelta(float64(in.ContextMedian), float64(prev.ContextMedian))
		tn.Delta, tn.Trend = relDelta(float64(in.TurnsMedian), float64(prev.TurnsMedian))
	}
	return []ovCard{ctx, tn}
}

// ---- the runs table

func (o *ovReq) runsTable(rows []core.RunSummary, totals core.Totals) ovRuns {
	total := totals.Rows
	t := ovRuns{}
	for _, h := range []struct{ label, key string }{
		{"Run", ""}, {"Project", ""}, {"Status", ""}, {"Started", "start"}, {"Duration", "duration"},
		{"Packages", "packages"}, {"Cost", "cost"},
	} {
		l := ovLink{Label: h.label}
		if h.key != "" {
			next := "-" + h.key
			if o.sort == "-"+h.key {
				next = h.key
			}
			l.Link = o.link("sort", next, "page", "")
			if strings.TrimPrefix(o.sort, "-") == h.key {
				l.Here = true
				if strings.HasPrefix(o.sort, "-") {
					l.Label += " ↓"
				} else {
					l.Label += " ↑"
				}
			}
		}
		t.Head = append(t.Head, l)
	}
	for _, r := range rows {
		link := runLink(r.ID)
		row := ovRun{ID: r.ID, Link: link, Name: Heading{Title: runTitle(r), Sub: r.ID, URL: link}, Project: r.Project, ProjectLink: o.toggle("project", r.Project, false),
			Color: o.color(r.Project), Status: r.Status, Badge: badgeOf(r.Status),
			Started: agoAt(r.Started, o.now, o.loc), Packages: fmt.Sprintf("%d of %d done", r.Done, r.Packages), Cost: fmtUSD(r.Usage.CostUSD)}
		end := r.Ended
		if end.IsZero() {
			end = o.now
		}
		if !r.Started.IsZero() {
			row.Duration = fmtSecs(end.Sub(r.Started).Seconds())
		}
		t.Rows = append(t.Rows, row)
	}
	t.Pager = o.tablePage("", runsPageSize, total)
	if total == 0 {
		t.Empty = "No run started in this range with this filter."
	} else {
		t.Total = ovRunsTotal(len(rows), totals)
	}
	return t
}

func badgeOf(status string) string {
	switch status {
	case core.RunFinished:
		return "badge-done"
	case core.RunRunning, core.RunDraining:
		return "badge-running"
	case core.RunWaiting:
		return "badge-waiting"
	case core.RunCancelled:
		return "badge-muted"
	}
	return "badge-failed"
}

// ---- turn budgets and inlined reads (v2.20 SPEC B3, U1)

// budgetQuery is the store's query of the turn budgets and inlined reads; a query without it (a fake) leaves the
// chart, card and table out.
type budgetQuery interface {
	Budgets(f core.RunFilter) (store.Budgets, error)
}

// budgetsOf asks q for the budgets of the filter's range; false when it cannot tell.
func budgetsOf(q core.Query, f core.RunFilter) (store.Budgets, bool) {
	bq, ok := q.(budgetQuery)
	if !ok {
		return store.Budgets{}, false
	}
	b, err := bq.Budgets(f)
	if err != nil {
		return store.Budgets{}, false
	}
	return b, true
}

// budgetChart is "Turns against budget": the packages of the range most over their turn budget, their turns and
// their budget side by side.
func (o *ovReq) budgetChart(b store.Budgets) *ovChart {
	c := &ovChart{ID: "budget", Title: "Turns against budget", Kind: "hbar", Unit: "count", Axis: "Package",
		Empty: "No package of this range went past its turn budget."}
	turns, budget := ovSeries{Name: "turns", Color: accentColor}, ovSeries{Name: "budget", Color: mutedColor}
	over, wrapped := ovExtra{Name: "over by"}, ovExtra{Name: "wrapped up"}
	c.Open = []string{}
	for _, r := range b.Over {
		c.Labels = append(c.Labels, string(r.Pkg)+" of "+r.Run)
		c.Links = append(c.Links, o.toggle("pkg", string(r.Pkg), false))
		c.Open = append(c.Open, "/runs/"+url.PathEscape(r.Run)+"/"+url.PathEscape(string(r.Pkg)))
		turns.Data = append(turns.Data, float64(r.Turns))
		budget.Data = append(budget.Data, float64(r.Budget))
		over.Cells = append(over.Cells, fmtPct(float64(r.Turns-r.Budget)/float64(r.Budget)))
		w := "no"
		if r.WrappedUp {
			w = "yes"
		}
		wrapped.Cells = append(wrapped.Cells, w)
	}
	c.Series = []ovSeries{turns, budget}
	c.Extra = []ovExtra{over, wrapped}
	if len(b.Over) > 0 {
		c.Note = fmt.Sprintf("The %s most over their turn budget, of %s with a budget.",
			plural(len(b.Over), "package"), plural(b.Budgeted, "package"))
	}
	return c
}

// budgetCard is "Packages over budget": how many packages of the range went past their turn budget, and their
// share of those with a budget.
func budgetCard(b store.Budgets) ovCard {
	c := ovCard{ID: "over-budget", Label: "Packages over budget", Value: "no budget yet",
		Note: "No package of this range has a turn budget."}
	if b.Budgeted > 0 {
		c.Value = plural(b.OverCount, "package")
		c.Note = fmtPct(float64(b.OverCount)/float64(b.Budgeted)) + " of the " + plural(b.Budgeted, "package") +
			" with a turn budget"
	}
	return c
}

// inlinedChart is "Inlined and never used": per project, the files of the briefs most often inlined and never
// used, how many times inlined and how many unused. With more than one project the file names its project.
func (o *ovReq) inlinedChart(b store.Budgets) *ovChart {
	c := &ovChart{ID: "inlined", Title: "Inlined and never used", Kind: "hbar", Unit: "count", Axis: "File",
		Empty: "No inlined file of this range went unused."}
	projects := map[string]bool{}
	for _, r := range b.Inlined {
		projects[r.Project] = true
	}
	inlined, unused := ovSeries{Name: "times inlined", Color: mutedColor}, ovSeries{Name: "times unused", Color: accentColor}
	for _, r := range b.Inlined {
		label, link := r.File, ""
		if len(projects) > 1 {
			label, link = r.Project+": "+r.File, o.toggle("project", r.Project, false)
		}
		c.Labels = append(c.Labels, label)
		c.Links = append(c.Links, link)
		inlined.Data = append(inlined.Data, float64(r.Inlined))
		unused.Data = append(unused.Data, float64(r.Unused))
	}
	c.Series = []ovSeries{inlined, unused}
	if len(b.Inlined) > 0 {
		c.Note = "Files put in a brief whole that the package's sessions never referred to; name a line range or drop them from the Reads line."
	}
	return c
}

// wide gives the Overview the full width of the window (body data-wide).
func (p *OverviewPage) wide() bool { return true }
