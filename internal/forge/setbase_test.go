package forge

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestSetBase shows the gh command of a re-point, that a refusal carries gh's message, and that nothing forces.
func TestSetBase(t *testing.T) {
	r, f := fake()
	if err := f.SetBase(12, "main"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(argsOf(t, r, "gh pr edit"), " "); got != "pr edit 12 --base main" {
		t.Errorf("args %q", got)
	}
	r.On("gh pr edit 13", core.Response{Stderr: "GraphQL: Proposed base branch was not found\n", Exit: 1})
	if err := f.SetBase(13, "gone"); err == nil || !strings.Contains(err.Error(), "base branch was not found") {
		t.Fatalf("refused: %v", err)
	}
	noForce(t, r)
}
