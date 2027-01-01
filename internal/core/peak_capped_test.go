package core

import "testing"

// TestPeakCappedFollowsTheHighestPeak: a peak is a lower bound only when the session with the highest one hit its cap.
func TestPeakCappedFollowsTheHighestPeak(t *testing.T) {
	const g = int64(1 << 30)
	for _, c := range []struct {
		name  string
		peaks []MemPeakData
		want  bool
	}{
		{"no cap hit", []MemPeakData{{CgroupBytes: 3 * g}}, false},
		{"cap hit", []MemPeakData{{CgroupBytes: 8 * g, CapHit: true}}, true},
		{"then a lower peak", []MemPeakData{{CgroupBytes: 8 * g, CapHit: true}, {CgroupBytes: 2 * g}}, true},
		{"then a higher one below a raised cap", []MemPeakData{{CgroupBytes: 8 * g, CapHit: true}, {CgroupBytes: 11 * g}}, false},
	} {
		evs := []Event{NewEvent(EvBatchStarted, BatchStartedData{Packages: []PackageID{"1.1"}})}
		for _, p := range c.peaks {
			evs = append(evs, NewEvent(EvSessionStarted, SessionStartedData{}), NewEvent(EvMemPeak, p))
		}
		for i := range evs {
			evs[i].Batch = 1
			if i > 0 {
				evs[i].Pkg = "1.1"
			}
		}
		st := Fold(evs)
		if p := st.Pkg("1.1"); p == nil || p.Session.PeakCapped != c.want {
			t.Errorf("%s: %+v, want capped %v", c.name, p, c.want)
		}
	}
}
