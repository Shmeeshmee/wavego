package sched

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// warnPublisher is a publisher that keeps a warning for each open, as pr.Warner does for failed marks.
type warnPublisher struct {
	*fakePublisher
	kept []string
}

func (p *warnPublisher) Open(r core.PRRequest) (core.PRResult, error) {
	res, err := p.fakePublisher.Open(r)
	p.kept = append(p.kept, "marking the files of "+res.URL+" viewed failed")
	return res, err
}

func (p *warnPublisher) Warnings() []string { k := p.kept; p.kept = nil; return k }

func warningTexts(w *world) []string {
	var out []string
	for _, e := range w.events() {
		var d core.WarningData
		if e.Type == core.EvWarning && e.Decode(&d) == nil {
			out = append(out, d.Text)
		}
	}
	return out
}

// v2.22 SPEC V1: marks that failed on the run's pull request reach the run's report as warnings.
func TestPlanPRReportsMarkWarnings(t *testing.T) {
	w, _ := sizeWorld(t, 0, fourBatches)
	wp := &warnPublisher{fakePublisher: w.pub}
	tune := w.tune
	w.tune = func(d *Deps) { tune(d); d.Publisher = wp }
	runSized(t, w, core.PRPlan)
	n := 0
	for _, txt := range warningTexts(w) {
		if strings.Contains(txt, "viewed failed") {
			n++
		}
	}
	if n != len(w.pub.reqs) || n == 0 {
		t.Errorf("%d mark warnings for %d opens: %v", n, len(w.pub.reqs), warningTexts(w))
	}
}
