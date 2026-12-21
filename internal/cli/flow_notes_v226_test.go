package cli

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/mcp"
)

// The dry run's text prints the shared-file notes and the skipped tokens (v2.26 SPEC S1, S2).
func TestPrintFlowCreateNotes(t *testing.T) {
	r := mcp.FlowCreateOut{DryRun: true, Target: "main", Lanes: [][]string{{"a", "b"}}, Plans: []mcp.FlowPlanOut{
		{Plan: "a", Skipped: []string{"Dockerfile.dev", "make"}},
		{Plan: "b", Shared: []string{"also changes docs/X.md with a (merged at its land)"}},
	}}
	for _, print := range []func(*strings.Builder){
		func(b *strings.Builder) { printFlowCreate(b, r) },
		func(b *strings.Builder) { printFlowAdd(b, r) },
	} {
		var b strings.Builder
		print(&b)
		for _, want := range []string{"  b also changes docs/X.md with a (merged at its land)\n", "  a: not read as paths: Dockerfile.dev, make\n"} {
			if !strings.Contains(b.String(), want) {
				t.Errorf("missing %q in:\n%s", want, b.String())
			}
		}
	}
}
