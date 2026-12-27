package web

import (
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/filterq"
)

// comparePickerRuns is how many recent runs each picker of the compare page offers.
const comparePickerRuns = 50

// CompareSide is one run of the comparison with the totals of v1.6 SPEC §7.
type CompareSide struct {
	ID         string  `json:"id"`
	Link       string  `json:"link"`
	Title      string  `json:"title,omitempty"` // the run's title; empty when only the id names it (v2.28)
	Project    string  `json:"project"`
	Prefix     string  `json:"prefix"`
	Feature    string  `json:"feature"`
	Kind       string  `json:"kind"`
	Status     string  `json:"status"`
	Started    string  `json:"started"`
	Ended      string  `json:"ended,omitempty"`
	Live       bool    `json:"live"`
	WallMS     int64   `json:"wall_ms"`    // from its start to its end, or to now while it runs
	SessionMS  int64   `json:"session_ms"` // the sessions of its packages and integrations, summed
	CostUSD    float64 `json:"cost_usd"`
	Tokens     int64   `json:"tokens"`
	CacheShare float64 `json:"cache_share"` // cache read / (input + cache read + cache write), 0 to 1
	Packages   int     `json:"packages"`
	Done       int     `json:"done"`     // done, or merged for a land's pull request
	NotDone    int     `json:"not_done"` // every other package
	Resumes    int     `json:"resumes"`
	PeakBytes  int64   `json:"peak_bytes"` // the highest memory peak of a package; 0: not measured
	// Repo and Plan say which plan the run is of (Plan is the plan folder; empty for a land); PlanTitle is
	// the plan's title from the run's run.json, or the folder when it has none.
	Repo      string `json:"repo"`
	Plan      string `json:"plan"`
	PlanTitle string `json:"plan_title"`

	pkgs    []ComparePkgSide
	started time.Time
}

// ComparePkgSide is one package of one side.
type ComparePkgSide struct {
	Link       string  `json:"link"`
	Model      string  `json:"model"`
	Effort     string  `json:"effort"`
	Duration   string  `json:"duration"`
	DurationMS int64   `json:"duration_ms"`
	CostUSD    float64 `json:"cost_usd"`
	Result     string  `json:"result"`  // the package's status
	Title      string  `json:"title"`   // the package's title in its plan; "" when the run does not keep it
	Started    bool    `json:"started"` // a session of it ever started

	id string
}

// ComparePkg is a package id with its row in each run: both when it is matched, one when it is only in one.
type ComparePkg struct {
	ID string          `json:"id"`
	A  *ComparePkgSide `json:"a"`
	B  *ComparePkgSide `json:"b"`
	// The differences b minus a, for a matched package; written with their unit.
	DurationDiffMS int64   `json:"duration_diff_ms"`
	CostDiffUSD    float64 `json:"cost_diff_usd"`
	DurationDiff   string  `json:"duration_diff"`
	CostDiff       string  `json:"cost_diff"`
	// The per cents of the differences against a ("" when a is 0 or they are equal), and whether b is
	// "better" or "worse" (less time and less cost are better; "" when equal).
	DurationPct  string `json:"duration_pct"`
	CostPct      string `json:"cost_pct"`
	DurationMark string `json:"duration_mark"`
	CostMark     string `json:"cost_mark"`
}

// CompareTotal is one total of both runs side by side, each written with its unit.
type CompareTotal struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	A     string `json:"a"`
	B     string `json:"b"`
	Diff  string `json:"diff"` // b against a
	// Pct is the difference in per cent of a, where it means something; Mark is "better" or "worse" on the
	// rows where less is better (cost, time, not done), "" elsewhere and when equal.
	Pct  string `json:"pct,omitempty"`
	Mark string `json:"mark,omitempty"`
	// ATitle and BTitle give the exact figure of a shortened one (29.4M tokens).
	ATitle string `json:"a_title,omitempty"`
	BTitle string `json:"b_title,omitempty"`
}

// CompareOption is one run a picker offers.
type CompareOption struct {
	ID    string
	Label string
}

// ComparePage is the data of /compare.
type ComparePage struct {
	A, B     *CompareSide
	Q        string
	Problems []filterq.Problem
	Options  []CompareOption
	NoRuns   string // the sentence when the filter keeps no run
	Message  string // what to do next, or why there is no table
	Same     bool   // a and b are the same run
	Totals   []CompareTotal
	Matched  []ComparePkg
	OnlyA    []ComparePkg
	OnlyB    []ComparePkg
	// DifferentPlans is the sentence above the package table when the runs are of different plans; the
	// package tables then show each package's title (Titles).
	DifferentPlans string
	Titles         bool
	// Noun and Nouns are what the rows are: "package", or "pull request" when both runs are lands.
	Noun, Nouns string
}

func (p *ComparePage) head() (string, string, bool) {
	live := (p.A != nil && p.A.Live) || (p.B != nil && p.B.Live)
	switch {
	case p.A != nil && p.B != nil && !p.Same:
		return "Compare " + p.A.ID + " with " + p.B.ID, "", live
	}
	return "Compare runs", "", live
}

// CompareJSON is the answer of /api/compare.
type CompareJSON struct {
	A        *CompareSide      `json:"a"`
	B        *CompareSide      `json:"b"`
	Same     bool              `json:"same"`
	Message  string            `json:"message,omitempty"`
	Q        string            `json:"q"`
	Problems []filterq.Problem `json:"problems"`
	Totals   []CompareTotal    `json:"totals"`
	Packages []ComparePkg      `json:"packages"`
}

// comparePage answers GET /compare: two runs side by side (parameters a, b and q), server-rendered, the
// pickers a form.
func (s *Server) comparePage(w http.ResponseWriter, r *http.Request) {
	p, err := s.compareData(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	t, err := s.pageTemplate(compareFuncs, "templates/compare.html")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pd := pageData{API: "/api/compare", D: p}
	s.frame(&pd)
	if r.URL.RawQuery != "" {
		pd.API += "?" + r.URL.RawQuery
	}
	pd.Title, pd.Nav, pd.Live = p.head()
	var b strings.Builder
	if err := t.Execute(&b, pd); err != nil {
		http.Error(w, "web: render compare: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}

// compareAPI answers GET /api/compare: {"a": {...}, "b": {...}, "packages": [...]}, with the totals side by
// side. A run not chosen is null.
func (s *Server) compareAPI(w http.ResponseWriter, r *http.Request) {
	p, err := s.compareData(r)
	if err != nil {
		failJSON(w, err)
		return
	}
	j := CompareJSON{A: p.A, B: p.B, Same: p.Same, Message: p.Message, Q: p.Q, Problems: p.Problems, Totals: p.Totals,
		Packages: []ComparePkg{}}
	if j.Problems == nil {
		j.Problems = []filterq.Problem{}
	}
	if j.Totals == nil {
		j.Totals = []CompareTotal{}
	}
	j.Packages = append(append(append(j.Packages, p.Matched...), p.OnlyA...), p.OnlyB...)
	writeJSON(w, http.StatusOK, j)
}

// comparePicker is one picker of the page; compareOnly is the packages only one run has.
type comparePicker struct {
	Name, Label, Chosen string
	Options             []CompareOption
}

type compareOnly struct {
	Run         *CompareSide
	Pkgs        []ComparePkg
	Titles      bool
	Noun, Nouns string
}

var compareFuncs = template.FuncMap{
	"pickerOf": func(name, label string, side *CompareSide, opts []CompareOption) comparePicker {
		p := comparePicker{Name: name, Label: label, Options: opts}
		if side != nil {
			p.Chosen = side.ID
		}
		return p
	},
	"onlyOf": func(p *ComparePage, side *CompareSide, pkgs []ComparePkg) compareOnly {
		return compareOnly{Run: side, Pkgs: pkgs, Titles: p.Titles, Noun: p.Noun, Nouns: p.Nouns}
	},
	"diffOf":  func(diff, pct, mark string) CompareTotal { return CompareTotal{Diff: diff, Pct: pct, Mark: mark} },
	"cellsOf": func(side *ComparePkgSide, titles bool) compareCells { return compareCells{S: side, Titles: titles} },
}

// compareCells is one side's cells of a package row, with or without the title column.
type compareCells struct {
	S      *ComparePkgSide
	Titles bool
}

func (s *Server) compareData(r *http.Request) (*ComparePage, error) {
	if err := r.ParseForm(); err != nil {
		return nil, badRequest{"The address of this page cannot be read: " + err.Error() + "."}
	}
	v := r.Form
	aID, bID := strings.TrimSpace(v.Get("a")), strings.TrimSpace(v.Get("b"))
	p := &ComparePage{Q: strings.TrimSpace(v.Get("q"))}
	var err error
	if aID != "" {
		if p.A, err = s.compareSide(aID); err != nil {
			return nil, err
		}
	}
	if bID != "" {
		if p.B, err = s.compareSide(bID); err != nil {
			return nil, err
		}
	}
	if err := s.compareOptions(p); err != nil {
		return nil, err
	}
	switch {
	case p.A == nil && p.B == nil:
		p.Message = "Choose two runs to compare: the first one in the left list, the other one in the right list."
	case p.A == nil:
		p.Message = "Choose the first run to compare " + p.B.ID + " with."
	case p.B == nil:
		p.Message = "Choose a second run to compare " + p.A.ID + " with."
	case p.A.ID == p.B.ID:
		p.Same = true
		p.Message = "Run " + p.A.ID + " is chosen on both sides. Choose another run for one side to see the differences."
	default:
		// The older run first, so that every difference reads as the change over time.
		if p.B.started.Before(p.A.started) || (p.B.started.Equal(p.A.started) && p.B.ID < p.A.ID) {
			p.A, p.B = p.B, p.A
		}
		p.Noun, p.Nouns = "package", "packages"
		if p.A.Kind == core.RunKindLand && p.B.Kind == core.RunKindLand {
			p.Noun, p.Nouns = "pull request", "pull requests"
		}
		if p.A.Repo != p.B.Repo || p.A.Plan != p.B.Plan {
			p.Titles = true
			p.DifferentPlans = fmt.Sprintf("These runs are of different plans, %q and %q: their %s match by id only, "+
				"and the work behind the same id differs; each %s's title is shown.", p.A.PlanTitle, p.B.PlanTitle, p.Nouns, p.Noun)
		}
		p.Totals = compareTotals(p.A, p.B, p.Noun, p.Nouns)
		p.Matched, p.OnlyA, p.OnlyB = comparePackages(p.A, p.B)
	}
	return p, nil
}

// planOfRun is the plan kept in a run's run.json, or nil.
func planOfRun(dir string) *core.Plan {
	b, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if err != nil {
		return nil
	}
	var rf struct {
		Plan *core.Plan `json:"plan"`
	}
	if json.Unmarshal(b, &rf) != nil {
		return nil
	}
	return rf.Plan
}

// compareOptions fills the pickers: the recent runs the filter keeps, newest first, and the chosen runs even
// when the filter leaves them out.
func (s *Server) compareOptions(p *ComparePage) error {
	f, probs := parseFilter(p.Q)
	p.Problems = probs
	rows, _, err := s.st.Query().RunsPage(f, "-start", 1, comparePickerRuns)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, side := range []*CompareSide{p.A, p.B} {
		if side != nil && !seen[side.ID] {
			seen[side.ID] = true
			p.Options = append(p.Options, CompareOption{ID: side.ID, Label: sideLabel(side.Title, side.ID, side.Project, side.Status, side.Started)})
		}
	}
	kept := 0
	for _, r := range rows {
		if seen[r.ID] {
			kept++
			continue
		}
		seen[r.ID] = true
		kept++
		p.Options = append(p.Options, CompareOption{ID: r.ID, Label: sideLabel(runTitle(r), r.ID, r.Project, r.Status, fmtTime(r.Started))})
	}
	if kept == 0 {
		if p.Q != "" {
			p.NoRuns = "No run matches this filter. Change the filter or clear it to see every recent run."
		} else {
			p.NoRuns = "There is no run yet. Runs show up here once wavego has run a plan."
		}
	}
	return nil
}

// sideLabel is a run in a picker: its title first, as that is what the owner knows it by, and its id.
func sideLabel(title, id, project, status, started string) string {
	parts := []string{id}
	if title != "" && title != id {
		parts = []string{title, id}
	}
	if project != "" {
		parts = append(parts, project)
	}
	if status != "" {
		parts = append(parts, status)
	}
	if started != "" {
		parts = append(parts, "started "+started)
	}
	return strings.Join(parts, " · ")
}

// compareSide reads one run's totals and packages; an unknown run is a 404 with a sentence.
func (s *Server) compareSide(id string) (*CompareSide, error) {
	run, st, evs, err := s.openRun(id)
	if err != nil {
		return nil, errNotFound("There is no run " + strconv.Quote(id) + ". Choose a run from the list on the compare page.")
	}
	titles := map[core.PackageID]string{}
	plan := planOfRun(run.Dir())
	if plan != nil {
		for _, pk := range plan.Packages {
			titles[pk.ID] = pk.Title
		}
	}
	sum := s.summary(st)
	kind := st.Kind
	if kind == "" {
		kind = core.RunKind(st.Prefix)
	}
	c := &CompareSide{ID: st.ID, Link: "/runs/" + url.PathEscape(st.ID), Project: st.Project, Prefix: st.Prefix,
		Feature: st.Feature, Kind: kind, Status: st.Status, Resumes: st.Outcome.Resumes, Repo: st.Repo, Plan: st.Plan}
	if t := runTitle(sum); t != st.ID {
		c.Title = t
	}
	c.PlanTitle = st.Plan
	if plan != nil && plan.Title != "" {
		c.PlanTitle = plan.Title
	}
	if c.PlanTitle == "" {
		c.PlanTitle = "the land of " + filepath.Base(st.Repo)
	}
	started, ended := sum.Started, sum.Ended
	if started.IsZero() && len(evs) > 0 {
		started = evs[0].Time
	}
	if ended.IsZero() && finalStatus(st.Status) && len(evs) > 0 {
		ended = evs[len(evs)-1].Time
	}
	c.Live = active(st.Status)
	c.started = started
	c.Started, c.Ended = fmtTime(started), fmtTime(ended)
	if !started.IsZero() {
		end := ended
		if end.IsZero() {
			end = s.clk.Now()
		}
		if end.After(started) {
			c.WallMS = end.Sub(started).Milliseconds()
		}
	}
	u := st.Usage()
	c.CostUSD, c.Tokens = u.CostUSD, u.Total()
	if d := u.Input + u.CacheRead + u.CacheWrite; d > 0 {
		c.CacheShare = float64(u.CacheRead) / float64(d)
	}
	for _, b := range st.Batches {
		for _, ps := range b.Packages {
			row := s.pkgRow(ps)
			c.SessionMS += row.DurationMS
			c.Packages++
			if ps.Status == core.PkgDone || ps.Status == core.PkgMerged {
				c.Done++
			} else {
				c.NotDone++
			}
			if row.Peak > c.PeakBytes {
				c.PeakBytes = row.Peak
			}
			c.pkgs = append(c.pkgs, ComparePkgSide{id: row.ID, Link: c.Link + "/" + url.PathEscape(row.ID), Model: row.Model,
				Effort: row.Effort, Duration: fmtMS(row.DurationMS), DurationMS: row.DurationMS, CostUSD: row.CostUSD,
				Result: row.Status, Title: titles[ps.ID],
				Started: !ps.StartedAt.IsZero() || ps.Session.Duration > 0 || row.Tokens > 0})
		}
		if b.Integration != nil {
			c.SessionMS += b.Integration.Total(s.clk.Now()).Milliseconds()
		}
		for _, j := range b.Joins {
			c.SessionMS += j.Session.Total(s.clk.Now()).Milliseconds()
		}
	}
	return c, nil
}

// fmtMS writes milliseconds as a duration with its unit.
func fmtMS(ms int64) string {
	if ms <= 0 {
		return "0 s"
	}
	return fmtSecs(float64(ms) / 1000)
}

// The differences, b against a, each with its unit; "no difference" when they are equal.
const noDiff = "no difference"

func diffMS(a, b int64) string {
	d := b - a
	switch {
	case d == 0:
		return noDiff
	case d > 0:
		return "+" + fmtMS(d)
	}
	return "-" + fmtMS(-d)
}

func diffUSD(a, b float64) string {
	d := b - a
	if d > -0.005 && d < 0.005 {
		return noDiff
	}
	if d > 0 {
		return "+" + fmtUSD(d)
	}
	return "-" + fmtUSD(-d)
}

func diffCount(a, b int64, one, many string) string {
	d := b - a
	if d == 0 {
		return noDiff
	}
	sign := "+"
	if d < 0 {
		sign, d = "-", -d
	}
	return sign + countOf(d, one, many)
}

func countOf(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmtInt(n) + " " + many
}

func diffShare(a, b float64) string {
	d := (b - a) * 100
	if d > -0.05 && d < 0.05 {
		return noDiff
	}
	return fmt.Sprintf("%+.1f percentage points", d)
}

func diffPeak(a, b int64) string {
	switch {
	case a <= 0 || b <= 0:
		return "not measured on both sides"
	case a == b:
		return noDiff
	case b > a:
		return "+" + ovBytes(float64(b-a))
	}
	return "-" + ovBytes(float64(a-b))
}

func compareTotals(a, b *CompareSide, noun, nouns string) []CompareTotal {
	status := noDiff
	if a.Status != b.Status {
		status = "different"
	}
	pk := func(n int) string { return countOf(int64(n), noun, nouns) }
	done, notDone := "Packages done", "Packages not done"
	if noun == "pull request" {
		done, notDone = "Pull requests merged", "Pull requests not merged"
	}
	tokens := CompareTotal{Key: "tokens", Label: "Tokens", A: shortCount(a.Tokens, "token", "tokens"), B: shortCount(b.Tokens, "token", "tokens"),
		Diff: diffTokens(a.Tokens, b.Tokens), Pct: pctOf(float64(a.Tokens), float64(b.Tokens))}
	if tokens.A != countOf(a.Tokens, "token", "tokens") {
		tokens.ATitle = countOf(a.Tokens, "token", "tokens")
	}
	if tokens.B != countOf(b.Tokens, "token", "tokens") {
		tokens.BTitle = countOf(b.Tokens, "token", "tokens")
	}
	lessIsBetter := func(t CompareTotal, av, bv float64) CompareTotal {
		t.Pct, t.Mark = pctOf(av, bv), markOf(av, bv)
		return t
	}
	return []CompareTotal{
		{Key: "status", Label: "Status", A: a.Status, B: b.Status, Diff: status},
		lessIsBetter(CompareTotal{Key: "wall", Label: "Wall time", A: fmtMS(a.WallMS), B: fmtMS(b.WallMS), Diff: diffMS(a.WallMS, b.WallMS)},
			float64(a.WallMS), float64(b.WallMS)),
		lessIsBetter(CompareTotal{Key: "session", Label: "Session time", A: fmtMS(a.SessionMS), B: fmtMS(b.SessionMS),
			Diff: diffMS(a.SessionMS, b.SessionMS)}, float64(a.SessionMS), float64(b.SessionMS)),
		lessIsBetter(CompareTotal{Key: "cost", Label: "Cost", A: fmtUSD(a.CostUSD), B: fmtUSD(b.CostUSD), Diff: diffUSD(a.CostUSD, b.CostUSD)},
			cents(a.CostUSD), cents(b.CostUSD)),
		tokens,
		{Key: "cache_share", Label: "Cache share", A: fmtPct(a.CacheShare), B: fmtPct(b.CacheShare), Diff: diffShare(a.CacheShare, b.CacheShare)},
		{Key: "done", Label: done, A: pk(a.Done), B: pk(b.Done), Diff: diffCount(int64(a.Done), int64(b.Done), noun, nouns)},
		lessIsBetter(CompareTotal{Key: "not_done", Label: notDone, A: pk(a.NotDone), B: pk(b.NotDone),
			Diff: diffCount(int64(a.NotDone), int64(b.NotDone), noun, nouns)}, float64(a.NotDone), float64(b.NotDone)),
		{Key: "resumes", Label: "Resumes", A: countOf(int64(a.Resumes), "resume", "resumes"), B: countOf(int64(b.Resumes), "resume", "resumes"),
			Diff: diffCount(int64(a.Resumes), int64(b.Resumes), "resume", "resumes")},
		{Key: "peak", Label: "Highest memory peak", A: fmtPeak(a.PeakBytes), B: fmtPeak(b.PeakBytes), Diff: diffPeak(a.PeakBytes, b.PeakBytes)},
	}
}

// cents rounds dollars to whole cents, so that a difference under a cent counts as none.
func cents(usd float64) float64 { return math.Round(usd * 100) }

// pctOf is b against a in per cent of a, "+12.5%" or "-40.0%"; "" when a is 0 or they are equal.
func pctOf(a, b float64) string {
	if a == 0 || a == b {
		return ""
	}
	return fmt.Sprintf("%+.1f%%", (b-a)/a*100)
}

// markOf is "better" when b is less than a, "worse" when more, "" when equal: for what is better smaller.
func markOf(a, b float64) string {
	switch {
	case b < a:
		return "better"
	case b > a:
		return "worse"
	}
	return ""
}

// shortCount is a count with its noun, shortened when large: "29.4M tokens".
func shortCount(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return shortInt(n) + " " + many
}

// diffTokens is the difference of two token counts, shortened like the counts.
func diffTokens(a, b int64) string {
	d := b - a
	switch {
	case d == 0:
		return noDiff
	case d > 0:
		return "+" + shortCount(d, "token", "tokens")
	}
	return "-" + shortCount(-d, "token", "tokens")
}

// comparePackages matches the packages of a and b by id, in a's order; the rest are listed under their run.
func comparePackages(a, b *CompareSide) (matched, onlyA, onlyB []ComparePkg) {
	inB := map[string]int{}
	for i, p := range b.pkgs {
		inB[p.id] = i
	}
	inA := map[string]bool{}
	for i := range a.pkgs {
		pa := a.pkgs[i]
		inA[pa.id] = true
		j, ok := inB[pa.id]
		if !ok {
			onlyA = append(onlyA, ComparePkg{ID: pa.id, A: &pa})
			continue
		}
		pb := b.pkgs[j]
		matched = append(matched, ComparePkg{ID: pa.id, A: &pa, B: &pb,
			DurationDiffMS: pb.DurationMS - pa.DurationMS, CostDiffUSD: pb.CostUSD - pa.CostUSD,
			DurationDiff: diffMS(pa.DurationMS, pb.DurationMS), CostDiff: diffUSD(pa.CostUSD, pb.CostUSD),
			DurationPct: pctOf(float64(pa.DurationMS), float64(pb.DurationMS)), CostPct: pctOf(cents(pa.CostUSD), cents(pb.CostUSD)),
			DurationMark: markOf(float64(pa.DurationMS), float64(pb.DurationMS)), CostMark: markOf(cents(pa.CostUSD), cents(pb.CostUSD))})
	}
	for i := range b.pkgs {
		if pb := b.pkgs[i]; !inA[pb.id] {
			onlyB = append(onlyB, ComparePkg{ID: pb.id, B: &pb})
		}
	}
	return matched, onlyA, onlyB
}
