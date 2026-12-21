package e2e

// The end-to-end test of v2.26 (SPEC S1, S2), with the real binary: a flow dry run of three stored plans, of
// which two share only a document, gives two lanes and the "also changes" note; the skipped §1 tokens are
// listed; and with flow.shared_ok emptied the shared document orders the plans again.

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/mcp"
)

// TestE2EV226SharedDocLanes: alpha and beta both change docs/GUIDE.md and nothing else in common, gamma shares
// internal/a/a.go with alpha. With the default flow.shared_ok, alpha and beta open a lane each, gamma waits for
// alpha, and beta's note says it also changes docs/GUIDE.md with alpha. Alpha's §1 also names
// `CreateOut.Estimates`, which is listed as not read as a path. With `shared_ok = []` every plan waits for
// alpha: one lane.
func TestE2EV226SharedDocLanes(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, _ := flowHarness(t, nil)
	plans := []struct {
		p     flowPlan
		files string
	}{
		{flowPlan{name: "alpha", prefix: "la", title: "Plan alpha", pkg: "4.1", file: "internal/a/a.go"},
			"`internal/a/a.go`, `docs/GUIDE.md` (`CreateOut.Estimates`)"},
		{flowPlan{name: "beta", prefix: "lb", title: "Plan beta", pkg: "4.2", file: "internal/b/b.go"},
			"`internal/b/b.go`, `docs/GUIDE.md`"},
		{flowPlan{name: "gamma", prefix: "lc", title: "Plan gamma", pkg: "4.3", file: "internal/a/a.go"},
			"`internal/a/a.go`"},
	}
	names := []string{}
	for _, pl := range plans {
		files := pl.p.files()
		files["INTERFACES.md"] = "# " + pl.p.title + ": interfaces\n\n## §1 Who owns which file\n\n" +
			"| Package | Files |\n|---|---|\n| " + pl.p.pkg + " | " + pl.files + " |\n"
		putStored(t, h, pl.p.name, files)
		names = append(names, pl.p.name)
	}

	dryRun := func() (mcp.FlowCreateOut, string) {
		t.Helper()
		out := mustRun(t, h, 0, append(append([]string{"flow", "create"}, names...), "--dry-run", "--json")...)
		var res mcp.FlowCreateOut
		if err := json.Unmarshal([]byte(out), &res); err != nil || !res.DryRun {
			t.Fatalf("flow create --dry-run --json: %v\n%s", err, out)
		}
		return res, mustRun(t, h, 0, append(append([]string{"flow", "create"}, names...), "--dry-run")...)
	}

	res, text := dryRun()
	if got := lanesText(res.Lanes); got != "alpha,gamma|beta" {
		t.Errorf("lanes are %s, want alpha,gamma|beta:\n%s", got, text)
	}
	byName := map[string]mcp.FlowPlanOut{}
	for _, p := range res.Plans {
		byName[p.Plan] = p
	}
	note := "also changes docs/GUIDE.md with alpha (merged at its land)"
	if got := byName["beta"]; len(got.WaitsFor) != 0 || strings.Join(got.Shared, "|") != note {
		t.Errorf("beta waits for %v with notes %q; want no wait and %q", got.WaitsFor, got.Shared, note)
	}
	if got := byName["gamma"]; strings.Join(got.WaitsFor, ",") != "alpha" {
		t.Errorf("gamma waits for %v, want alpha", got.WaitsFor)
	}
	if got := byName["alpha"]; strings.Join(got.Skipped, ",") != "CreateOut.Estimates" {
		t.Errorf("alpha's skipped tokens are %q, want CreateOut.Estimates", got.Skipped)
	}
	for _, want := range []string{
		"  lane 1: alpha, gamma\n",
		"  lane 2: beta\n",
		"  gamma waits for alpha (shares internal/a/a.go with alpha)\n",
		"  beta " + note + "\n",
		"  alpha: not read as paths: CreateOut.Estimates\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("flow create --dry-run does not print %q:\n%s", want, text)
		}
	}

	h.EditConfig("[notify]\n", "[flow]\nshared_ok = []\n\n[notify]\n")
	res, text = dryRun()
	if got := lanesText(res.Lanes); got != "alpha,beta,gamma" {
		t.Errorf("with shared_ok = [], lanes are %s, want alpha,beta,gamma:\n%s", got, text)
	}
	if !strings.Contains(text, "  beta waits for alpha (shares docs/GUIDE.md with alpha)\n") {
		t.Errorf("with shared_ok = [], beta does not wait for alpha on docs/GUIDE.md:\n%s", text)
	}
	if strings.Contains(text, "also changes") {
		t.Errorf("with shared_ok = [], a note is printed:\n%s", text)
	}
}

// lanesText is lanes as "a,b|c".
func lanesText(lanes [][]string) string {
	parts := make([]string, len(lanes))
	for i, l := range lanes {
		parts[i] = strings.Join(l, ",")
	}
	return strings.Join(parts, "|")
}
