package hidden_test

import (
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/hidden"
)

// TestRules goes through every status and kind the program has, so that the words here stay its words.
func TestRules(t *testing.T) {
	may := func(what string, err error, want bool) {
		t.Helper()
		if (err == nil) != want {
			t.Errorf("%s: %v, want removable %v", what, err, want)
		}
	}
	for status, want := range map[string]bool{core.RunRunning: false, core.RunDraining: false, core.RunWaiting: false,
		core.RunFinished: true, core.RunStopped: true, core.RunInterrupted: true, core.RunCancelled: true} {
		may("run "+status, hidden.RunRule(status), want)
	}
	for status, want := range map[string]bool{flow.FlowRunning: false, flow.FlowStopping: false, flow.FlowStopped: true, flow.FlowFinished: true} {
		may("flow "+status, hidden.FlowRule(status), want)
	}
	for kind, want := range map[core.QuestionKind]bool{core.QuestionPackage: false, core.QuestionFlow: false,
		core.QuestionTicket: true, core.QuestionDefault: true, core.QuestionStopped: true, "new": false} {
		may("question "+string(kind), hidden.QuestionRule(string(kind)), want)
	}
	may("plan", hidden.PlanRule(""), true)
	may("plan with a run", hidden.PlanRule("r1"), false)
}

func TestTicketID(t *testing.T) {
	for want, got := range map[string]string{
		"github:19":   hidden.TicketID("", 19, ""),
		"github:7":    hidden.TicketID(core.TicketSourceGitHub, 7, ""),
		"jira:APP-13": hidden.TicketID("", 10043, "APP-13"),
		"jira:APP-12": hidden.TicketID(core.TicketSourceJira, 10042, "APP-12"),
	} {
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

// TestActiveShows: a mark does nothing to what is active, nor to a plan put again, which can be removed again.
func TestActiveShows(t *testing.T) {
	st := hidden.Store{Home: t.TempDir()}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	plan := hidden.Entry{Item: hidden.Item{Kind: hidden.Plan, Project: "example-app", ID: "v1.2"}}
	remove := func(at time.Time) hidden.Set {
		t.Helper()
		if err := hidden.Remove(st, at, "page", plan,
			hidden.Entry{Item: hidden.Item{Kind: hidden.Run, ID: "r1"}}, hidden.Entry{Item: hidden.Item{Kind: hidden.Flow, ID: "f1"}}); err != nil {
			t.Fatal(err)
		}
		set, err := st.Load()
		if err != nil {
			t.Fatal(err)
		}
		return set
	}
	set := remove(now)
	if !set.HidesRun("r1", "stopped") || set.HidesRun("r1", "running") || set.HidesRun("r2", "stopped") {
		t.Error("runs")
	}
	if !set.HidesFlow("f1", "finished") || set.HidesFlow("f1", "running") {
		t.Error("flows")
	}
	before, after := now.Add(-time.Hour), now.Add(time.Hour)
	if !set.HidesPlan("example-app", "v1.2", "", before) || set.HidesPlan("example-app", "v1.2", "r1", before) ||
		set.HidesPlan("other", "v1.2", "", before) {
		t.Error("plans")
	}
	if set.HidesPlan("example-app", "v1.2", "", after) {
		t.Error("a plan put again stays removed")
	}
	set = remove(after.Add(time.Hour))
	if !set.HidesPlan("example-app", "v1.2", "", after) {
		t.Error("a plan put again cannot be removed again")
	}
	if at, _ := set.At(hidden.Item{Kind: hidden.Run, ID: "r1"}); !at.Equal(now) {
		t.Errorf("the run's mark moved to %s", at)
	}
}

// A ticket that is worked on cannot be removed, and shows when it was removed before.
func TestTicketRule(t *testing.T) {
	home := t.TempDir()
	st := hidden.Store{Home: home}
	it := hidden.Item{Kind: hidden.Ticket, Project: "example-app", ID: "github:19"}
	if err := st.Hide(time.Now(), "page", hidden.Entry{Item: it}); err != nil {
		t.Fatal(err)
	}
	set, err := st.Load()
	if err != nil {
		t.Fatal(err)
	}
	for state, ok := range map[string]bool{"question": true, "review": true, "merged": true, "running": false, "merging": false} {
		if got := hidden.TicketRule(state) == nil; got != ok {
			t.Errorf("TicketRule(%q): %v", state, got)
		}
		if got := set.HidesTicket("example-app", "github:19", state); got != ok {
			t.Errorf("HidesTicket in state %q: %v", state, got)
		}
	}
	if set.HidesTicket("other-app", "github:19", "merged") {
		t.Error("another project's ticket is hidden")
	}
}
