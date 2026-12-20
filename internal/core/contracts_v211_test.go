package core

import "testing"

func init() { v12Events[EvRunCheckout] = true }

// TestV211RunCheckoutEvent: run.checkout is listed once and carries {path, created, shared}.
func TestV211RunCheckoutEvent(t *testing.T) {
	n := 0
	for _, e := range EventTypes {
		if e == EvRunCheckout {
			n++
		}
	}
	if n != 1 || EvRunCheckout != "run.checkout" {
		t.Fatalf("run.checkout listed %d times", n)
	}
	e := ev(1, EvRunCheckout, 0, "", RunCheckoutData{Path: "/r/proj-x-run", Created: true})
	if string(e.Data) != `{"path":"/r/proj-x-run","created":true,"shared":false}` {
		t.Fatalf("data %s", e.Data)
	}
}

// TestFoldRunCheckout: the fold keeps the last run.checkout; a run without it reads as the main checkout, shared.
func TestFoldRunCheckout(t *testing.T) {
	st := started()
	var sd RunStartedData
	if err := st.Decode(&sd); err != nil {
		t.Fatal(err)
	}
	s := Fold([]Event{st})
	if s.Checkout != (CheckoutState{Path: sd.Repo, Shared: true}) || sd.Repo == "" {
		t.Fatalf("without the event: %+v (repo %q)", s.Checkout, sd.Repo)
	}
	events := []Event{st, ev(1, EvRunCheckout, 0, "", RunCheckoutData{Path: "/r/proj-x-run", Created: true})}
	s = Fold(events)
	if s.Checkout != (CheckoutState{Path: "/r/proj-x-run"}) {
		t.Fatalf("with the event: %+v", s.Checkout)
	}
	// A resume starts again and says its checkout again; the last one wins, and run.started alone keeps it.
	events = append(events, ev(2, EvRunStarted, 0, "", sd))
	if s = Fold(events); s.Checkout.Path != "/r/proj-x-run" {
		t.Fatalf("after a second run.started: %+v", s.Checkout)
	}
	events = append(events, ev(3, EvRunCheckout, 0, "", RunCheckoutData{Path: sd.Repo, Shared: true}))
	if s = Fold(events); s.Checkout != (CheckoutState{Path: sd.Repo, Shared: true}) {
		t.Fatalf("shared: %+v", s.Checkout)
	}
}
