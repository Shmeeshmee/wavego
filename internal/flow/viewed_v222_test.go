package flow

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// A file mark that failed on the flow branch's pull request is a warning in the supervisor's log; the
// pull request is still recorded and the flow finishes (v2.22 SPEC V1).
func TestFlowBranchPRMarkWarning(t *testing.T) {
	h := newHarness(t)
	h.runner.On("git ls-remote", core.Response{Stdout: ""})
	h.plan("a", "pa", "x/")
	id := h.create(CreateIn{Plans: []string{"a"}, Name: "night", Branch: true})
	s := h.sup(id)
	var out bytes.Buffer
	s.d.Out = &out
	h.pub.warns = []string{"marking the files of https://github.com/o/r/pull/99 viewed failed (0 of 3 marked): HTTP 502"}
	h.tick(s)
	h.runs.set(h.runOf("pa"), core.RunFinished, "", "https://github.com/o/r/pull/1")
	h.tick(s)
	h.runs.landEnd(h.runOf(core.LandPrefix), 1, core.PkgMerged, "", "")
	if !h.tick(s) {
		t.Fatal("not finished")
	}
	if len(h.pub.reqs) != 1 {
		t.Fatalf("closing pull requests: %v", h.pub.reqs)
	}
	if !strings.Contains(out.String(), "flow "+id+": warning: marking the files of https://github.com/o/r/pull/99 viewed failed") {
		t.Fatalf("output %q", out.String())
	}
	if st := h.state(id); st.prURL != "https://github.com/o/r/pull/99" {
		t.Errorf("flow.pr %q", st.prURL)
	}
}
