package report

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// SummaryLimit is the size a summary aims to stay under for a run of a dozen packages (v1.6 SPEC §8).
const SummaryLimit = 6000

// Summary is the short run report (v1.6 SPEC §8), the text of wave_report without pkg and of
// `wavego report --summary`: status, outcome, a compact package table, the totals, the warnings, the
// questions for a person the reports ask, what is left to do, and last the one line listing the reports that
// can be asked for. Long texts are cut so a run of a dozen packages stays under SummaryLimit characters.
func Summary(v *View, now time.Time) string {
	var b strings.Builder
	s := v.State
	fmt.Fprintf(&b, "# Run summary: %s\n\n", v.ID)
	fmt.Fprintf(&b, "- Status: **%s**\n", StatusLine(s))
	fmt.Fprintf(&b, "- Project: %s (%s)\n", s.Project, s.Repo)
	switch {
	case v.IsTest():
		for _, l := range v.TestHeader() {
			fmt.Fprintf(&b, "- %s\n", l)
		}
	case v.IsLand():
		fmt.Fprintf(&b, "- Land of %s\n", prCount(len(v.LandRows())))
	default:
		fmt.Fprintf(&b, "- Plan: %s, feature branch %s\n", s.Plan, s.Feature)
	}
	if v.Active() {
		fmt.Fprintf(&b, "- Started: %s, running for %s\n", stamp(v.Started), Dur(v.Took(now)))
	} else {
		fmt.Fprintf(&b, "- Started: %s, ended %s, took %s\n", stamp(v.Started), stamp(v.Ended), Dur(v.Took(now)))
	}

	if waiting := append(v.WaitingOnYou(), v.OpenQuestions()...); len(waiting) > 0 {
		if n := v.State.Questions; n > 0 && v.Active() {
			fmt.Fprintf(&b, "- %s\n", strings.ToUpper(QuestionsText(n)[:1])+QuestionsText(n)[1:])
			if reason, ok := QuestionsForecast(v.State); ok {
				fmt.Fprintf(&b, "- Forecast: none; %s\n", reason)
			}
		}
		b.WriteString("\n## Waiting on you\n\n")
		writeCapped(&b, waiting, 10, 400, "")
	}

	v.writeTriage(&b, false)
	if v.IsTest() {
		v.writeTestOutcome(&b)
	} else {
		v.writeOutcome(&b)
	}

	if v.IsLand() {
		v.writeLandMarkdown(&b)
	} else if s.Graph != nil {
		v.writeGraphSummary(&b, now)
	} else {
		b.WriteString("\n## Packages\n\n")
		b.WriteString("| Batch | Package | Result | Duration | Cost | Failed at |\n|---|---|---|---|---|---|\n")
		for _, bt := range s.Batches {
			for _, p := range bt.Packages {
				row(&b, fmt.Sprint(bt.N), string(p.ID), p.Status, Dur(pkgTime(p, now)), UsageCost(p.Session.Usage),
					clip(pkgFailedAt(p), 80))
			}
			if v.IsTest() {
				continue // a test run never integrates
			}
			where := ""
			if f, ok := v.IntFail[bt.N]; ok {
				where = clip(failedAt(f.Stage, f.Reason), 80)
			}
			in := core.SessionState{}
			if bt.Integration != nil {
				in = *bt.Integration
			}
			row(&b, fmt.Sprint(bt.N), "integration", v.integrationResult(bt), Dur(in.Duration), UsageCost(in.Usage), where)
		}
	}

	b.WriteString("\n## Totals\n\n")
	models, keys := v.byModel()
	var all core.Usage
	for _, k := range keys {
		all = all.Add(models[k])
	}
	all.CostUSD += v.TriageCost()
	fmt.Fprintf(&b, "- %s; tokens in %s, out %s, cache read %s, cache write %s\n", TotalCost(all.CostUSD, v.PartialCount()),
		Tokens(all.Input), Tokens(all.Output), Tokens(all.CacheRead), Tokens(all.CacheWrite))
	if len(keys) > 1 || v.TriageCost() > 0 {
		var per []string
		for _, k := range keys {
			per = append(per, k+" "+UsageCost(models[k]))
		}
		if c := v.TriageCost(); c > 0 {
			per = append(per, "triage "+Cost(c))
		}
		fmt.Fprintf(&b, "- Per model: %s\n", strings.Join(per, ", "))
	}

	b.WriteString("\n## Warnings\n\n")
	writeCapped(&b, v.Warn, 8, 200, "None.")

	b.WriteString("\n## Questions for a person\n\n")
	writeCapped(&b, v.DefaultQuestions(), 8, 300, "None.")

	if answers := v.OwnerAnswers(); len(answers) > 0 {
		b.WriteString("\n## Owner's answers\n\n")
		writeCapped(&b, answers, 10, 400, "")
	}

	b.WriteString("\n## Left to do\n\n")
	writeCapped(&b, v.LeftToDo(), 10, 300, "Nothing.")

	reports := v.Reports()
	b.WriteString("\n")
	if len(reports) == 0 {
		b.WriteString("Reports: none written yet.\n")
	} else {
		b.WriteString("Reports: " + strings.Join(reports, ", ") + "\n")
	}
	return b.String()
}

// writeCapped writes at most n items as a list, each cut to w characters, saying how many it left out; empty
// writes the sentence none.
func writeCapped(b *strings.Builder, items []string, n, w int, none string) {
	if len(items) == 0 {
		b.WriteString(none + "\n")
		return
	}
	for i, it := range items {
		if i == n {
			fmt.Fprintf(b, "- and %d more in the whole report\n", len(items)-n)
			break
		}
		fmt.Fprintf(b, "- %s\n", clip(it, w))
	}
}

// clip joins the lines of s and cuts it to n characters.
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		s = s[:n-3] + "..."
	}
	return s
}

// Reports lists the reports of the run that exist, in run order: the packages, then after each batch its
// integration as batch-<n>.
func (v *View) Reports() []string {
	var out []string
	for _, bt := range v.State.Batches {
		for _, p := range bt.Packages {
			if exists(v.pkgReportPath(p.ID)) {
				out = append(out, string(p.ID))
			}
		}
		for _, j := range bt.Joins {
			if exists(v.joinReportPath(j.K)) {
				out = append(out, string(core.JoinPkg(j.K)))
			}
		}
		if !v.IsLand() && exists(v.batchReportPath(bt.N)) {
			out = append(out, string(core.IntegrationPkg(bt.N)))
		}
	}
	return out
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// headerRe is a report field line: an upper-case name and a colon, such as "STOP REASON:".
var headerRe = regexp.MustCompile(`^[A-Z][A-Z ]*[A-Z]:`)

// Questions are the questions for a person the package and integration reports ask, each as "<id>: <text>";
// a report that answers none adds nothing.
func (v *View) Questions() []string {
	var out []string
	add := func(id string, path string) {
		t, ok := readText(path)
		if !ok {
			return
		}
		if q := reportQuestions(t); q != "" {
			out = append(out, id+": "+q)
		}
	}
	for _, bt := range v.State.Batches {
		for _, p := range bt.Packages {
			add(string(p.ID), v.pkgReportPath(p.ID))
		}
		for _, j := range bt.Joins {
			add(string(core.JoinPkg(j.K)), v.joinReportPath(j.K))
		}
		if !v.IsLand() {
			add(string(core.IntegrationPkg(bt.N)), v.batchReportPath(bt.N))
		}
	}
	return out
}

// DefaultQuestions are the open questions for a person of the package and integration reports (v2.12 SPEC
// Q6), each item with its id in the owner's inbox: "d:<run>:<pkg>:<n> (<pkg>): <item>". An item confirmed or
// overruled (answers.jsonl) is closed and left out. A report whose field gives no item one by one is said
// whole, as Questions says it.
func (v *View) DefaultQuestions() []string {
	closed := v.answered()
	var out []string
	add := func(id core.PackageID, path string) {
		t, ok := readText(path)
		if !ok {
			return
		}
		items := Defaults(t)
		if len(items) == 0 {
			if q := reportQuestions(t); q != "" {
				out = append(out, string(id)+": "+q)
			}
			return
		}
		for i, it := range items {
			qid := fmt.Sprintf("d:%s:%s:%d", v.ID, id, i+1)
			if !closed[qid] {
				out = append(out, qid+" ("+string(id)+"): "+it)
			}
		}
	}
	for _, bt := range v.State.Batches {
		for _, p := range bt.Packages {
			add(p.ID, v.pkgReportPath(p.ID))
		}
		for _, j := range bt.Joins {
			add(core.JoinPkg(j.K), v.joinReportPath(j.K))
		}
		if !v.IsLand() {
			add(core.IntegrationPkg(bt.N), v.batchReportPath(bt.N))
		}
	}
	return out
}

// reportQuestions is the text of a report's "QUESTIONS FOR A PERSON:" field, up to the next field, on one
// line; "" when the field is missing or says none.
func reportQuestions(text string) string {
	const key = "QUESTIONS FOR A PERSON:"
	var parts []string
	in := false
	for _, l := range strings.Split(text, "\n") {
		t := strings.TrimSpace(l)
		if !in {
			if strings.HasPrefix(strings.ToUpper(t), key) {
				in = true
				parts = append(parts, strings.TrimSpace(t[len(key):]))
			}
			continue
		}
		if headerRe.MatchString(t) || strings.HasPrefix(t, "integration:") || strings.HasPrefix(t, "#") {
			break
		}
		parts = append(parts, t)
	}
	q := strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
	switch strings.ToLower(strings.Trim(q, " .-()<>")) {
	case "", "none", "no", "n/a":
		return ""
	}
	return q
}
