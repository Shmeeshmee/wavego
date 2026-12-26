package questions

import (
	"os"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestStoppedSaysWhatTheMergeStoppedFor: the question of a run whose merge stopped has the batch report's
// sentence once, whether or not the run's reason has it, and the report's path; so has the recorded answer.
func TestStoppedSaysWhatTheMergeStoppedFor(t *testing.T) {
	const q = "Should api.go keep the name of 1.1 or of 1.2?"
	w := newWorld(t)
	for prefix, reason := range map[string]string{"old": "the batch report has no STATUS: done line", "new": q} {
		r := w.newRun("/r/"+prefix, prefix, "1.1")
		in := core.IntegrationPkg(1)
		w.report(r, in)
		path := reportPath(r.Dir(), core.RunState{}, in)
		if err := os.WriteFile(path, []byte("STATUS: stopped\n- STOPPED FOR: "+q+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		w.emit(r, core.EvIntegrationStarted, 1, in, core.IntegrationStartedData{PreHead: "aaaa"})
		w.emit(r, core.EvIntegrationFinished, 1, in, core.IntegrationFinishedData{Stage: core.StageReport, Reason: reason})
		w.finish(r, core.RunStopped, "the integration of batch 1 failed: "+reason)

		text := ""
		for _, x := range list(t, w.env(), false) {
			if x.ID == StoppedID(r.ID()) {
				text = x.Text
			}
		}
		if strings.Count(text, q) != 1 || !strings.Contains(text, "batch report: "+path) || strings.Contains(text, "?.") ||
			!strings.HasSuffix(text, ". Resume it with a note for its sessions.") {
			t.Errorf("%s: %q", prefix, text)
		}
		if _, err := answer(w.env(), StoppedID(r.ID()), "", "the name of 1.1"); err != nil {
			t.Fatal(err)
		}
		recs, err := ReadAnswers(r.Dir())
		if err != nil || len(recs) != 1 || recs[0].Question != text {
			t.Errorf("%s: recorded %+v, %v", prefix, recs, err)
		}
	}
}
