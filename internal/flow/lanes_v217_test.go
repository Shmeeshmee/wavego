package flow

import (
	"strings"
	"testing"
)

// TestStoreLanes: Store.Lanes reads what each plan waits for from flow.created and every plan.added, the same
// lanes Add answered with.
func TestStoreLanes(t *testing.T) {
	h := newHarness(t)
	h.plan("a", "pa", "internal/a/")
	h.plan("b", "pb", "internal/b/")
	h.plan("c", "pc", "internal/a/")
	id := h.create(CreateIn{Plans: []string{"a", "b"}})
	s := h.sup(id)
	h.tick(s)
	out := h.add(id, AddIn{Plans: []string{"c"}})
	if len(out.Problems) > 0 {
		t.Fatal(out.Problems)
	}
	got, err := Store{Home: h.home}.Lanes(h.project(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a", "b", "c"} {
		if strings.Join(got.Deps[n], ",") != strings.Join(out.Lanes.Deps[n], ",") {
			t.Errorf("deps of %s: %v, want %v", n, got.Deps[n], out.Lanes.Deps[n])
		}
	}
	if d := got.Deps["c"]; len(d) != 1 || d[0] != "a" {
		t.Errorf("deps of c: %v", d)
	}
	if w := got.Why["c"]; len(w) != 1 || !strings.Contains(w[0], "internal/a/") {
		t.Errorf("why of c: %v", w)
	}
	if len(got.Lanes) != 2 || strings.Join(got.Lanes[0], ",") != "a,c" || strings.Join(got.Lanes[1], ",") != "b" {
		t.Errorf("lanes %v", got.Lanes)
	}
	if _, err := (Store{Home: h.home}).Lanes(h.project(), "nope"); err == nil {
		t.Error("lanes of a missing flow: no error")
	}
}
