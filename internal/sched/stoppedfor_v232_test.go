package sched

import (
	"errors"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The reason of a run whose integration stopped is the report's STOPPED FOR: line, when it has one.
func TestV232StoppedForIsTheReason(t *testing.T) {
	for _, tc := range []struct{ name, report, want string }{
		{"with the line", "STATUS: stopped\nSTOPPED FOR: 1.1 and 1.2 change the same function",
			"1.1 and 1.2 change the same function"},
		{"without it", "STATUS: stopped", "the batch report has no STATUS: done line"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newRemoteWorld(t)
			w.launc.scripts["batch-1"] = func(sp core.SessionSpec) core.SessionResult {
				writeReport(sp, tc.report)
				return core.SessionResult{}
			}
			if err := w.wait(w.start(w.opts())); !errors.Is(err, core.ErrStopped) {
				t.Fatalf("run: %v\n%s", err, w.out.String())
			}
			if d := w.finished(t); d.Reason != "the integration of batch 1 failed: "+tc.want {
				t.Errorf("reason %q, want it to end with %q", d.Reason, tc.want)
			}
		})
	}
}
