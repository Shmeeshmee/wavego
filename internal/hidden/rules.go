package hidden

import (
	"errors"
	"fmt"
	"strconv"
	"time"
)

// The rules of v2.28 SPEC S1: what may be removed, and what shows whatever the file says. The page and the
// chat tool wave_tidy both follow them. Statuses and kinds are the words of internal/core and internal/flow.

// RunActive says whether a run of this status goes on or is yet to start.
func RunActive(status string) bool {
	return status == "running" || status == "draining" || status == "waiting"
}

// FlowActive says whether a flow of this status still starts or lands plans.
func FlowActive(status string) bool { return status == "running" || status == "stopping" }

// RunRule is nil when a run of this status may be removed, else says why not.
func RunRule(status string) error {
	if RunActive(status) {
		return fmt.Errorf("the run is %s; it can be removed once it has ended", status)
	}
	return nil
}

// FlowRule is nil when a flow of this status may be removed, else says why not.
func FlowRule(status string) error {
	if FlowActive(status) {
		return fmt.Errorf("the flow is %s; it can be removed once it has stopped or finished", status)
	}
	return nil
}

// PlanRule is nil when a stored plan may be removed from the board, else says why not. run is a run of the
// plan that is active (RunActive), "" when it has none.
func PlanRule(run string) error {
	if run != "" {
		return fmt.Errorf("its run %s has not ended; the plan can be removed after it", run)
	}
	return nil
}

// QuestionRule is nil when a question of this kind (core.QuestionKind) may be removed, else says why not.
func QuestionRule(kind string) error {
	switch kind {
	case "ticket", "default", "stopped":
		return nil
	case "package":
		return errors.New("a package waits for the answer to this question; answer it instead")
	case "flow":
		return errors.New("a flow waits for the answer to this question; answer it instead")
	}
	return fmt.Errorf("a question of kind %q cannot be removed", kind)
}

// TicketRule is nil when a ticket in this state (core.TicketState) may be removed, else says why not.
func TicketRule(state string) error {
	if state == "running" || state == "merging" {
		return fmt.Errorf("the ticket is %s; it can be removed once that has ended", state)
	}
	return nil
}

// TicketID is the Item.ID of a ticket: "github:19", or "jira:APP-12" with its key. Without a source a key
// says Jira, as in a ticket written before the source was kept, and a number GitHub.
func TicketID(source string, number int, key string) string {
	switch {
	case source != "":
	case key != "":
		source = "jira"
	default:
		source = "github"
	}
	if key != "" {
		return source + ":" + key
	}
	return source + ":" + strconv.Itoa(number)
}

// HidesRun reports whether the run is left out of the board: removed, and not active.
func (s Set) HidesRun(id, status string) bool {
	return !RunActive(status) && s.Has(Item{Kind: Run, ID: id})
}

// HidesFlow reports whether the flow is left out of the board: removed, and not active.
func (s Set) HidesFlow(id, status string) bool {
	return !FlowActive(status) && s.Has(Item{Kind: Flow, ID: id})
}

// HidesTicket reports whether the ticket (id: TicketID) is left out of the board: removed, and not worked on now.
func (s Set) HidesTicket(project, id, state string) bool {
	return TicketRule(state) == nil && s.Has(Item{Kind: Ticket, Project: project, ID: id})
}

// HidesPlan reports whether a stored plan is left out of the board: removed, with no active run (run, as in
// PlanRule), and not put again (put, when it was stored last) since.
func (s Set) HidesPlan(project, name, run string, put time.Time) bool {
	at, ok := s.At(Item{Kind: Plan, Project: project, ID: name})
	return ok && run == "" && !put.After(at)
}

// Marks is what Remove needs of a Store.
type Marks interface {
	Hide(now time.Time, by string, items ...Entry) error
	Restore(items ...Item) error
}

// Remove hides the entries at now. Use it instead of Hide: Hide keeps the first time of a mark, and a plan put
// again after that time would go on showing; Remove renews the marks of plans.
func Remove(m Marks, now time.Time, by string, items ...Entry) error {
	var plans []Item
	for _, e := range items {
		if e.Kind == Plan {
			plans = append(plans, e.Item)
		}
	}
	if len(plans) > 0 {
		if err := m.Restore(plans...); err != nil {
			return err
		}
	}
	return m.Hide(now, by, items...)
}
