// Package progress makes the progress report of a project: its numbers and charts from wavego's own history, and a
// short story written by one read-only session.
package progress

import "time"

// Ask names the project and the range of a report.
type Ask struct {
	Project  string
	From, To time.Time
}

// Point is one value of a series.
type Point struct {
	Label string  `json:"label"`
	Value float64 `json:"value"`
}

// Series is one row of values for a chart.
type Series struct {
	Name, Unit string // Unit: usd | count | seconds
	Points     []Point
}

// Fact is one number of the report, against the period before.
type Fact struct {
	Key, Label, Text string // Text as shown: "$45.53"
	Value, Before    float64
}

// PlanLine is one run of a plan in the range.
type PlanLine struct {
	Title, Run, Status string
	Cost               float64
	Wall               time.Duration
	Done, Packages     int
	PR                 int
}

// Data is everything a report says without a session.
type Data struct {
	Project                  string
	From, To, Made           time.Time
	Facts                    []Fact
	Series                   []Series
	Plans                    []PlanLine // newest first
	Running, Waiting, Merged []string   // one sentence each: what runs, what waits on the owner, what was merged
}

// Story is what the session wrote, after the check of its numbers.
type Story struct {
	Moved, Stuck, Next []string
	Left               int    // sentences left out for a number that is not in the data
	Missing            string // why there is no story
	Cost               float64
}

// Report is one kept report.
type Report struct {
	ID    string
	Data  Data
	Story *Story // nil: still being written
}
