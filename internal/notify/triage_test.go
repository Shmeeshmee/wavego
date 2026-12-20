package notify

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// TestTextWithTriage: a finished triage adds "stopped: <kind>; <next step>"; one that did not finish says
// so; none or a running one adds nothing (golden file text-triage).
func TestTextWithTriage(t *testing.T) {
	m := msg
	m.Kind, m.Status, m.Reason = "stopped", "stopped", "1.2 failed"
	m.Triage = &core.TriageState{Done: true, Finished: true, Kind: "code error",
		Next: "Fix this first: pass the missing argument.", Confidence: "high", CostUSD: 0.42}
	got := Text(m)
	p := filepath.Join("testdata", "text-triage.golden")
	if *update {
		if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil || string(want) != got {
		t.Fatalf("%v\n--- got\n%s\n--- want\n%s", err, got, want)
	}
	if !strings.HasSuffix(got, "\nstopped: code error; Fix this first: pass the missing argument.") {
		t.Errorf("text %q", got)
	}

	m.Triage = &core.TriageState{Done: true}
	if got := Text(m); !strings.HasSuffix(got, "\n1.2 failed\ntriage did not finish") {
		t.Errorf("not finished: %q", got)
	}
	for _, tr := range []*core.TriageState{nil, {Session: "s"}} {
		m.Triage = tr
		if got := Text(m); strings.Contains(got, "triage") || strings.Contains(got, "code error") {
			t.Errorf("no triage: %q", got)
		}
	}
	if got := TriageText("interrupted", &core.TriageState{Done: true, Finished: true}); got != "interrupted: unknown" {
		t.Errorf("%q", got)
	}
}
