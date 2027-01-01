package mcp

import (
	"slices"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestResumeMemPassed: wave_resume's mem reaches wavego resume as --mem, one per package.
func TestResumeMemPassed(t *testing.T) {
	e, fp := setupPlans(t)
	r := stoppedRun(t, e, fp, "")
	var args []string
	e.runner.OnFunc("/bin/wavego resume "+r.ID(), func(c core.Call) core.Response {
		args = c.Args
		return core.Response{}
	})
	if out, isErr := e.call(ToolResume, map[string]any{"run": r.ID(), "mem": []string{"1.1=16G", " ", "1.2=12G"}}); isErr {
		t.Fatal(out)
	}
	i := slices.Index(args, "--mem")
	if i < 0 || i+4 > len(args) || !slices.Equal(args[i:i+4], []string{"--mem", "1.1=16G", "--mem", "1.2=12G"}) {
		t.Errorf("args %q", args)
	}
}
