package config

import (
	"strings"
	"testing"
)

// TestTicketsStartRetries: tickets.start_retries is 3 by default, takes 0 or more, and refuses less.
func TestTicketsStartRetries(t *testing.T) {
	c := Default()
	if err := Parse(&c, ""); err != nil || c.Tickets.StartRetries != 3 {
		t.Fatalf("default start_retries %d, %v", c.Tickets.StartRetries, err)
	}
	for text, want := range map[string]int{"[tickets]\nstart_retries = 0\n": 0, "[tickets]\nstart_retries = 5\n": 5} {
		c := Default()
		if err := Parse(&c, text); err != nil || c.Tickets.StartRetries != want {
			t.Errorf("%q: %d, %v, want %d", text, c.Tickets.StartRetries, err, want)
		}
	}
	c = Default()
	if err := Parse(&c, "[tickets]\nstart_retries = -1\n"); err == nil || !strings.Contains(err.Error(), "tickets.start_retries = -1") {
		t.Errorf("start_retries = -1: %v", err)
	}
	found := false
	for _, s := range Settings(Default()) {
		if s.Key == "tickets.start_retries" {
			found = s.Value == "3" && !s.Editable
		}
	}
	if !found {
		t.Error("tickets.start_retries is not on the Settings page as 3, read only")
	}
}
