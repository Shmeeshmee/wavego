package core

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestTicketRef: the Jira key when set, else #<number> (v2.15 J3).
func TestTicketRef(t *testing.T) {
	if got := (Ticket{Number: 12}).Ref(); got != "#12" {
		t.Errorf("github ref %q", got)
	}
	if got := (Ticket{Number: 10042, Key: "APP-12", Source: TicketSourceJira}).Ref(); got != "APP-12" {
		t.Errorf("jira ref %q", got)
	}
}

// TestTicketKeyJSON: a GitHub ticket's file has no key nor source; a Jira one keeps both.
func TestTicketKeyJSON(t *testing.T) {
	b, err := json.Marshal(Ticket{Number: 12})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), `"key"`) || strings.Contains(string(b), `"source"`) {
		t.Errorf("github ticket %s", b)
	}
	b, err = json.Marshal(Ticket{Number: 10042, Key: "APP-12", Source: TicketSourceJira})
	if err != nil {
		t.Fatal(err)
	}
	var back Ticket
	if err := json.Unmarshal(b, &back); err != nil || back.Key != "APP-12" || back.Source != "jira" {
		t.Errorf("round trip %s: %+v %v", b, back, err)
	}
	if (Issue{Key: "APP-12"}).Key != "APP-12" {
		t.Error("Issue.Key")
	}
}

type linkCloser struct{}

func (linkCloser) LinkPR(int, string, string) error { return nil }
func (linkCloser) CloseDone(int) (string, error)    { return "Done", nil }

// TestOptionalForgeInterfaces: PRLinker and TicketCloser have the signatures of INTERFACES §2.
func TestOptionalForgeInterfaces(t *testing.T) {
	var x any = linkCloser{}
	if _, ok := x.(PRLinker); !ok {
		t.Error("not a PRLinker")
	}
	c, ok := x.(TicketCloser)
	if !ok {
		t.Fatal("not a TicketCloser")
	}
	if s, err := c.CloseDone(1); s != "Done" || err != nil {
		t.Error(s, err)
	}
}
