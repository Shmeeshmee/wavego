package filterq

import (
	"reflect"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestTypeKey: type takes open values like pkg: plain, negated and several, read, written back and toggled.
func TestTypeKey(t *testing.T) {
	cases := []struct {
		q    string
		want core.RunFilter
	}{
		{"type:docs", core.RunFilter{Types: []string{"docs"}}},
		{"-type:docs", core.RunFilter{Not: map[string][]string{"type": {"docs"}}}},
		{"type:docs,tests type:Wiring", core.RunFilter{Types: []string{"docs", "tests", "Wiring"}}},
		{"type:release-notes", core.RunFilter{Types: []string{"release-notes"}}},
	}
	for _, c := range cases {
		got, probs := Parse(c.q)
		if len(probs) != 0 || !reflect.DeepEqual(got, c.want) {
			t.Errorf("Parse(%q) = %+v, %v", c.q, got, probs)
		}
		back, probs := Parse(Format(got))
		if len(probs) != 0 || !reflect.DeepEqual(back, got) {
			t.Errorf("Parse(Format(%q)) = %+v", c.q, back)
		}
	}
	f := core.RunFilter{Packages: []string{"1.2"}, Types: []string{"docs", "fix"}, Classes: []string{"bare"},
		Not: map[string][]string{"type": {"tests"}}}
	if got := Format(f); got != "pkg:1.2 type:docs,fix -type:tests class:bare" {
		t.Errorf("Format = %q", got)
	}
	if _, probs := Parse("type:"); len(probs) != 1 {
		t.Errorf("an empty type has no problem: %v", probs)
	}
	for _, c := range []struct {
		q, value string
		neg      bool
		want     string
	}{
		{"", "docs", false, "type:docs"},
		{"type:docs", "docs", false, ""},
		{"type:docs,fix", "docs", false, "type:fix"},
		{"type:docs", "docs", true, "-type:docs"},
		{"-type:docs model:opus", "docs", true, "model:opus"},
		{"type:docs", "Docs", false, "type:docs type:Docs"},
	} {
		if got := Toggle(c.q, "type", c.value, c.neg); got != c.want {
			t.Errorf("Toggle(%q, type, %s, %v) = %q, want %q", c.q, c.value, c.neg, got, c.want)
		}
	}
}
