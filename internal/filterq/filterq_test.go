package filterq

import (
	"reflect"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestParse(t *testing.T) {
	cases := []struct {
		q     string
		want  core.RunFilter
		probs int
	}{
		{"", core.RunFilter{}, 0},
		{"project:example-app", core.RunFilter{Projects: []string{"example-app"}}, 0},
		{"project:example-app,other-app", core.RunFilter{Projects: []string{"example-app", "other-app"}}, 0},
		{"-project:other-app", core.RunFilter{NotProjects: []string{"other-app"}}, 0},
		{`project:"my app"`, core.RunFilter{Projects: []string{"my app"}}, 0},
		{"plan:docs/v1.5", core.RunFilter{Plans: []string{"docs/v1.5"}}, 0},
		{"plan:docs/a,docs/b", core.RunFilter{Plans: []string{"docs/a", "docs/b"}}, 0},
		{"-plan:docs/a", core.RunFilter{Not: map[string][]string{"plan": {"docs/a"}}}, 0},
		{`plan:"docs/new plan"`, core.RunFilter{Plans: []string{"docs/new plan"}}, 0},
		{"model:opus", core.RunFilter{Models: []string{"opus"}}, 0},
		{"model:opus,sonnet", core.RunFilter{Models: []string{"opus", "sonnet"}}, 0},
		{"-model:haiku", core.RunFilter{Not: map[string][]string{"model": {"haiku"}}}, 0},
		{`model:"opus 5"`, core.RunFilter{Models: []string{"opus 5"}}, 0},
		{"effort:high", core.RunFilter{Efforts: []string{"high"}}, 0},
		{"effort:low,high", core.RunFilter{Efforts: []string{"low", "high"}}, 0},
		{"-effort:max", core.RunFilter{Not: map[string][]string{"effort": {"max"}}}, 0},
		{`effort:"x high"`, core.RunFilter{Efforts: []string{"x high"}}, 0},
		{"status:failed", core.RunFilter{}, 1},
		{"status:finished", core.RunFilter{Statuses: []string{"finished"}}, 0},
		{"status:Finished,running", core.RunFilter{Statuses: []string{"finished", "running"}}, 0},
		{"-status:finished", core.RunFilter{Not: map[string][]string{"status": {"finished"}}}, 0},
		{`status:"stopped"`, core.RunFilter{Statuses: []string{"stopped"}}, 0},
		{"status:interrupted,cancelled", core.RunFilter{Statuses: []string{"interrupted", "cancelled"}}, 0},
		{"kind:plan", core.RunFilter{Kinds: []string{"plan"}}, 0},
		{"kind:plan,land", core.RunFilter{Kinds: []string{"plan", "land"}}, 0},
		{"-kind:land", core.RunFilter{Not: map[string][]string{"kind": {"land"}}}, 0},
		{`kind:"land"`, core.RunFilter{Kinds: []string{"land"}}, 0},
		{"kind:merge", core.RunFilter{}, 1},
		{"kind:integration", core.RunFilter{Kinds: []string{"integration"}}, 0},
		{"kind:Integration,land", core.RunFilter{Kinds: []string{"integration", "land"}}, 0},
		{"-kind:integration", core.RunFilter{Not: map[string][]string{"kind": {"integration"}}}, 0},
		{"type:integration", core.RunFilter{Types: []string{"integration"}}, 0},
		{"pkg:1.1", core.RunFilter{Packages: []string{"1.1"}}, 0},
		{"pkg:1.1,2.3", core.RunFilter{Packages: []string{"1.1", "2.3"}}, 0},
		{"-pkg:0.1", core.RunFilter{Not: map[string][]string{"pkg": {"0.1"}}}, 0},
		{`pkg:"1.1"`, core.RunFilter{Packages: []string{"1.1"}}, 0},
		{"class:bare", core.RunFilter{Classes: []string{"bare"}}, 0},
		{"class:stack,svc", core.RunFilter{Classes: []string{"stack", "svc"}}, 0},
		{"-class:svc", core.RunFilter{Not: map[string][]string{"class": {"svc"}}}, 0},
		{`class:"stack"`, core.RunFilter{Classes: []string{"stack"}}, 0},
		{"class:huge", core.RunFilter{}, 1},
		{"pr:merged", core.RunFilter{PR: []string{"merged"}}, 0},
		{"pr:open,none", core.RunFilter{PR: []string{"open", "none"}}, 0},
		{"-pr:none", core.RunFilter{Not: map[string][]string{"pr": {"none"}}}, 0},
		{`pr:"merged"`, core.RunFilter{PR: []string{"merged"}}, 0},
		{"pr:closed", core.RunFilter{}, 1},
		{"outcome:resumed", core.RunFilter{Outcomes: []string{"resumed"}}, 0},
		{"outcome:pressure,uncapped,ratelimited", core.RunFilter{Outcomes: []string{"pressure", "uncapped", "ratelimited"}}, 0},
		{"-outcome:ratelimited", core.RunFilter{Not: map[string][]string{"outcome": {"ratelimited"}}}, 0},
		{`outcome:"resumed"`, core.RunFilter{Outcomes: []string{"resumed"}}, 0},
		{"outcome:lucky", core.RunFilter{}, 1},
		// free text
		{"wgo6", core.RunFilter{Text: []string{"wgo6"}}, 0},
		{`wgo6 "new look"`, core.RunFilter{Text: []string{"wgo6", "new look"}}, 0},
		{`"a:b" "-dash"`, core.RunFilter{Text: []string{"a:b", "-dash"}}, 0},
		{"-word", core.RunFilter{}, 1},
		// several terms of one key add up; keys are not case sensitive
		{"project:a Project:b -project:c", core.RunFilter{Projects: []string{"a", "b"}, NotProjects: []string{"c"}}, 0},
		{"project:", core.RunFilter{}, 1},
		// unknown key and unknown value leave the rest applied
		{"project:example-app colour:red model:opus", core.RunFilter{Projects: []string{"example-app"}, Models: []string{"opus"}}, 1},
		{"status:finished,failed model:opus", core.RunFilter{Statuses: []string{"finished"}, Models: []string{"opus"}}, 1},
		{`  project:"a, b",c   plan:x  `, core.RunFilter{Projects: []string{"a, b", "c"}, Plans: []string{"x"}}, 0},
	}
	for _, c := range cases {
		got, probs := Parse(c.q)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("Parse(%q) = %+v, want %+v", c.q, got, c.want)
		}
		if len(probs) != c.probs {
			t.Errorf("Parse(%q) problems %+v, want %d", c.q, probs, c.probs)
		}
		for _, p := range probs {
			if p.Term == "" || p.Message == "" {
				t.Errorf("Parse(%q) problem without term or message: %+v", c.q, p)
			}
		}
	}
}

func TestProblemNamesTerm(t *testing.T) {
	_, probs := Parse("project:example-app colour:red status:failed")
	if len(probs) != 2 || probs[0].Term != "colour:red" || probs[1].Term != "status:failed" {
		t.Fatalf("%+v", probs)
	}
	if !strings.Contains(probs[1].Message, "finished") {
		t.Fatalf("message does not list the statuses: %q", probs[1].Message)
	}
}

func TestFormatRoundTrip(t *testing.T) {
	f := core.RunFilter{
		Projects:    []string{"example-app", "my app"},
		NotProjects: []string{"other-app"},
		Plans:       []string{"docs/v1.5"},
		Models:      []string{"opus"},
		Efforts:     []string{"high", "x,y"},
		Statuses:    []string{"finished", "stopped"},
		Kinds:       []string{"plan", "integration"},
		Packages:    []string{"1.1"},
		Classes:     []string{"stack"},
		PR:          []string{"merged"},
		Outcomes:    []string{"resumed"},
		Not: map[string][]string{
			"plan": {"docs/old"}, "model": {"haiku"}, "effort": {"low"}, "status": {"running"},
			"kind": {"land", "integration"}, "pkg": {"0.1"}, "class": {"svc"}, "pr": {"none"}, "outcome": {"pressure"},
		},
		Text: []string{"wgo6", "new look", "a:b", "-x", `say "hi"`, `back\slash`},
	}
	s := Format(f)
	got, probs := Parse(s)
	if len(probs) != 0 {
		t.Fatalf("Format gave %q with problems %+v", s, probs)
	}
	if !reflect.DeepEqual(got, f) {
		t.Fatalf("round trip of %q:\n got  %+v\n want %+v", s, got, f)
	}
	if Format(got) != s {
		t.Fatal("Format is not stable")
	}
	if !strings.HasPrefix(s, `project:example-app,"my app" -project:other-app plan:docs/v1.5 -plan:docs/old`) {
		t.Fatalf("order: %q", s)
	}
	if Format(core.RunFilter{}) != "" {
		t.Fatal("empty filter")
	}
}

func TestToggle(t *testing.T) {
	cases := []struct {
		q, key, value string
		neg           bool
		want          string
	}{
		{"", "project", "example-app", false, "project:example-app"},
		{"model:opus", "project", "example-app", false, "model:opus project:example-app"},
		{"model:opus project:example-app status:finished", "project", "example-app", false, "model:opus status:finished"},
		{"project:example-app,other-app model:opus", "project", "example-app", false, "project:other-app model:opus"},
		{"model:opus", "project", "other-app", true, "model:opus -project:other-app"},
		{"model:opus -project:other-app", "project", "other-app", true, "model:opus"},
		// the other sign flips the term
		{"project:other-app model:opus", "project", "other-app", true, "model:opus -project:other-app"},
		{"-status:finished model:opus", "status", "finished", false, "model:opus status:finished"},
		{"status:Finished", "status", "finished", false, ""},
		{`project:"my app" plan:x`, "project", "my app", false, "plan:x"},
		{"plan:x", "project", "my app", false, `plan:x project:"my app"`},
		{"plan:x wgo6", "", "wgo6", false, "plan:x"},
		{"plan:x", "", "new look", false, `plan:x "new look"`},
		// unknown and other terms are kept as written
		{"colour:red  Model:Opus", "pkg", "1.1", false, "colour:red Model:Opus pkg:1.1"},
	}
	for _, c := range cases {
		if got := Toggle(c.q, c.key, c.value, c.neg); got != c.want {
			t.Errorf("Toggle(%q, %q, %q, %v) = %q, want %q", c.q, c.key, c.value, c.neg, got, c.want)
		}
	}
	// toggling twice gives the filter back
	q := "project:example-app model:opus"
	f0, _ := Parse(q)
	f1, _ := Parse(Toggle(Toggle(q, "status", "running", true), "status", "running", true))
	if !reflect.DeepEqual(f0, f1) {
		t.Fatalf("%+v != %+v", f0, f1)
	}
}

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestRangePresets(t *testing.T) {
	for _, name := range []string{"UTC", "Asia/Tokyo", "Europe/Berlin", "America/New_York", "America/Los_Angeles"} {
		loc := mustLoc(t, name)
		now := time.Date(2026, 6, 10, 14, 30, 0, 0, loc)
		cases := []struct {
			rng   string
			start time.Time
			size  string
		}{
			{"", now.AddDate(0, 0, -7), "day"},
			{"24h", now.Add(-24 * time.Hour), "hour"},
			{"7d", now.AddDate(0, 0, -7), "day"},
			{"30d", now.AddDate(0, 0, -30), "day"},
			{"90d", now.AddDate(0, 0, -90), "week"},
			{"all", time.Time{}, "week"},
		}
		for _, c := range cases {
			s, e, size, err := Range(now, loc, c.rng, "", "", "auto")
			if err != nil {
				t.Fatalf("%s %s: %v", name, c.rng, err)
			}
			if !s.Equal(c.start) || !e.Equal(now) || size != c.size {
				t.Errorf("%s %q: %v %v %s, want %v %v %s", name, c.rng, s, e, size, c.start, now, c.size)
			}
			if !s.IsZero() && buckets(s, e, size) > maxBuckets {
				t.Errorf("%s %s: %d buckets", name, c.rng, buckets(s, e, size))
			}
		}
	}
	if _, _, _, err := Range(time.Now(), time.UTC, "1y", "", "", ""); err == nil {
		t.Error("unknown range accepted")
	}
	if _, _, _, err := Range(time.Now(), time.UTC, "7d", "", "", "month"); err == nil {
		t.Error("unknown bucket accepted")
	}
	if _, _, size, _ := Range(time.Now(), nil, "90d", "", "", "hour"); size != "hour" {
		t.Error("explicit bucket not kept")
	}
}

func TestRangeDatesAndTimes(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	for _, name := range []string{"Asia/Tokyo", "America/Los_Angeles"} { // east and west of UTC
		loc := mustLoc(t, name)
		s, e, size, err := Range(now, loc, "7d", "2026-12-01", "2026-12-03", "")
		if err != nil {
			t.Fatal(err)
		}
		if !s.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, loc)) || !e.Equal(time.Date(2026, 12, 4, 0, 0, 0, 0, loc)) {
			t.Errorf("%s dates: %v %v", name, s, e)
		}
		// three days are 72 hours, more than 62: auto gives days
		if size != "day" || buckets(s, e, size) != 3 {
			t.Errorf("%s dates: size %s, %d buckets", name, size, buckets(s, e, size))
		}
		s, e, size, err = Range(now, loc, "", "2026-12-01T09:30", "2026-12-01T18:00", "auto")
		if err != nil || !s.Equal(time.Date(2026, 12, 1, 9, 30, 0, 0, loc)) || !e.Equal(time.Date(2026, 12, 1, 18, 0, 0, 0, loc)) || size != "hour" {
			t.Errorf("%s local times: %v %v %s %v", name, s, e, size, err)
		}
		s, e, _, err = Range(now, loc, "", "2026-12-01T09:30:00+01:00", "2026-12-02T09:30:00Z", "")
		if err != nil || !s.Equal(time.Date(2026, 12, 1, 8, 30, 0, 0, time.UTC)) || !e.Equal(time.Date(2026, 12, 2, 9, 30, 0, 0, time.UTC)) {
			t.Errorf("%s RFC 3339: %v %v %v", name, s, e, err)
		}
		if s.Location() != loc {
			t.Errorf("%s: start not in the zone", name)
		}
		// only from: up to now
		s, e, _, err = Range(now, loc, "", "2026-12-01", "", "")
		if err != nil || !e.Equal(now) || !s.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, loc)) {
			t.Errorf("%s from only: %v %v %v", name, s, e, err)
		}
		// only to: from the first run
		s, _, size, err = Range(now, loc, "", "", "2026-12-01", "auto")
		if err != nil || !s.IsZero() || size != "week" {
			t.Errorf("%s to only: %v %s %v", name, s, size, err)
		}
	}
	for _, c := range [][2]string{
		{"2026-12-03", "2026-12-01"},
		{"2026-12-01T10:00:00Z", "2026-12-01T09:00:00Z"},
		{"2026-12-01T10:00:00Z", "2026-12-01T10:00:00Z"},
		{"yesterday", ""},
		{"", "2026-13-01"},
	} {
		if _, _, _, err := Range(now, time.UTC, "", c[0], c[1], ""); err == nil {
			t.Errorf("from %q to %q accepted", c[0], c[1])
		}
	}
}

func TestRangeDaylightSaving(t *testing.T) {
	// Clocks go back on 1 November 2026 in New York and on 25 October 2026 in Berlin.
	for _, c := range []struct {
		zone string
		now  time.Time
	}{
		{"America/New_York", time.Date(2026, 11, 3, 12, 0, 0, 0, mustLoc(t, "America/New_York"))},
		{"Europe/Berlin", time.Date(2026, 10, 27, 12, 0, 0, 0, mustLoc(t, "Europe/Berlin"))},
	} {
		loc := mustLoc(t, c.zone)
		s, e, size, err := Range(c.now, loc, "7d", "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		if s.Hour() != 12 || e.Sub(s) != 169*time.Hour || size != "day" || buckets(s, e, size) != 8 {
			t.Errorf("%s 7d: %v %v %v %s %d", c.zone, s, e, e.Sub(s), size, buckets(s, e, size))
		}
		// a date range over the change keeps whole days: three days, one of them 25 hours
		from := c.now.AddDate(0, 0, -3).Format("2006-01-02")
		to := c.now.AddDate(0, 0, -1).Format("2006-01-02")
		s, e, size, err = Range(c.now, loc, "", from, to, "auto")
		if err != nil || s.Hour() != 0 || e.Hour() != 0 || e.Sub(s) != 73*time.Hour || size != "day" || buckets(s, e, size) != 3 {
			t.Errorf("%s dates %s..%s: %v %v %s %v", c.zone, from, to, s, e, size, err)
		}
		if n := buckets(s, e, "hour"); n != 73 {
			t.Errorf("%s: %d hours", c.zone, n)
		}
	}
}

func TestAutoAtMost62(t *testing.T) {
	loc := mustLoc(t, "Europe/Berlin")
	now := time.Date(2026, 12, 5, 23, 59, 0, 0, loc)
	// every span from one minute to 61 weeks, at irregular steps and start times
	for d := time.Minute; d <= 61*7*24*time.Hour; d += 97 * time.Minute {
		s := now.Add(-d)
		start, end, size, err := Range(now, loc, "", s.Format(time.RFC3339), now.Format(time.RFC3339), "auto")
		if err != nil {
			t.Fatal(err)
		}
		if n := buckets(start, end, size); n > maxBuckets {
			t.Fatalf("span %v: %s gives %d buckets", d, size, n)
		}
	}
}
