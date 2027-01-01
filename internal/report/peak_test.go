package report

import (
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestPeakAtTheCapIsALowerBound(t *testing.T) {
	plain := Peak(core.SessionState{PeakBytes: 8 << 30})
	if got := Peak(core.SessionState{PeakBytes: 8 << 30, PeakCapped: true}); got != "at least "+plain {
		t.Errorf("capped %q, plain %q", got, plain)
	}
	if got := Peak(core.SessionState{PeakCapped: true}); got != Bytes(0) {
		t.Errorf("no peak %q", got)
	}
}
