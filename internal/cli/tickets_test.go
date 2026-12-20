package cli

import (
	"strings"
	"testing"
)

// TestTicketsGroup: the tickets group lists its subcommands and shows in wavego --help. Every subcommand is built now (poll and list by 1.2, timer by 1.5), so no stub is left to check here.
func TestTicketsGroup(t *testing.T) {
	if out, _, code := run(t, "tickets"); code != 0 || !strings.Contains(out, "poll") || !strings.Contains(out, "timer") {
		t.Errorf("tickets: code %d, %q", code, out)
	}
	if out, _, _ := run(t, "--help"); !strings.Contains(out, "\n  tickets ") {
		t.Errorf("tickets does not show in wavego --help:\n%s", out)
	}
}
