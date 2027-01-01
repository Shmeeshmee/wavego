// Package report writes the text output of status, report, trace and logs: the status table, RUN-REPORT.md,
// the timeline and the readable transcript. Everything is read from a run's events (core.Fold) and its folder.
package report

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/sched"
)

// View is one run as the text output sees it: its folded state and the facts the state leaves out.
type View struct {
	ID      string
	Dir     string
	State   core.RunState
	Events  []core.Event
	Started time.Time // the first event
	Ended   time.Time // the last run.finished or run.cancelled, unless a run.started came after it; else zero
	Over    bool      // the run has ended and its supervisor has exited (EndedEvents)
	Waits   map[core.PackageID]time.Duration
	IntFail map[int]core.IntegrationFinishedData // integrations that failed, by batch
	PR      *core.PROpenedData
	Push    *core.PushDoneData
	Warn    []string
	// Resumes counts the resumed sessions of each package; Uncapped holds the packages whose last session ran
	// without a memory-capped scope.
	Resumes  map[core.PackageID]int
	Uncapped map[core.PackageID]bool
	// PRMerged is whether the run's pull request is merged, as gc last learned it (core.RunSummary.Outcome);
	// the events never say. Whoever loads the View sets it.
	PRMerged bool
	// Sessions counts the sessions of each package. PRURLs holds the addresses of a land's pull requests that
	// its events gave; PRBase, which whoever loads the View may set (SetPRBase), makes the others.
	Sessions map[core.PackageID]int
	PRURLs   map[int]string
	PRBase   string
	// Plan is the plan frozen in the run folder's run.json, nil when there is none (v1.7: the package types).
	Plan *core.Plan
	// PlanKind is where the plan came from, "repo" or "store", and PlanName the stored plan's name, from
	// run.json (v1.9); an older run is "repo" with no name.
	PlanKind, PlanName string
	// Note is the owner's note of a land run, from run.json's options (v2.16 SPEC N1); "" for none.
	Note string
}

// Load reads a run's events and folds them into a View.
func Load(r core.Run) (*View, error) {
	evs, err := r.Events()
	if err != nil {
		return nil, fmt.Errorf("read the events of run %s: %w", r.ID(), err)
	}
	v := FromEvents(r.ID(), r.Dir(), evs)
	return v, nil
}

// FromEvents builds a View from events already read.
func FromEvents(id, dir string, evs []core.Event) *View {
	v := &View{ID: id, Dir: dir, Events: evs, State: core.Fold(evs),
		Waits: map[core.PackageID]time.Duration{}, IntFail: map[int]core.IntegrationFinishedData{},
		Resumes: map[core.PackageID]int{}, Uncapped: map[core.PackageID]bool{}, Sessions: map[core.PackageID]int{},
		PRURLs: map[int]string{}}
	if v.State.ID == "" {
		v.State.ID = id
	}
	v.Plan = frozenPlan(dir)
	v.PlanKind, v.PlanName = planSource(dir)
	v.Note = RunNote(dir)
	var finished time.Time
	for _, e := range evs {
		if v.Started.IsZero() {
			v.Started = e.Time
		}
		switch e.Type {
		case core.EvPkgAdmitted:
			var d core.PkgAdmittedData
			if e.Decode(&d) == nil {
				v.Waits[e.Pkg] = time.Duration(d.WaitedMS) * time.Millisecond
			}
		case core.EvSessionStarted:
			var d core.SessionStartedData
			if e.Decode(&d) == nil && e.Pkg != "" && core.IntegrationBatch(e.Pkg) == 0 && v.State.Join(e.Pkg) == nil {
				v.Sessions[e.Pkg]++
				if d.Resumed {
					v.Resumes[e.Pkg]++
				}
				// A v1.2 event has no capped field: a scope then means capped.
				if d.Capped || d.Scope != "" {
					delete(v.Uncapped, e.Pkg)
				} else {
					v.Uncapped[e.Pkg] = true
				}
			}
		case core.EvIntegrationFinished:
			var d core.IntegrationFinishedData
			if e.Decode(&d) == nil {
				if d.OK {
					delete(v.IntFail, e.Batch)
				} else {
					v.IntFail[e.Batch] = d
				}
			}
		case core.EvPROpened:
			var d core.PROpenedData
			if e.Decode(&d) == nil {
				v.PR = &d
			}
		case core.EvPushDone:
			var d core.PushDoneData
			if e.Decode(&d) == nil {
				v.Push = &d
			}
		case core.EvWarning:
			var d core.WarningData
			if e.Decode(&d) == nil && d.Text != "" {
				v.Warn = append(v.Warn, d.Text)
			}
		case core.EvMainStrays:
			var d core.MainStraysData
			if e.Decode(&d) == nil && len(d.Files) > 0 {
				v.Warn = append(v.Warn, "files left in the main checkout, moved to strays/: "+strings.Join(d.Files, ", "))
			}
		case core.EvServicesExtra:
			var d core.ServicesExtraData
			if e.Decode(&d) == nil && len(d.Services) > 0 {
				v.Warn = append(v.Warn, fmt.Sprintf("%s: services ran that the plan did not allow: %s", e.Pkg, strings.Join(d.Services, ", ")))
			}
		case core.EvLandRead:
			v.noteLandEvent(e)
		case core.EvRunFinished, core.EvRunCancelled:
			finished = e.Time
		case core.EvRunStarted:
			finished = time.Time{}
		}
	}
	v.Ended = finished
	v.Over = EndedEvents(evs)
	return v
}

// frozenPlan reads the plan of run.json in a run folder; nil without a folder, a file or a plan.
func frozenPlan(dir string) *core.Plan {
	if dir == "" {
		return nil
	}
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

// planSource reads where the plan came from in a run folder's run.json (v1.9): the kind, "repo" when it does
// not say, and the stored plan's name or the folder.
func planSource(dir string) (kind, name string) {
	var rf struct {
		PlanKind string `json:"plan_kind"`
		PlanName string `json:"plan_name"`
	}
	if dir != "" {
		if b, err := os.ReadFile(filepath.Join(dir, "run.json")); err == nil {
			_ = json.Unmarshal(b, &rf)
		}
	}
	return core.RunMeta{PlanKind: rf.PlanKind}.SourceKind(), rf.PlanName
}

// RunNote is the owner's note in a run folder's run.json options (v2.16 SPEC N1), "" when it has none.
func RunNote(dir string) string {
	var rf struct {
		Options map[string]string `json:"options"`
	}
	if dir != "" {
		if b, err := os.ReadFile(filepath.Join(dir, "run.json")); err == nil {
			_ = json.Unmarshal(b, &rf)
		}
	}
	return rf.Options["note"]
}

// TypeOf is a package's type from the run's plan (v1.7), "" for none.
func (v *View) TypeOf(id core.PackageID) string { return plan.TypeOf(v.Plan, id) }

// Active tells whether the run is still going: waiting, running, draining, or ended while its supervisor has
// not exited yet.
func (v *View) Active() bool { return !v.Over }

// Alive reports whether the supervisor with pid, which wrote run.started at the given time, still runs.
// Tests replace it.
var Alive = sched.Alive

// Ended tells whether a run has ended: a run.finished or run.cancelled is in its events (after its last
// run.started) and the supervisor's pid from that run.started is gone. Events that cannot be read count as
// not ended.
func Ended(r core.Run) bool {
	evs, err := r.Events()
	if err != nil {
		return false
	}
	return EndedEvents(evs)
}

// EndedEvents is Ended on events already read.
func EndedEvents(evs []core.Event) bool {
	over, pid := false, 0
	var at time.Time
	for _, e := range evs {
		switch e.Type {
		case core.EvRunStarted:
			var d core.RunStartedData
			_ = e.Decode(&d)
			over, pid, at = false, d.PID, e.Time
		case core.EvRunFinished, core.EvRunCancelled:
			over = true
		}
	}
	if !over {
		return false
	}
	return pid <= 0 || !Alive(pid, at)
}

// Took returns how long the run has taken: to its end, or to now while it goes on.
func (v *View) Took(now time.Time) time.Duration {
	if v.Started.IsZero() {
		return 0
	}
	end := v.Ended
	if end.IsZero() {
		end = now
	}
	if end.Before(v.Started) {
		return 0
	}
	return end.Sub(v.Started)
}

// pkgTime is how long a package took: the time of all its sessions, else its span, else so far.
func pkgTime(p core.PkgState, now time.Time) time.Duration {
	if p.Session.Duration > 0 || p.Session.Earlier > 0 {
		return p.Session.Total(now)
	}
	if p.StartedAt.IsZero() {
		return 0
	}
	end := p.EndedAt
	if end.IsZero() {
		end = now
	}
	if end.Before(p.StartedAt) {
		return 0
	}
	return end.Sub(p.StartedAt)
}

// failedAt says where a package failed: "stage: reason", either part alone, or "".
func failedAt(stage, reason string) string {
	switch {
	case stage != "" && reason != "":
		return stage + ": " + reason
	case stage != "":
		return stage
	default:
		return reason
	}
}

// pkgReportPath is the package's report.md, without creating the folder.
func (v *View) pkgReportPath(id core.PackageID) string {
	return filepath.Join(v.Dir, "packages", string(id), "report.md")
}

// batchReportPath is batch n's integration report.md.
func (v *View) batchReportPath(n int) string {
	return filepath.Join(v.Dir, "batches", fmt.Sprint(n), "report.md")
}

// StreamPath returns the transcript file of a package or of an integration session ("batch-<n>").
func StreamPath(runDir string, pkg core.PackageID) string {
	if n := core.IntegrationBatch(pkg); n > 0 {
		return filepath.Join(runDir, "batches", fmt.Sprint(n), "stream.jsonl")
	}
	return filepath.Join(runDir, "packages", string(pkg), "stream.jsonl")
}

// JoinStreamPath returns the transcript file of a graph run's k-th join session. StreamPath cannot tell a join
// from a package named "join-<k>" in a plan with batches: ask the run's state (core.RunState.Join) first.
func JoinStreamPath(runDir string, k int) string {
	return filepath.Join(core.JoinDir(runDir, k), "stream.jsonl")
}

func readText(path string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return strings.TrimRight(string(b), "\n"), true
}

// Dur formats a duration for a table: "-", "12s", "3m05s", "1h02m".
func Dur(d time.Duration) string {
	if d <= 0 {
		return "-"
	}
	d = d.Round(time.Second)
	switch {
	case d < time.Second:
		return "<1s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// Tokens formats a token count: "950", "1.2k", "3.4M".
func Tokens(n int64) string {
	switch {
	case n == 0:
		return "0"
	case n < 1000:
		return fmt.Sprint(n)
	case n < 1_000_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	}
}

// Bytes formats a memory size: "-", "512M", "3.0G".
func Bytes(n int64) string {
	switch {
	case n <= 0:
		return "-"
	case n < 1<<30:
		return fmt.Sprintf("%dM", n>>20)
	default:
		return fmt.Sprintf("%.1fG", float64(n)/(1<<30))
	}
}

// Peak formats a session's memory peak: "4.2G", or "at least 8.0G" when it hit its cap.
func Peak(s core.SessionState) string { return peakText(s.PeakBytes, s.PeakCapped) }

func peakText(n int64, capped bool) string {
	if capped && n > 0 {
		return "at least " + Bytes(n)
	}
	return Bytes(n)
}

// Cost formats dollars: "$1.50".
func Cost(c float64) string { return fmt.Sprintf("$%.2f", c) }

// UsageCost formats the cost of a usage: "$1.50", or "$1.50 (partial)" when it counts a session that gave no
// result, priced from the messages it sent (v2.1 SPEC §4).
func UsageCost(u core.Usage) string {
	if u.Partial {
		return Cost(u.CostUSD) + " (partial)"
	}
	return Cost(u.CostUSD)
}

// TotalCost formats a total that includes n partial figures: "$3.20", or "$3.20 (partial: includes 2 partial
// figures)".
func TotalCost(c float64, n int) string { return Cost(c) + partialOf(n) }

// partialOf is what a total that includes n partial figures says after its cost; "" when n is 0.
func partialOf(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return " (partial: includes 1 partial figure)"
	}
	return fmt.Sprintf(" (partial: includes %d partial figures)", n)
}

// PartialCount is how many of the run's package, integration and join figures are partial (v2.1 SPEC §4).
func (v *View) PartialCount() int {
	n := 0
	for _, b := range v.State.Batches {
		for _, p := range b.Packages {
			if p.Session.Usage.Partial {
				n++
			}
		}
		if b.Integration != nil && b.Integration.Usage.Partial {
			n++
		}
		for _, j := range b.Joins {
			if j.Session.Usage.Partial {
				n++
			}
		}
	}
	return n
}

// short returns the first 8 characters of a commit or session id.
func short(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// stamp formats a time for a header, in UTC.
func stamp(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.UTC().Format("2006-01-02 15:04:05Z")
}

// byModel returns the usage of every session per model; a session without a per-model split counts for its model.
func (v *View) byModel() (map[string]core.Usage, []string) {
	m := map[string]core.Usage{}
	add := func(s core.SessionState) {
		if len(s.Usage.ByModel) > 0 {
			for k, u := range s.Usage.ByModel {
				m[k] = m[k].Add(u)
			}
			return
		}
		if s.Usage.Total() == 0 && s.Usage.CostUSD == 0 {
			return
		}
		u := s.Usage
		u.ByModel = nil
		k := s.Model
		if k == "" {
			k = "unknown"
		}
		m[k] = m[k].Add(u)
	}
	for _, b := range v.State.Batches {
		for _, p := range b.Packages {
			add(p.Session)
		}
		if b.Integration != nil {
			add(*b.Integration)
		}
		for _, j := range b.Joins {
			add(j.Session)
		}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return m, keys
}

// integrationResult is what became of batch n's integration: done, failed, running, interrupted or not started
// (a held batch's too).
func (v *View) integrationResult(b core.BatchState) string {
	if _, ok := v.IntFail[b.N]; ok {
		return core.BatchFailed
	}
	if v.State.Graph != nil && b.Status == core.BatchFailed && b.Integration == nil {
		return "not started" // the run stopped before its finishing session
	}
	switch b.Status {
	case core.BatchDone, core.BatchFailed:
		return b.Status
	case core.BatchHeld:
		return "not started" // a hold stopped the batch before any package ran (v2.3 SPEC §3)
	case core.BatchIntegrating:
		if v.Active() {
			return "running"
		}
		return core.PkgInterrupted
	}
	return "not started"
}
