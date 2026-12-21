package mcp

import (
	"reflect"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/flow"
)

// A create's answer carries each plan's shared-file notes and skipped tokens (v2.26 SPEC S1, S2).
func TestCreateResultSharedAndSkipped(t *testing.T) {
	out := flow.CreateOut{
		Lanes: flow.Lanes{Lanes: [][]string{{"a", "b"}}, Deps: map[string][]string{},
			Shared: map[string][]string{"b": {"also changes docs/X.md with a (merged at its land)"}}},
		Skipped: map[string][]string{"a": {"Dockerfile.dev"}},
	}
	res := CreateResult("/r", []string{"a", "b"}, out, true)
	if !reflect.DeepEqual(res.Plans[1].Shared, out.Lanes.Shared["b"]) || res.Plans[0].Shared != nil {
		t.Errorf("shared: %+v", res.Plans)
	}
	if !reflect.DeepEqual(res.Plans[0].Skipped, []string{"Dockerfile.dev"}) || res.Plans[1].Skipped != nil {
		t.Errorf("skipped: %+v", res.Plans)
	}
}
