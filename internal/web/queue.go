package web

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
)

// The Queue page's Now section (v2.28): what runs at this moment, one card per active run.

// NowCard is one active run: how far it is, what it does now and when it should be done.
type NowCard struct {
	Run RunRow `json:"run"`
	// The packages of the whole run by what became of them; Total has those still to come too.
	Done    int `json:"done"`
	Working int `json:"working"`
	Failed  int `json:"failed"`
	Total   int `json:"total"`
	// Batch is where the run is, in words: "batch 2 of 3, integrating".
	Batch string `json:"batch,omitempty"`
	// Finish is when the run should be done, in words ("should finish at 14:20"); empty when nobody can say.
	Finish    string     `json:"finish,omitempty"`
	Questions int        `json:"questions"` // packages that wait for the owner's answer
	Sessions  []LeaseRow `json:"sessions"`  // its running sessions
}

// QuestionsText is how many questions wait on the owner, "" for none.
func (c NowCard) QuestionsText() string {
	switch c.Questions {
	case 0:
		return ""
	case 1:
		return "1 question waits for your answer"
	}
	return strconv.Itoa(c.Questions) + " questions wait for your answer"
}

// TotalText counts what the run works on: packages, a test run's areas, a land's pull requests.
func (c NowCard) TotalText() string {
	switch c.Run.Kind {
	case core.RunKindTest:
		return countWords(c.Total, "area", "areas")
	case core.RunKindLand:
		return countWords(c.Total, "pull request", "pull requests")
	}
	return countWords(c.Total, "package", "packages")
}

// Progress is the card's bar.
func (c NowCard) Progress() Progress {
	return Progress{Done: c.Done, Running: c.Working, Failed: c.Failed, Total: c.Total}
}

// nowCard makes the card of an active run from its row and the sessions that run now.
func (s *Server) nowCard(row RunRow, running []LeaseRow) NowCard {
	c := NowCard{Run: row, Total: row.Packages, Done: row.Done, Failed: row.Failed, Sessions: []LeaseRow{}}
	for _, l := range running {
		if l.Run == row.ID {
			c.Sessions = append(c.Sessions, l)
		}
	}
	_, st, _, err := s.openRun(row.ID)
	if err != nil {
		return c // the row's own numbers
	}
	c.Done, c.Failed, c.Total = 0, 0, 0
	for _, b := range st.Batches {
		for _, p := range b.Packages {
			c.Total++
			switch p.Status {
			case core.PkgDone, core.PkgMerged:
				c.Done++
			case core.PkgFailed, core.PkgInterrupted:
				c.Failed++
			case core.PkgRunning:
				c.Working++
			}
		}
	}
	c.Batch, c.Questions = batchWords(st), st.Questions
	if _, asked := report.QuestionsForecast(st); asked {
		return c // it goes on only once the owner answers
	}
	if fc, err := s.st.Query().Forecast(row.ID); err == nil {
		c.Finish = finishWords(fc, s.clk.Now(), s.loc)
	}
	return c
}

// batchWords says where a run is: "batch 2 of 3, integrating"; "" for a run without batches and for a land, a
// test and a deploy, which have only one.
func batchWords(st core.RunState) string {
	if len(st.Batches) == 0 || core.RunKind(st.Prefix) != core.RunKindPlan {
		return ""
	}
	at := st.Batches[0]
	for _, b := range st.Batches {
		if b.Status != core.BatchPending && b.Status != core.BatchHeld {
			at = b
		}
	}
	s := fmt.Sprintf("batch %d of %d", at.N, len(st.Batches))
	switch at.Status {
	case core.BatchIntegrating:
		s += ", integrating"
	case core.BatchDone:
		s += ", done"
	case core.BatchFailed:
		s += ", failed"
	case core.BatchPending:
		s += ", not started"
	}
	return s
}

// finishWords is a forecast's finish for a person: the time alone when it is today; "" when there is none.
func finishWords(fc core.Forecast, now time.Time, loc *time.Location) string {
	switch {
	case fc.Overdue:
		return "should finish any minute"
	case fc.Basis == 0 || fc.Finish.IsZero() || fc.Reason != "":
		return ""
	}
	at, today := fc.Finish.In(loc), now.In(loc)
	if at.Format(time.DateOnly) == today.Format(time.DateOnly) {
		return "should finish at " + at.Format("15:04")
	}
	return "should finish on " + at.Format("2 Jan 15:04")
}

// queueLine is the small print of the page's heading: "1 session running, 2 GB of 27.5 GB in use". stacks is the
// memory of the containers, which comes from the same as the sessions', and limit the memory the queue may use, 0
// when it is not known.
func queueLine(running []LeaseRow, stacks, limit int64) string {
	if len(running) == 0 && stacks == 0 {
		return "nothing runs"
	}
	sum := stacks
	for _, l := range running {
		sum += l.Estimate
	}
	s := countWords(len(running), "session", "sessions") + " running, " + gb(sum)
	if limit > 0 {
		s += " of " + gb(limit)
	}
	return s + " in use"
}

// gb writes bytes in GB with at most one decimal: "27.5 GB".
func gb(n int64) string {
	return strings.TrimSuffix(strconv.FormatFloat(float64(n)/(1<<30), 'f', 1, 64), ".0") + " GB"
}

// otherSessions are the running sessions of no active run: the planning of a ticket, a triage.
func otherSessions(running []LeaseRow, active []RunRow) []LeaseRow {
	runs := map[string]bool{}
	for _, r := range active {
		runs[r.ID] = true
	}
	out := []LeaseRow{}
	for _, l := range running {
		if !runs[l.Run] {
			out = append(out, l)
		}
	}
	return out
}
