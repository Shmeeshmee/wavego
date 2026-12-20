package core

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// TestTicketEvents: the ten ticket events of the store, each once, outside a run's EventTypes, with their data.
func TestTicketEvents(t *testing.T) {
	want := []string{"ticket.picked", "ticket.ignored", "ticket.planned", "ticket.question", "ticket.started",
		"ticket.review", "ticket.blocked", "ticket.merging", "ticket.merged", "ticket.dropped"}
	if !slices.Equal(TicketEventTypes, want) {
		t.Fatalf("TicketEventTypes %q, want %q", TicketEventTypes, want)
	}
	for _, typ := range TicketEventTypes {
		if slices.Contains(EventTypes, typ) {
			t.Errorf("%s is in a run's EventTypes", typ)
		}
	}
	e := NewEvent(EventTicketReview, TicketEventData{Repo: "/r", Number: 7, State: TicketReview, Run: "x", PR: 12})
	if s := string(e.Data); s != `{"repo":"/r","number":7,"state":"review","run":"x","pr":12}` {
		t.Errorf("data %s", s)
	}
	var d TicketEventData
	if err := e.Decode(&d); err != nil || d.PR != 12 || d.State != TicketReview {
		t.Errorf("decode %+v %v", d, err)
	}
}

// TestTicketJSON: a ticket keeps its fields through JSON, and an empty one writes only what is not optional.
func TestTicketJSON(t *testing.T) {
	b, err := json.Marshal(Ticket{Number: 3, State: TicketPicked})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"repo"`, `"number":3`, `"title"`, `"url"`, `"labeled_by"`, `"merge"`, `"state":"picked"`, `"updated"`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("%s lacks %s", b, k)
		}
	}
	for _, k := range []string{"summary", "questions", "plan", "run", "after", `"pr"`, "cost_usd", "reason", "commented"} {
		if strings.Contains(string(b), k) {
			t.Errorf("%s has %s", b, k)
		}
	}
	for _, s := range TicketStates {
		if !s.Valid() {
			t.Errorf("%s not valid", s)
		}
	}
	if TicketState("x").Valid() || len(TicketStates) != 10 {
		t.Error("TicketStates")
	}
}
