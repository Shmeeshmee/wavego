package flow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// startedPlans are the stored plans the fake wavego was asked to run.
func (h *harness) startedPlans() []string {
	var out []string
	for _, e := range h.execsOf("run") {
		out = append(out, strings.TrimPrefix(e[2], storePrefix))
	}
	return out
}

func (h *harness) add(id string, in AddIn) CreateOut {
	h.t.Helper()
	out, err := Add(context.Background(), h.deps(), h.project(), id, in)
	if err != nil {
		h.t.Fatal(err)
	}
	return out
}

func eventsOf(t *testing.T, h *harness, id string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(h.fs.Dir(h.project(), id), "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAddWithoutOverlapStartsOnNextTick(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "internal/a/")
	h.plan("b", "pb", "internal/b/")
	id := h.create(CreateIn{Plans: []string{"a"}})
	s := h.sup(id)
	h.tick(s)
	out := h.add(id, AddIn{Plans: []string{"store:b"}})
	if len(out.Problems) > 0 {
		t.Fatal(out.Problems)
	}
	if d, ok := out.Lanes.Deps["b"]; !ok || len(d) != 0 {
		t.Errorf("deps of b: %v (%v)", d, ok)
	}
	if got := out.Lanes.Lanes; len(got) != 2 || got[1][0] != "b" {
		t.Errorf("lanes %v", got)
	}
	h.tick(s)
	if got := strings.Join(h.startedPlans(), ","); got != "a,b" {
		t.Errorf("started %s", got)
	}
	if m := h.state(id).meta; strings.Join(m.Plans, ",") != "a,b" {
		t.Errorf("plans after the add: %v", m.Plans)
	}
}

func TestAddOverlappingRunningPlanWaits(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "internal/a/")
	h.plan("c", "pc", "internal/a/")
	id := h.create(CreateIn{Plans: []string{"a"}})
	s := h.sup(id)
	h.tick(s) // a runs
	out := h.add(id, AddIn{Plans: []string{"c"}})
	if len(out.Problems) > 0 {
		t.Fatal(out.Problems)
	}
	if d := out.Lanes.Deps["c"]; len(d) != 1 || d[0] != "a" {
		t.Errorf("deps of c: %v", d)
	}
	if w := out.Lanes.Why["c"]; len(w) != 1 || !strings.Contains(w[0], "internal/a/") {
		t.Errorf("why of c: %v", w)
	}
	if got := out.Lanes.Lanes; len(got) != 1 || strings.Join(got[0], ",") != "a,c" {
		t.Errorf("lanes %v", got)
	}
	var e struct {
		Type string    `json:"type"`
		Plan string    `json:"plan"`
		Data addedData `json:"data"`
	}
	lines := strings.Split(strings.TrimSpace(eventsOf(t, h, id)), "\n")
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &e); err != nil {
		t.Fatal(err)
	}
	if e.Type != "plan.added" || e.Plan != "c" || strings.Join(e.Data.Deps, ",") != "a" || len(e.Data.Why) != 1 {
		t.Errorf("event %+v", e)
	}
	h.tick(s)
	h.wantStates(id, map[string]string{"a": PlanRunning, "c": PlanWaiting})
	if got := strings.Join(h.startedPlans(), ","); got != "a" {
		t.Errorf("started %s", got)
	}
	// Once a has merged, c starts.
	_ = h.fs.Append(h.project(), id, Event{Type: EventMerged, Plan: "a", Time: h.clock.Now()})
	h.tick(s)
	h.wantStates(id, map[string]string{"c": PlanRunning})
}

func TestAddOverlappingOnlyMergedStartsAtOnce(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "internal/a/")
	h.plan("b", "pb", "internal/b/")
	h.plan("c", "pc", "internal/a/")
	id := h.create(CreateIn{Plans: []string{"a", "b"}})
	s := h.sup(id)
	h.tick(s) // a and b run
	_ = h.fs.Append(h.project(), id, Event{Type: EventMerged, Plan: "a", Time: h.clock.Now()})
	out := h.add(id, AddIn{Plans: []string{"c"}})
	if len(out.Problems) > 0 {
		t.Fatal(out.Problems)
	}
	if d, ok := out.Lanes.Deps["c"]; !ok || len(d) != 0 {
		t.Errorf("deps of c: %v", d)
	}
	h.tick(s)
	h.wantStates(id, map[string]string{"a": PlanMerged, "b": PlanRunning, "c": PlanRunning})
}

func TestAddRefusals(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "x/")
	h.plan("b", "pb", "y/")
	h.plan("same", "pa", "z/") // the prefix of a
	h.plan("busy", "pq", "q/")
	h.runs.add("pq-20261220-110000", "pq", core.RunRunning)
	bad := filepath.Join(h.home, "plans", "bad")
	_ = os.MkdirAll(bad, 0o755)
	_ = os.WriteFile(filepath.Join(bad, "RUN.tsv"), []byte("no header\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(h.root, "localplan"), 0o755)
	_ = os.WriteFile(filepath.Join(h.root, "localplan", "RUN.tsv"), []byte("# prefix: lp\n"), 0o644)
	id := h.create(CreateIn{Plans: []string{"a"}})
	before := eventsOf(t, h, id)

	out := h.add(id, AddIn{Plans: []string{"a", "b", "b", "same", "busy", "bad", "missing", "localplan", "docs/p"}})
	want := []string{
		"plan a is already in flow " + id,
		"plan b is named twice",
		"plans a and same have the same prefix pa",
		"plan busy has an unfinished run pq-20261220-110000 (running)",
		"plan bad does not load",
		"plan missing is not a stored plan",
		"plan localplan is a plan folder in the repository",
		"plan docs/p is a plan folder in the repository",
	}
	all := strings.Join(out.Problems, "\n")
	for _, w := range want {
		if !strings.Contains(all, w) {
			t.Errorf("no refusal %q in:\n%s", w, all)
		}
	}
	if len(out.Problems) != len(want) {
		t.Errorf("%d refusals, want %d:\n%s", len(out.Problems), len(want), all)
	}
	if out = h.add(id, AddIn{}); len(out.Problems) != 1 || !strings.Contains(out.Problems[0], "no plans") {
		t.Errorf("no plans: %v", out.Problems)
	}
	if got := eventsOf(t, h, id); got != before {
		t.Errorf("a refused add wrote:\n%s", strings.TrimPrefix(got, before))
	}

	// An ended flow: stopped, then finished.
	for _, typ := range []string{EventStopped, EventFinished} {
		_ = h.fs.Append(h.project(), id, Event{Type: typ, Time: h.clock.Now()})
		out = h.add(id, AddIn{Plans: []string{"b"}})
		if all := strings.Join(out.Problems, "\n"); !strings.Contains(all, "start a new flow") ||
			!strings.Contains(all, strings.TrimPrefix(typ, "flow.")) {
			t.Errorf("%s: %v", typ, out.Problems)
		}
	}
	// No such flow.
	if _, err := Add(context.Background(), h.deps(), h.project(), "flow-nope", AddIn{Plans: []string{"b"}}); err == nil {
		t.Error("no error for a missing flow")
	}
}

func TestAddDryRunWritesNothing(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "x/")
	h.plan("b", "pb", "x/")
	id := h.create(CreateIn{Plans: []string{"a"}})
	before := eventsOf(t, h, id)
	out := h.add(id, AddIn{Plans: []string{"b"}, DryRun: true})
	if len(out.Problems) > 0 || out.ID != id || out.Target != "main" {
		t.Fatalf("%+v", out)
	}
	if d := out.Lanes.Deps["b"]; len(d) != 1 || d[0] != "a" {
		t.Errorf("deps %v", out.Lanes.Deps)
	}
	if got := eventsOf(t, h, id); got != before {
		t.Errorf("a dry run wrote:\n%s", strings.TrimPrefix(got, before))
	}
	if len(h.detach) != 1 {
		t.Errorf("detach calls %d", len(h.detach))
	}
}

func TestFoldAdded(t *testing.T) {
	m := Meta{ID: "f1", Plans: []string{"a"}}
	raw, _ := json.Marshal(addedData{Deps: []string{"a"}, Why: []string{"shares x/ with a"}})
	st := Fold(m, []Event{
		{Type: EventCreated},
		{Type: EventAdded, Plan: "b", Data: raw},
		{Type: EventAdded, Plan: "b", Data: raw}, // twice: once
		{Type: EventStarted, Plan: "b", Data: json.RawMessage(`{"run":"pb-1"}`)},
	})
	if strings.Join(st.Meta.Plans, ",") != "a,b" || len(st.Plans) != 2 || st.Plans[1].State != PlanRunning ||
		st.Plans[1].Run != "pb-1" {
		t.Errorf("%+v", st)
	}
	if len(m.Plans) != 1 {
		t.Errorf("the meta given was changed: %v", m.Plans)
	}
}
