package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/sched"
)

// TestV214RunBaseFromReachRun: --base and --from reach the run's options; without them both stay empty.
func TestV214RunBaseFromReachRun(t *testing.T) {
	got, _ := captureRunCmd(t)
	_, errOut, code := run(t, "run", "store:p", "--all", "--detach", "--pr", "plan", "--base", "flow/x", "--from", "origin/flow/x")
	if code != 0 || got.Options.Base != "flow/x" || got.Options.From != "origin/flow/x" || !got.Detach {
		t.Fatalf("exit %d %+v: %s", code, got, errOut)
	}
	*got = runRequest{}
	if _, errOut, code = run(t, "run", "p", "--all"); code != 0 || got.Options.Base != "" || got.Options.From != "" {
		t.Fatalf("no flags: exit %d %+v: %s", code, got, errOut)
	}
}

// TestV214RunBaseFromRefusedWithAfter: --base or --from with --after is a usage error, before the run starts.
func TestV214RunBaseFromRefusedWithAfter(t *testing.T) {
	got, _ := captureRunCmd(t)
	for _, flag := range [][]string{{"--base", "x"}, {"--from", "origin/x"}} {
		args := append([]string{"run", "p", "--all", "--after", "y"}, flag...)
		_, errOut, code := run(t, args...)
		if code != core.ExitUsage || !strings.Contains(errOut, "with --after") || got.Options.PlanDir != "" {
			t.Errorf("%v: exit %d %+v: %s", flag, code, got, errOut)
		}
	}
}

// TestV214PrepareOnBase: a stored plan leaves its branch to the run (made from --from); a plan folder's
// --prepare is refused with --base or --from; without them --prepare is untouched.
func TestV214PrepareOnBase(t *testing.T) {
	o := sched.Options{Prepare: true, Base: "x", Source: memPlan{name: "p"}}
	if err := prepareOnBase(&o); err != nil || o.Prepare {
		t.Errorf("stored plan: %v, prepare %v", err, o.Prepare)
	}
	o = sched.Options{Prepare: true, From: "origin/x", Source: plan.RepoDir(t.TempDir(), "docs/p")}
	var u *core.UsageError
	if err := prepareOnBase(&o); !errors.As(err, &u) || !strings.Contains(err.Error(), "--prepare") {
		t.Errorf("plan folder: %v", err)
	}
	o = sched.Options{Prepare: true}
	if err := prepareOnBase(&o); err != nil || !o.Prepare {
		t.Errorf("no flags: %v, prepare %v", err, o.Prepare)
	}
}
