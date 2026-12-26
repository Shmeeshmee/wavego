package progress

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// sample is a report's data with a number of every kind.
func sample() Data {
	to := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	return Data{
		Project: "example-app", From: to.AddDate(0, 0, -7), To: to, Made: to,
		Facts: []Fact{
			{Key: "cost", Label: "Cost", Text: "$45.53", Value: 45.532, Before: 30},
			{Key: "done", Label: "Packages done", Text: "31", Value: 31, Before: 12},
			{Key: "rate", Label: "Done of all", Text: "89%", Value: 88.6, Before: 75},
			{Key: "time", Label: "Session time", Text: "2 h 5 min", Value: 7490, Before: 3600},
			{Key: "tokens", Label: "Tokens", Text: "4,412,000", Value: 4412000, Before: 0},
		},
		Series: []Series{
			{Name: "Cost per day", Unit: "usd", Points: []Point{{"2026-12-22", 9.75}, {"2026-12-23", 1234.5}}},
			{Name: "Cost per plan", Unit: "usd", Points: []Point{{"Add 3 retries to the export", 12.4}}},
		},
		Plans: []PlanLine{
			{Title: "Add 3 retries to the export", Run: "v2.27-20261222-120000", Status: "finished", Cost: 12.4, Wall: 40 * time.Minute, Done: 5, Packages: 7, PR: 27},
			{Title: "Move to HTTP2 (#14)", Run: "http-20261221-090000", Status: "stopped", Cost: 3.1, Wall: 95 * time.Second, Done: 2, Packages: 4},
		},
		Running: []string{"Move to HTTP2 (#14) runs since 14:05, 2 of 4 packages done."},
		Waiting: []string{"A question of package 1.4 waits for 3 days."},
		Merged:  []string{"Pull request #27 was merged."},
	}
}

func TestCheckSentences(t *testing.T) {
	d := sample()
	for _, c := range []struct {
		text string
		ok   bool
	}{
		{"The export now retries.", true},
		{"The week cost $45.53.", true},
		{"The week cost about $46, against $30 the week before.", true},
		{"The week cost $45.", false},
		{"The week cost 45.53 dollars, up 52%.", true},
		{"The cost went up 60%.", false},
		{"31 packages were done.", true},
		{"32 packages were done.", false},
		{"46 packages were done.", false}, // $45.53 is no count
		{"89% of the packages were done, 88.6 % to be exact.", true},
		{"85 percent of the packages were done.", false},
		{"Sessions ran for 2 h 5 min.", true},
		{"Sessions ran for 2h05m, or 125 minutes.", true},
		{"Sessions ran for 3 h 5 min.", false},
		{"One day cost $1,234.50, which is $1.2k.", true},
		{"One day cost $1,334.50.", false},
		{"The sessions used 4.4M tokens.", true},
		{"The sessions used 5.4M tokens.", false},
		{`"Add 3 retries to the export" finished with 5 of 7 packages.`, true},
		{"The 3 retries are in the export.", true},
		{"Another 3 plans failed.", false},
		{"Move to HTTP2 (#14) has run since 14:05.", true},
		{"Move to HTTP3 has run since 14:05.", false},
		{"It has run since 15:05.", false},
		{"Pull request #27 was merged.", true},
		{"PR 27 was merged.", true},
		{"Pull request #28 was merged.", false},
		{"27 plans were merged.", false}, // a pull request's number is no count
		{"The run v2.27-20261222-120000 finished.", true},
		{"The run v2.28-20261222-120000 finished.", false},
		{"Package 1.4 waits for an answer.", true},
		{"Package 1.5 waits for an answer.", false},
		{"The question has waited for 3 days.", true},
		{"On 22 December the export was finished, and on Dec 23rd it was merged.", true},
		{"On 2 December the export was finished.", false},
		{"The last 7 days, since 2026-12-16, went well.", true},
		{"Since 2026-11-16 nothing moved.", false},
		{"Two plans ran.", true},
		{"Fifteen plans ran.", false},
		{"The cost is 10x that of before.", false},
	} {
		s := Check(Story{Moved: []string{c.text}}, d)
		if ok := len(s.Moved) == 1; ok != c.ok || s.Left != 1-len(s.Moved) {
			t.Errorf("%q: kept %v (left %d), want %v; numbers %+v", c.text, ok, s.Left, c.ok, numbers(c.text))
		}
	}
}

func TestCheckKeepsTheRest(t *testing.T) {
	in := Story{Moved: []string{"The week cost $45.53.", "It cost $99."}, Stuck: []string{"99 plans are stuck."},
		Next: []string{"Pull request #27 is next."}, Cost: 0.2}
	s := Check(in, sample())
	if !slices.Equal(s.Moved, in.Moved[:1]) || len(s.Stuck) != 0 || !slices.Equal(s.Next, in.Next) || s.Left != 2 ||
		s.Missing != "" || s.Cost != 0.2 {
		t.Fatalf("got %+v", s)
	}
	s = Check(Story{Stuck: []string{"99 plans are stuck."}}, sample())
	if s.Left != 1 || !strings.Contains(s.Missing, "not in the data") {
		t.Fatalf("a story with nothing left: %+v", s)
	}
	if s = Check(Story{}, Data{}); s.Left != 0 || s.Missing != "" {
		t.Fatalf("an empty story: %+v", s)
	}
}

// Everything the session is given can be written back: each value as input spells it passes the check.
func TestCheckKnowsItsOwnInput(t *testing.T) {
	d := sample()
	for _, f := range d.Facts {
		for _, x := range []string{f.Text, valueText(f.Value, unitOf(f.Text)), valueText(f.Before, unitOf(f.Text))} {
			if s := Check(Story{Moved: []string{"It was " + x + " in all."}}, d); s.Left != 0 {
				t.Errorf("%s: %q is not known", f.Key, x)
			}
		}
	}
	for _, p := range d.Plans {
		x := p.Title + " took " + spell(p.Wall) + " and " + valueText(p.Cost, usd) + "."
		if s := Check(Story{Moved: []string{x}}, d); s.Left != 0 {
			t.Errorf("%q is not known", x)
		}
	}
}
