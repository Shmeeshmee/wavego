package land

import (
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/landrule"
)

// TestKeepGoingOffWaits: land.keep_going_billing = false waits on the owner when CI cannot start, as
// land.ci_blocked = "wait" did, though ci_blocked says local (v2.14 SPEC B1).
func TestKeepGoingOffWaits(t *testing.T) {
	w := newWorld(t)
	off := false
	w.cfg.Land.CIBlocked, w.cfg.Land.KeepGoingBilling = "local", &off
	w.pr(3, "feat/demo", "main")
	w.decide(3, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
	blocked(w, 3, "make test\n")
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	f := w.final(id, 3)
	if f.Verdict != core.VerdictWaiting || f.Stage != core.StageCIBlocked {
		t.Fatalf("%+v", f)
	}
	if len(w.check.commands()) != 0 || len(w.forge.Merged) != 0 {
		t.Fatalf("ran %v, merged %v", w.check.commands(), w.forge.Merged)
	}
}
