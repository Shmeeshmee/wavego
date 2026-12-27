package core

import (
	"fmt"
	"time"
)

// Timeline is the shape of one run: one row per package and integration (v1.6 SPEC §4).
type Timeline struct {
	Run            string
	Start, End     time.Time // End is now for an active run
	Active         bool
	Wall, Sessions time.Duration
	MaxAtOnce      int
	Rows           []TimelineRow
	Missing        []string // what older events could not give, in words
}

// TimelineRow is one package or integration of a timeline.
type TimelineRow struct {
	Pkg     PackageID // "batch-<n>" for an integration
	Batch   int
	Kind    string // "package" | "integration" | "shared" (store.RowShared, no package)
	Label   string // a graph run's own sessions, of kind integration: "join 1", "finish" (v2.33); else empty
	Verdict string // empty while it has not ended
	Spans   []Span
}

// The values of TimelineRow.Kind.
const (
	RowPackage     = "package"
	RowIntegration = "integration"
)

// Span is one stretch of a timeline row in one state.
type Span struct {
	State      string // "queued" | "running" | "checking" | "paused" | "ci" | "merging" | "containers-wait" | "containers-up"
	Start, End time.Time
	Label      string // a check's name; a session's number when resumed
	OK         bool   // a check's result; true for the others
}

// The values of Span.State.
const (
	SpanQueued   = "queued"
	SpanRunning  = "running"
	SpanChecking = "checking"
	SpanPaused   = "paused"
	SpanCI       = "ci"      // a land waits for the forge's checks (v1.8)
	SpanMerging  = "merging" // a land merges the pull request (v1.8)
)

// Forecast is the expected finish and cost of a run, from the history of the same project (v1.6 SPEC §5).
type Forecast struct {
	Basis                         int    // how many past packages it rests on; 0: none
	Reason                        string // why there is none, in words; empty otherwise (or "overdue", see Overdue)
	Overdue                       bool   // an active run's finish came out in the past and was moved to now plus a minute
	Remaining                     int    // packages and integrations not ended
	Finish, FinishLow, FinishHigh time.Time
	Cost, CostLow, CostHigh       float64
}

// Insights is what the Overview teaches about the runs a filter selects (v1.6 SPEC §6).
type Insights struct {
	Accuracy                         []AccuracyRow // finished runs, newest first
	CostErrMedian, DurationErrMedian float64       // per cent, absolute
	Causes                           []CauseStat
	ChecksFixed                      int // the failed checks of the cause check whose package was done in the end (v2.28)
	Rework                           Rework
	Parallel                         []ParallelRow
	SpeedupMean                      float64
	CacheShare, CacheSharePrevious   float64      // cache read / (in + cache read + cache write)
	Models                           []ModelStat  // per model and package type (v1.7)
	Context                          []ContextRow // per package with turns (v1.7)
	ContextMedian                    int64        // tokens per turn
	TurnsMedian                      int
	ContextUnknown                   int // packages without turns
}

// ModelStat is how one model did on one type of package.
type ModelStat struct {
	Model, Type          string // Type "" is "no type"
	Packages             int
	FirstTime            float64 // share finished on the first session
	CostMean, CostMedian float64
	DurationMean         time.Duration
	TurnsMean            float64
	Few                  bool // fewer than 5 packages
}

// ContextRow is how much context one package's sessions carried per turn.
type ContextRow struct {
	Run, Project string
	Pkg          PackageID
	Model, Type  string
	Turns        int
	PerTurn      int64 // (cache read + input) / turns
	Cost         float64
}

// AccuracyRow is a finished run's forecast against what it came to.
type AccuracyRow struct {
	Run, Project               string
	Started                    time.Time
	ForecastCost, Cost         float64
	ForecastDuration, Duration time.Duration
	Estimate, Peak             int64
	Basis                      int
}

// CauseStat is how often, and at what cost, one cause stopped a package.
type CauseStat struct {
	Cause string // check | verify | timeout | oom | pressure | ratelimit | integration | budget | interrupted | stopped
	Count int
	Cost  float64
	Time  time.Duration
}

// Rework is what the sessions after a package's first one cost.
type Rework struct {
	Cost, Share       float64
	Sessions, Unknown int
	ByProject         map[string]float64
}

// ParallelRow is how parallel one run really was.
type ParallelRow struct {
	Run, Project              string
	Started                   time.Time
	Wall, Sessions, QueueWait time.Duration
	Mean                      float64
	Max                       int
}

// Estimate is the expected wall time and cost of a plan or a flow before it runs, from the history of past
// packages (v2.21 SPEC E1). Each array is the low, middle and high value.
type Estimate struct {
	Wall  [3]time.Duration // low, middle, high
	Cost  [3]float64
	Basis int    // past packages it rests on
	From  string // "this project" | "all projects" | ""
	None  string // why there are no numbers; empty when there are
}

// The values of Estimate.From.
const (
	EstimateFromProject = "this project"
	EstimateFromAll     = "all projects"
)

// Line is the one-line text of an estimate (v2.21 SPEC E2), such as
// "estimate: 1h35m (1h10m to 2h20m), $24.90 ($18.40 to $33.00), from 41 past packages of this project", or
// "estimate: " and the reason when it has no numbers.
func (e Estimate) Line() string {
	if e.None != "" {
		return "estimate: " + e.None
	}
	from := fmt.Sprintf("from %d past %s", e.Basis, plural(e.Basis, "package", "packages"))
	if e.From != "" {
		from += " of " + e.From
	}
	return fmt.Sprintf("estimate: %s (%s to %s), $%.2f ($%.2f to $%.2f), %s",
		EstimateDuration(e.Wall[1]), EstimateDuration(e.Wall[0]), EstimateDuration(e.Wall[2]),
		e.Cost[1], e.Cost[0], e.Cost[2], from)
}

// EstimateDuration writes a duration of an estimate in whole minutes: "1h35m", "2h", "40m"; a duration above
// zero but under a minute is "1m", zero or less is "0m".
func EstimateDuration(d time.Duration) string {
	if d <= 0 {
		return "0m"
	}
	m := int64(d.Round(time.Minute) / time.Minute)
	if m == 0 {
		m = 1
	}
	h, m := m/60, m%60
	switch {
	case h == 0:
		return fmt.Sprintf("%dm", m)
	case m == 0:
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh%dm", h, m)
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
