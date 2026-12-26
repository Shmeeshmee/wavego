package flow

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The types of Event (SPEC F3, F4).
const (
	EventCreated    = "flow.created"
	EventStarted    = "plan.started"
	EventRunEnded   = "plan.run_ended"
	EventLanding    = "plan.landing"
	EventMerged     = "plan.merged"
	EventStuck      = "plan.stuck"
	EventSkipped    = "plan.skipped"
	EventAnswered   = "plan.answered"
	EventStopping   = "flow.stopping"
	EventStopped    = "flow.stopped"
	EventFinished   = "flow.finished"
	EventPR         = "flow.pr"
	EventSupervisor = "supervisor.started"
	EventAdded      = "plan.added" // a plan added to the end of a running flow (SPEC G2)
)

// What a plan.stuck event says got stuck (its data's "cause").
const (
	StuckRun  = "run"  // the run stopped; the run's own stopped question stands for it
	StuckLand = "land" // the land did not merge; a flow question asks the owner (SPEC F4)
)

// eventData is the data of every event; each type uses some of its fields:
//
//	plan.started        run
//	plan.run_ended      run, status (the run's), reason, pr, pr_url, pr_urls
//	plan.landing        land, pr, pr_url, prs, pr_urls, note
//	plan.stuck          cause (run | land), or kind (run | land | start) and question; reason, todo, run, land, pr, pr_url, prs, pr_urls
//	plan.merged         land, pr, pr_url, prs, pr_urls
//	plan.answered       text (or answer), verdict, by
//	flow.pr             pr_url (or url)
//	supervisor.started  pid
//	plan.added          deps, why (the plans the added plan waits for; supervise.go)
//
// A field left out keeps what the plan had.
type eventData struct {
	Run    string `json:"run,omitempty"`
	Land   string `json:"land,omitempty"`
	Status string `json:"status,omitempty"`
	Cause  string `json:"cause,omitempty"`
	Reason string `json:"reason,omitempty"`
	Todo   string `json:"todo,omitempty"`
	PR     int    `json:"pr,omitempty"`
	PRURL  string `json:"pr_url,omitempty"`
	// PRs and PRURLs: the parts of a run that opened several pull requests, in stack order (v2.22 SPEC S2);
	// PR and PRURL are then the first. Events written before them, and of a run with one, have neither.
	PRs     []int    `json:"prs,omitempty"`
	PRURLs  []string `json:"pr_urls,omitempty"`
	Text    string   `json:"text,omitempty"`
	Verdict string   `json:"verdict,omitempty"`
	By      string   `json:"by,omitempty"`
	PID     int      `json:"pid,omitempty"`
	Note    string   `json:"note,omitempty"` // plan.landing: the owner's note given to that land (SPEC N2)

	// The keys the supervisor (supervise.go) writes for the same facts.
	Kind     string `json:"kind,omitempty"`     // plan.stuck: run | land | start
	Question string `json:"question,omitempty"` // plan.stuck: the flow question's id
	Answer   string `json:"answer,omitempty"`   // plan.answered: the text
	URL      string `json:"url,omitempty"`      // flow.pr: the pull request's address
}

// QuestionID is the id of a flow question: f:<flow>:<plan> (SPEC F4).
func QuestionID(flow, plan string) string { return "f:" + flow + ":" + plan }

// IsSkip reports whether an answer to a flow question skips the plan: the text "skip" or the verdict
// overrule (SPEC F4). Anything else queues the land again.
func IsSkip(text, verdict string) bool {
	return verdict == core.OverruleVerdict || strings.EqualFold(strings.TrimSpace(text), "skip")
}

// NoteLimit is the most characters a note for a land may have (SPEC N1).
const NoteLimit = 2000

// NoteOf is the note an answer to a flow question gives the land it queues again (SPEC N2): its text, trimmed,
// unless the answer skips, is "retry", is empty or is the verdict confirm, which land again with no note.
func NoteOf(text, verdict string) string {
	t := strings.TrimSpace(text)
	if IsSkip(t, verdict) || verdict == core.ConfirmVerdict || strings.EqualFold(t, "retry") {
		return ""
	}
	return t
}

// Fold is the state the events leave a flow in, from its Meta: every plan waiting and the flow running before
// the first event. Events of an unknown type or for a plan not in the flow are passed over, and events that
// do not apply to a plan's state (an answer to no question) change nothing.
func Fold(m Meta, events []Event) State {
	st := State{Meta: m, Status: FlowRunning, Plans: make([]PlanState, len(m.Plans))}
	at := make(map[string]int, len(m.Plans))
	for i, name := range m.Plans {
		st.Plans[i] = PlanState{Name: name, State: PlanWaiting}
		at[name] = i
	}
	for _, e := range events {
		var d eventData
		if len(e.Data) > 0 {
			_ = json.Unmarshal(e.Data, &d) // a data that does not decode adds nothing
		}
		if d.PRURL == "" && e.Type == EventPR {
			d.PRURL = d.URL
		}
		if d.Text == "" {
			d.Text = d.Answer
		}
		switch e.Type {
		case EventCreated:
		case EventAdded:
			if _, ok := at[e.Plan]; ok || e.Plan == "" {
				continue
			}
			at[e.Plan] = len(st.Plans)
			st.Plans = append(st.Plans, PlanState{Name: e.Plan, State: PlanWaiting})
			st.Meta.Plans = append(append([]string(nil), st.Meta.Plans...), e.Plan)
		case EventSupervisor:
			st.PID, st.Started = d.PID, e.Time
			if st.Status == FlowStopped || st.Status == FlowStopping {
				st.Status = FlowRunning // resumed (SPEC F3 step 6)
				st.Ended = time.Time{}
			}
		case EventStopping:
			if st.Status == FlowRunning {
				st.Status = FlowStopping
			}
		case EventStopped:
			if st.Status != FlowFinished {
				st.Status, st.Ended = FlowStopped, e.Time
			}
		case EventFinished:
			st.Status, st.Ended = FlowFinished, e.Time
		case EventPR:
			if d.PRURL != "" {
				st.PRURL = d.PRURL
			}
		default:
			i, ok := at[e.Plan]
			if !ok {
				continue
			}
			foldPlan(&st.Plans[i], m.ID, e.Type, d)
		}
	}
	return st
}

// foldPlan applies one plan event to p.
func foldPlan(p *PlanState, flow, typ string, d eventData) {
	keep := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	pr := func() {
		if d.PR != 0 {
			p.PR, p.PRs = d.PR, append([]int(nil), d.PRs...)
		}
		if d.PRURL != "" {
			p.PRURL, p.PRURLs = d.PRURL, append([]string(nil), d.PRURLs...)
		}
	}
	clear := func() { p.Reason, p.Todo, p.Question = "", "", "" }
	switch typ {
	case EventStarted:
		p.State = PlanRunning
		keep(&p.Run, d.Run)
		p.Land, p.PR, p.PRURL, p.Note, p.PRs, p.PRURLs = "", 0, "", "", nil, nil
		clear()
	case EventRunEnded:
		keep(&p.Run, d.Run)
		pr()
		switch {
		case d.Status == string(core.RunFinished) && (p.PR != 0 || p.PRURL != ""):
			p.State, p.Land, p.Note = PlanLanding, "", "" // the land is queued (SPEC F3 step 2)
			clear()
		case d.Status == string(core.RunFinished):
			p.State = PlanMerged // nothing to merge
			clear()
		default:
			p.State = PlanStuck
			clear()
			p.Reason = "the run stopped"
			if d.Reason != "" {
				p.Reason += ": " + d.Reason
			}
		}
	case EventLanding:
		p.State = PlanLanding
		p.Land = d.Land
		keep(&p.Note, d.Note)
		pr()
		clear()
	case EventMerged:
		p.State = PlanMerged
		pr()
		clear()
	case EventStuck:
		cause := d.Cause
		if cause == "" {
			cause = d.Kind
		}
		if cause == "" && (p.State == PlanLanding || d.Land != "") {
			cause = StuckLand
		}
		p.State = PlanStuck
		keep(&p.Run, d.Run)
		keep(&p.Land, d.Land)
		pr()
		p.Reason, p.Todo, p.Question = d.Reason, d.Todo, ""
		if cause == StuckLand || cause == stuckStart || d.Question != "" {
			p.Question = QuestionID(flow, p.Name) // a run that did not start is asked about too (supervise.go)
		}
	case EventSkipped:
		p.State = PlanSkipped
		clear()
	case EventAnswered:
		if p.State != PlanStuck || p.Question == "" {
			return
		}
		clear()
		if IsSkip(d.Text, d.Verdict) {
			p.State = PlanSkipped // the pull request is left open
		} else {
			p.State, p.Land = PlanLanding, "" // the land is queued again
			p.Note = NoteOf(d.Text, d.Verdict)
		}
	}
}
