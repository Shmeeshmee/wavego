package report

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// FileName is the run report's name in the run folder.
const FileName = "RUN-REPORT.md"

// Markdown builds RUN-REPORT.md (SPEC §5.7): status, the batch and package table, totals per model, every
// package and integration report in order, warnings, and what is left to do with the exact commands.
func (v *View) Markdown(now time.Time) string {
	var b strings.Builder
	s := v.State
	fmt.Fprintf(&b, "# Run report: %s\n\n", v.ID)
	status := statusText(s, s.Reason)
	fmt.Fprintf(&b, "- Status: **%s**\n", status)
	if m, ok := StoppedMerge(s, v.Dir); ok {
		fmt.Fprintf(&b, "- %s\n", m.Text(s.Reason))
	}
	fmt.Fprintf(&b, "- Project: %s (%s)\n", s.Project, s.Repo)
	switch {
	case v.IsTest():
		for _, l := range v.TestHeader() {
			fmt.Fprintf(&b, "- %s\n", l)
		}
	case v.IsLand():
		fmt.Fprintf(&b, "- Land of %s\n", prCount(len(v.LandRows())))
	default:
		fmt.Fprintf(&b, "- Plan: %s, prefix %s, feature branch %s\n", v.planText(), s.Prefix, s.Feature)
	}
	if v.Active() {
		fmt.Fprintf(&b, "- Started: %s, running for %s\n", stamp(v.Started), Dur(v.Took(now)))
	} else {
		fmt.Fprintf(&b, "- Started: %s, ended %s, took %s\n", stamp(v.Started), stamp(v.Ended), Dur(v.Took(now)))
	}
	if v.Push != nil && !v.IsTest() {
		fmt.Fprintf(&b, "- Pushed: %s at %s\n", v.Push.Branch, short(v.Push.Head))
	}
	if v.PR != nil && !v.IsTest() {
		cp := ""
		if v.PR.Copilot != "" {
			cp = ", Copilot review " + v.PR.Copilot
		}
		fmt.Fprintf(&b, "- Pull request: %s (%s into %s%s)\n", v.PR.URL, v.PR.Head, v.PR.Base, cp)
	}
	if d, ok := v.planArchive(); ok && !v.IsTest() {
		fmt.Fprintf(&b, "- Plan archive: %s", d.PlanArchive)
		if d.PlanCommit != "" {
			fmt.Fprintf(&b, " (the plan folder was removed from %s in %s)", s.Feature, short(d.PlanCommit))
		}
		b.WriteString("\n")
	}

	if open := v.OpenQuestions(); len(open) > 0 {
		b.WriteString("\n## Waiting on you\n\n")
		for _, q := range open {
			fmt.Fprintf(&b, "- %s\n", q)
		}
	}

	v.writeTriage(&b, true)
	if v.IsTest() {
		v.writeTestOutcome(&b)
	} else {
		v.writeOutcome(&b)
	}

	if v.IsLand() {
		v.writeLandMarkdown(&b)
	} else {
		v.writePackages(&b, now)
		v.writeContainers(&b, now)
		v.writeShared(&b, now)
		v.writeCarried(&b)
	}

	b.WriteString("\n## Totals per model\n\n")
	b.WriteString("| Model | Tokens in | Tokens out | Cache read | Cache write | Cost |\n|---|---|---|---|---|---|\n")
	models, keys := v.byModel()
	var all core.Usage
	for _, k := range keys {
		u := models[k]
		all = all.Add(u)
		row(&b, k, Tokens(u.Input), Tokens(u.Output), Tokens(u.CacheRead), Tokens(u.CacheWrite), UsageCost(u))
	}
	// The triage session gives only its cost (v2.0 SPEC §4: counted in the run's cost under kind triage).
	if c := v.TriageCost(); c > 0 {
		all.CostUSD += c
		row(&b, "triage", "-", "-", "-", "-", Cost(c))
	}
	row(&b, "**all**", Tokens(all.Input), Tokens(all.Output), Tokens(all.CacheRead), Tokens(all.CacheWrite),
		TotalCost(all.CostUSD, v.PartialCount()))

	b.WriteString("\n## Reports\n")
	for _, bt := range s.Batches {
		for _, p := range bt.Packages {
			switch {
			case v.State.Graph != nil:
				fmt.Fprintf(&b, "\n### %s (%s)\n\n", p.ID, v.graphResult(p))
			case v.IsLand():
				result := p.Status
				if result == core.PkgWaiting {
					result = waitingResult
				}
				fmt.Fprintf(&b, "\n### %s (%s)\n\n", p.ID, result)
			default:
				fmt.Fprintf(&b, "\n### %s (batch %d, %s)\n\n", p.ID, bt.N, p.Status)
			}
			b.WriteString(reportBody(v.pkgReportPath(p.ID)))
		}
		for _, j := range bt.Joins {
			fmt.Fprintf(&b, "\n### Join %d (%s)\n\n", j.K, JoinResult(j, v.Active()))
			b.WriteString(reportBody(v.joinReportPath(j.K)))
		}
		res := v.integrationResult(bt)
		if res == "not started" || v.IsLand() || v.IsTest() {
			continue
		}
		if s.Graph != nil {
			fmt.Fprintf(&b, "\n### Finish (%s)\n\n", res)
		} else {
			fmt.Fprintf(&b, "\n### Integration of batch %d (%s)\n\n", bt.N, res)
		}
		b.WriteString(reportBody(v.batchReportPath(bt.N)))
	}

	if answers := v.OwnerAnswers(); len(answers) > 0 {
		b.WriteString("\n## Owner's answers\n\n")
		for _, a := range answers {
			fmt.Fprintf(&b, "- %s\n", a)
		}
	}

	b.WriteString("\n## Warnings\n\n")
	if len(v.Warn) == 0 {
		b.WriteString("None.\n")
	}
	for _, w := range v.Warn {
		fmt.Fprintf(&b, "- %s\n", w)
	}

	b.WriteString("\n## Left to do\n\n")
	for _, l := range v.LeftToDo() {
		fmt.Fprintf(&b, "- %s\n", l)
	}
	return b.String()
}

// row writes one Markdown table row, each cell made safe (cell).
func row(b *strings.Builder, cells ...string) {
	for i := range cells {
		cells[i] = cell(cells[i])
	}
	b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
}

// writePackages writes the batch and package table of a plan run's report.
func (v *View) writePackages(b *strings.Builder, now time.Time) {
	s := v.State
	if s.Graph != nil {
		v.writeGraphPackages(b, now)
		return
	}
	b.WriteString("\n## Packages\n\n")
	b.WriteString("| Batch | Package | Type | Result | Commit | Model | Effort | Duration | Queue wait | Tokens in | Tokens out | Cache read | Cache write | Cost | Peak memory | Failed at |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, bt := range s.Batches {
		for _, p := range bt.Packages {
			u := p.Session.Usage
			row(b, fmt.Sprint(bt.N), string(p.ID), v.TypeOf(p.ID), p.Status, short(p.Commit), p.Session.Model, p.Session.Effort,
				Dur(pkgTime(p, now)), v.waitText(p.ID), Tokens(u.Input), Tokens(u.Output), Tokens(u.CacheRead), Tokens(u.CacheWrite),
				UsageCost(u), Bytes(p.Session.PeakBytes), pkgFailedAt(p))
		}
		if v.IsTest() {
			continue // a test run never integrates (v2.24 X3)
		}
		where := ""
		if f, ok := v.IntFail[bt.N]; ok {
			where = failedAt(f.Stage, f.Reason)
		}
		in := core.SessionState{}
		if bt.Integration != nil {
			in = *bt.Integration
		}
		row(b, fmt.Sprint(bt.N), "integration", "-", v.integrationResult(bt), short(bt.Head), in.Model, in.Effort, Dur(in.Duration), "-",
			Tokens(in.Usage.Input), Tokens(in.Usage.Output), Tokens(in.Usage.CacheRead), Tokens(in.Usage.CacheWrite),
			UsageCost(in.Usage), Bytes(in.PeakBytes), where)
	}

}

// pkgFailedAt is the Failed at cell of a package: where it failed; nothing for a package in question, which
// has not failed but waits on the owner's answer.
func pkgFailedAt(p core.PkgState) string {
	if p.Status == core.PkgQuestion {
		return ""
	}
	return failedAt(p.Stage, p.Reason)
}

// planText names where the plan came from (v1.9): "stored plan <name>" for a stored plan, else the folder.
func (v *View) planText() string {
	if v.PlanKind == core.PlanStore {
		name := v.PlanName
		if name == "" {
			name = v.State.Plan
		}
		return "stored plan " + name
	}
	return v.State.Plan
}

// writeCarried writes the notes carried between batches (v1.9), under the batch they came from; nothing when
// the run has none.
func (v *View) writeCarried(b *strings.Builder) {
	type batchNotes struct {
		n     int
		notes []string
	}
	var all []batchNotes
	at := map[int]int{}
	seen := map[string]bool{}
	for _, e := range v.Events {
		if e.Type != core.EvBatchFinished {
			continue
		}
		var d core.BatchFinishedData
		if e.Decode(&d) != nil || len(d.Wiring) == 0 {
			continue
		}
		i, ok := at[e.Batch]
		if !ok {
			i = len(all)
			at[e.Batch] = i
			all = append(all, batchNotes{n: e.Batch})
		}
		for _, n := range d.Wiring {
			if !seen[fmt.Sprint(e.Batch)+"\x00"+n] {
				seen[fmt.Sprint(e.Batch)+"\x00"+n] = true
				all[i].notes = append(all[i].notes, n)
			}
		}
	}
	if len(all) == 0 {
		return
	}
	b.WriteString("\n## Notes carried between batches\n")
	for _, bn := range all {
		fmt.Fprintf(b, "\nFrom batch %d:\n\n", bn.n)
		for _, n := range bn.notes {
			fmt.Fprintf(b, "- %s\n", strings.ReplaceAll(n, "\n", " "))
		}
	}
}

// writeOutcome writes the Outcome block (v1.3 G8): resumes in total and per package, failed integrations,
// rate-limit pauses, pressure stops, uncapped sessions, the pull request and whether it is merged, and the
// cost against the budget when the run has one.
func (v *View) writeOutcome(b *strings.Builder) {
	s := v.State
	o := s.Outcome
	b.WriteString("\n## Outcome\n\n")
	resumes := fmt.Sprint(o.Resumes)
	var per []string
	for _, bt := range s.Batches {
		for _, p := range bt.Packages {
			if n := v.Resumes[p.ID]; n > 0 {
				per = append(per, fmt.Sprintf("%s: %d", p.ID, n))
			}
		}
	}
	if len(per) > 0 {
		resumes += " (" + strings.Join(per, ", ") + ")"
	}
	fmt.Fprintf(b, "- Resumes: %s\n", resumes)
	fmt.Fprintf(b, "- Failed integrations: %d\n", o.FailedIntegrations)
	fmt.Fprintf(b, "- Rate-limit pauses: %d\n", o.RateLimitPauses)
	fmt.Fprintf(b, "- Pressure stops: %d\n", o.PressureStops)
	fmt.Fprintf(b, "- Uncapped sessions: %d\n", o.Uncapped)
	switch {
	case o.PRURL == "":
		b.WriteString("- Pull request: none\n")
	case v.PRMerged:
		fmt.Fprintf(b, "- Pull request: %s, merged\n", o.PRURL)
	default:
		fmt.Fprintf(b, "- Pull request: %s, not merged yet\n", o.PRURL)
	}
	if s.Budget > 0 {
		fmt.Fprintf(b, "- Cost: %s\n", costOfCap(s.Usage().CostUSD, s.Budget)+partialOf(v.PartialCount()))
	}
}

// planArchive is the last purge.done that names a plan archive, and whether there is one.
func (v *View) planArchive() (core.PurgeDoneData, bool) {
	for i := len(v.Events) - 1; i >= 0; i-- {
		if v.Events[i].Type != core.EvPurgeDone {
			continue
		}
		var d core.PurgeDoneData
		if v.Events[i].Decode(&d) == nil && d.PlanArchive != "" {
			return d, true
		}
	}
	return core.PurgeDoneData{}, false
}

// cell makes a value safe for one Markdown table cell.
func cell(s string) string {
	if s == "" {
		return "-"
	}
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.ReplaceAll(s, "|", `\|`)
}

func reportBody(path string) string {
	t, ok := readText(path)
	if !ok || strings.TrimSpace(t) == "" {
		return "(no report)\n"
	}
	return t + "\n"
}

// LeftToDo lists what is left after the run as it stands, each with the exact command.
func (v *View) LeftToDo() []string {
	if v.IsLand() {
		return v.landLeftToDo()
	}
	s := v.State
	var out []string
	var failed, open, held, asked, toMerge []string
	for _, bt := range s.Batches {
		for _, p := range bt.Packages {
			switch p.Status {
			case core.PkgFailed, core.PkgLeft, core.PkgInterrupted:
				where := failedAt(p.Stage, p.Reason)
				if where != "" {
					where = " at " + where
				}
				failed = append(failed, fmt.Sprintf("%s %s%s: read `wavego logs %s %s` and packages/%s/report.md, then fix it",
					p.ID, p.Status, where, v.ID, p.ID, p.ID))
			case core.PkgPending, core.PkgQueued, core.PkgRunning:
				open = append(open, string(p.ID))
			case core.PkgHeld:
				held = append(held, string(p.ID))
			case core.PkgDone:
				if WaitsForMerge(s, p) {
					toMerge = append(toMerge, string(p.ID))
				}
			case core.PkgQuestion:
				asked = append(asked, fmt.Sprintf("%s asks you: answer it with `wavego answer %s <text>` (or wave_answer, or the Questions page); the session goes on with your answer",
					p.ID, QuestionID(v.ID, p.ID)))
			}
		}
		if f, ok := v.IntFail[bt.N]; ok && s.Graph != nil {
			failed = append(failed, fmt.Sprintf("the finishing session failed at %s: read `wavego logs %s %s`; to undo the whole run, `wavego rollback %s`",
				failedAt(f.Stage, f.Reason), v.ID, core.IntegrationPkg(bt.N), v.ID))
		} else if ok {
			failed = append(failed, fmt.Sprintf("the integration of batch %d failed at %s: read `wavego logs %s %s`; to undo it, `wavego rollback %s --batch %d`",
				bt.N, failedAt(f.Stage, f.Reason), v.ID, core.IntegrationPkg(bt.N), v.ID, bt.N))
		}
	}
	if j, ok := lastJoinFailed(s); ok {
		failed = append(failed, fmt.Sprintf("join %d failed (%s): read `wavego logs %s %s` and batches/1/joins/%d/report.md, then fix it; to undo the whole run, `wavego rollback %s`",
			j.K, dash(j.Reason), v.ID, core.JoinPkg(j.K), j.K, v.ID))
	}
	out = append(failed, out...)
	out = append(out, asked...)
	if len(toMerge) > 0 {
		out = append(out, "done, not merged yet: "+strings.Join(toMerge, ", "))
	}
	if _, ok := HeldText(s); ok {
		// Stopped by a hold: resuming as is would stop at the same hold, so the release is what is left.
		if len(open) > 0 {
			out = append(out, "not done yet: "+strings.Join(open, ", "))
		}
		return append(out, releaseLine(v.ID, held))
	}
	if len(held) > 0 {
		out = append(out, releaseLine(v.ID, held))
	}
	switch s.Status {
	case core.RunRunning, core.RunDraining, "":
		if reason, ok := QuestionsForecast(s); ok {
			out = append(out, reason+"; it goes on once you answer")
			break
		}
		out = append(out, fmt.Sprintf("the run is still going (%s open); follow it with `wavego status %s --watch`",
			strings.Join(open, ", "), v.ID))
	case core.RunStopped, core.RunInterrupted:
		if len(open) > 0 {
			out = append(out, "not done yet: "+strings.Join(open, ", "))
		}
		out = append(out, fmt.Sprintf("continue the run with `wavego resume %s`", v.ID))
	case core.RunFinished:
		if v.PR != nil {
			out = append(out, fmt.Sprintf("review and merge %s", v.PR.URL))
		} else if s.Feature != "" {
			out = append(out, fmt.Sprintf("review the feature branch %s and merge it", s.Feature))
		}
	}
	if len(out) == 0 {
		out = append(out, "nothing")
	}
	return out
}

// Write builds the run report, writes it to RUN-REPORT.md in the run folder and returns it.
func Write(r core.Run, now time.Time) (string, error) {
	v, err := Load(r)
	if err != nil {
		return "", err
	}
	return v.WriteFile(now)
}

// WriteFile builds the run report of a loaded View, writes it to RUN-REPORT.md in the run folder and returns
// it. The caller may set PRMerged first.
func (v *View) WriteFile(now time.Time) (string, error) {
	md := v.Markdown(now)
	p := filepath.Join(v.Dir, FileName)
	if err := os.WriteFile(p, []byte(md), 0o644); err != nil {
		return md, fmt.Errorf("write %s: %w; the report is still printed", p, err)
	}
	return md, nil
}

// AnswersFile is the log of the owner's answers to a run's questions in the run folder (v2.12 SPEC Q4).
const AnswersFile = "answers.jsonl"

// ownerAnswer is one line of answers.jsonl. Field names are matched without regard to case; time or at is
// when it was answered; question or item, when given, is the question it answers.
type ownerAnswer struct {
	Time     time.Time `json:"time"`
	At       time.Time `json:"at"`
	ID       string    `json:"id"`
	By       string    `json:"by"`
	Verdict  string    `json:"verdict"`
	Text     string    `json:"text"`
	Question string    `json:"question"`
	Item     string    `json:"item"`
	Refused  string    `json:"refused"` // why the resume it started was refused; such an answer does not count
}

func (a ownerAnswer) when() time.Time {
	if !a.Time.IsZero() {
		return a.Time
	}
	return a.At
}

// answers reads answers.jsonl; a missing file or a line that cannot be read gives nothing. A try whose resume
// was refused is left out, with the earlier line of the same id and time it takes back (v2.31 SPEC S2).
func (v *View) answers() []ownerAnswer {
	f, err := os.Open(filepath.Join(v.Dir, AnswersFile))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []ownerAnswer
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		var a ownerAnswer
		if json.Unmarshal(sc.Bytes(), &a) == nil && strings.TrimSpace(a.ID) != "" {
			a.ID = strings.TrimSpace(a.ID)
			if a.Refused != "" {
				out = takeBack(out, a)
				continue
			}
			out = append(out, a)
		}
	}
	return out
}

// takeBack removes from as the last answer with the id and time of the refused one.
func takeBack(as []ownerAnswer, refused ownerAnswer) []ownerAnswer {
	for i := len(as) - 1; i >= 0; i-- {
		if as[i].ID == refused.ID && as[i].when().Equal(refused.when()) {
			return append(as[:i], as[i+1:]...)
		}
	}
	return as
}

// answered is the set of the ids answered in answers.jsonl.
func (v *View) answered() map[string]bool {
	out := map[string]bool{}
	for _, a := range v.answers() {
		out[a.ID] = true
	}
	return out
}

// resumeNotes are the notes the owner gave resumes (notes/resume-<n>.md, v2.12 SPEC Q5), in order.
func (v *View) resumeNotes() []string {
	dir := filepath.Join(v.Dir, "notes")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type note struct {
		n    int
		text string
	}
	var ns []note
	for _, e := range ents {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "resume-") || !strings.HasSuffix(name, ".md") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, "resume-"), ".md"))
		if err != nil {
			continue
		}
		if t, ok := readText(filepath.Join(dir, name)); ok && strings.TrimSpace(t) != "" {
			ns = append(ns, note{n, strings.TrimSpace(t)})
		}
	}
	sort.Slice(ns, func(i, j int) bool { return ns[i].n < ns[j].n })
	var out []string
	for _, n := range ns {
		out = append(out, n.text)
	}
	return out
}

// OwnerAnswers are the owner's answers to the run's questions (v2.12 SPEC Q6), one line each, for the chat
// that writes the next plan: every answer and overrule of answers.jsonl with the item it answers, then every
// note given to a resume that answers.jsonl does not already hold. A confirm says nothing new and is left out.
func (v *View) OwnerAnswers() []string {
	var out []string
	said := map[string]bool{}
	for _, a := range v.answers() {
		if a.Verdict == "confirm" || strings.TrimSpace(a.Text) == "" {
			continue
		}
		said[strings.TrimSpace(a.Text)] = true
		verdict := a.Verdict
		switch verdict {
		case "overrule":
			verdict = "overruled"
		case "", "answer":
			verdict = "answered"
		}
		who := verdict
		if a.By != "" {
			who += " by " + a.By
		}
		if t := a.when(); !t.IsZero() {
			who += " at " + stamp(t)
		}
		line := a.ID
		if item := v.answeredItem(a); item != "" {
			line += " (" + item + ")"
		}
		out = append(out, line+", "+who+": "+oneLineText(a.Text))
	}
	for i, n := range v.resumeNotes() {
		if said[n] {
			continue
		}
		out = append(out, fmt.Sprintf("note to resume %d: %s", i+1, oneLineText(n)))
	}
	return out
}

// answeredItem is the question an answer answers: the one it names, else for a default the item of the
// report, for a package the questions its session asked last before the answer, for a stopped run its stop.
func (v *View) answeredItem(a ownerAnswer) string {
	if q := strings.TrimSpace(a.Question + " " + a.Item); q != "" {
		return oneLineText(q)
	}
	parts := strings.Split(a.ID, ":")
	switch {
	case parts[0] == "d" && len(parts) == 4:
		n, err := strconv.Atoi(parts[3])
		if err != nil {
			return ""
		}
		items := Defaults(v.reportOf(core.PackageID(parts[2])))
		if n >= 1 && n <= len(items) {
			return oneLineText(items[n-1])
		}
	case parts[0] == "p" && len(parts) == 3:
		at := a.when()
		var last []string
		for _, e := range v.Events {
			if e.Type != core.EvPkgQuestion || string(e.Pkg) != parts[2] || (!at.IsZero() && e.Time.After(at)) {
				continue
			}
			var d core.PkgQuestionData
			if e.Decode(&d) == nil {
				last = d.Questions
			}
		}
		return oneLineText(strings.Join(last, " "))
	case parts[0] == "s":
		return "the run " + v.ID + " stopped"
	}
	return ""
}

// reportOf is the text of a package's report, or of an integration's (batch-<n>) or a join's (join-<k>); "" when there is none.
func (v *View) reportOf(id core.PackageID) string {
	path := v.pkgReportPath(id)
	if n := core.IntegrationBatch(id); n > 0 {
		path = v.batchReportPath(n)
	} else if j := v.State.Join(id); j != nil {
		path = v.joinReportPath(j.K)
	}
	t, _ := readText(path)
	return t
}

// OpenQuestions are the packages of the run in question, each as "<id> (<pkg>): <questions>; default: <what
// the session would do>" (v2.12 SPEC Q11).
func (v *View) OpenQuestions() []string {
	var out []string
	for _, bt := range v.State.Batches {
		for _, p := range bt.Packages {
			if p.Status != core.PkgQuestion {
				continue
			}
			line := QuestionID(v.ID, p.ID) + " (" + string(p.ID) + " asks)"
			if p.Question != nil {
				if len(p.Question.Questions) > 0 {
					line += ": " + oneLineText(strings.Join(p.Question.Questions, " "))
				}
				if d := strings.TrimSpace(p.Question.Default); d != "" {
					line += "; default: " + oneLineText(d)
				}
			}
			out = append(out, line)
		}
	}
	return out
}

// oneLineText joins the lines of s with single spaces.
func oneLineText(s string) string { return strings.Join(strings.Fields(s), " ") }
