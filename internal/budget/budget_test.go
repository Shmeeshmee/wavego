package budget

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestOver: past budget × margin and not at it; margin 0 never wraps up, nor does a budget of no turns.
func TestOver(t *testing.T) {
	b := Budget{Turns: 40, Source: SourceEstimate, Basis: 12}
	for _, c := range []struct {
		turns  int
		margin float64
		want   bool
	}{
		{60, 1.5, false}, {61, 1.5, true}, {40, 1.5, false}, {0, 1.5, false}, {1000, 1.5, true},
		{0, 0, false}, {61, 0, false}, {1000, 0, false},
		{44, 1.1, false}, {45, 1.1, true},
	} {
		if got := Over(c.turns, b, c.margin); got != c.want {
			t.Errorf("Over(%d, 40, %v) = %v, want %v", c.turns, c.margin, got, c.want)
		}
	}
	if Over(1000, Budget{}, 1.5) {
		t.Error("a budget of no turns was passed")
	}
}

// TestWrapUpPrompt: the prompt is the text of SPEC B2.
func TestWrapUpPrompt(t *testing.T) {
	for _, s := range []string{"You are past this package's turn budget.", "STATUS: stopped", "integration: notes, one per line", "Do not start new work."} {
		if !strings.Contains(WrapUpPrompt, s) {
			t.Errorf("WrapUpPrompt lacks %q", s)
		}
	}
}

// TestStubs: the functions later packages write compile with their contract signatures and return zero values.
func TestStubs(t *testing.T) {
	if b := Estimate(core.Package{ID: "1.1"}, &core.Plan{}, "p", 1000, []Sample{{Project: "p", Turns: 30}}); b != (Budget{}) {
		t.Errorf("Estimate = %+v", b)
	}
	if u := Used([]string{"a.go"}, "/w", "/r", []ToolInput{{Name: "Read"}}, ""); u.Used != nil || u.Unused != nil {
		t.Errorf("Used = %+v", u)
	}
	if m := UnusedReads("p", nil, map[core.PackageID][]string{"1.1": {"a.go"}}); m != nil {
		t.Errorf("UnusedReads = %v", m)
	}
}
