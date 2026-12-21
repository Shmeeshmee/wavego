package flow

import (
	"context"
	"reflect"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
)

var sharedOK = []string{"docs/**", "*.md", "skills/**"}

// TestPlanWithSharedDocs: two plans sharing only docs/COMMANDS.md run in two lanes, the later one with an
// "also changes" note; the same plans with an empty flow.shared_ok are ordered as before.
func TestPlanWithSharedDocs(t *testing.T) {
	prints := map[string]Footprint{
		"v2.18": {Paths: []string{"internal/a/x.go", "docs/COMMANDS.md"}},
		"v2.19": {Paths: []string{"internal/b/y.go", "docs/COMMANDS.md"}},
	}
	l := PlanWith([]string{"v2.18", "v2.19"}, prints, sharedOK)
	if want := [][]string{{"v2.18"}, {"v2.19"}}; !reflect.DeepEqual(l.Lanes, want) {
		t.Fatalf("lanes %v, want %v", l.Lanes, want)
	}
	if len(l.Deps["v2.19"]) != 0 {
		t.Errorf("v2.19 waits for %v", l.Deps["v2.19"])
	}
	if want := []string{"also changes docs/COMMANDS.md with v2.18 (merged at its land)"}; !reflect.DeepEqual(l.Shared["v2.19"], want) {
		t.Errorf("notes %q, want %q", l.Shared["v2.19"], want)
	}
	if len(l.Shared["v2.18"]) != 0 {
		t.Errorf("the first plan has notes %q", l.Shared["v2.18"])
	}

	for _, empty := range [][]string{nil, {}} {
		l = PlanWith([]string{"v2.18", "v2.19"}, prints, empty)
		if want := [][]string{{"v2.18", "v2.19"}}; !reflect.DeepEqual(l.Lanes, want) {
			t.Errorf("empty shared_ok: lanes %v, want %v", l.Lanes, want)
		}
		if want := []string{"shares docs/COMMANDS.md with v2.18"}; !reflect.DeepEqual(l.Why["v2.19"], want) {
			t.Errorf("empty shared_ok: why %q, want %q", l.Why["v2.19"], want)
		}
		if len(l.Shared) != 0 {
			t.Errorf("empty shared_ok: notes %v", l.Shared)
		}
	}
	// Plan is PlanWith with no shared files.
	if got := Plan([]string{"v2.18", "v2.19"}, prints); !reflect.DeepEqual(got.Lanes, l.Lanes) {
		t.Errorf("Plan lanes %v, want %v", got.Lanes, l.Lanes)
	}
}

// TestPlanWithSharedCode: a shared code file still orders the plans, and the docs they also share give no
// note, since one waits for the other.
func TestPlanWithSharedCode(t *testing.T) {
	prints := map[string]Footprint{
		"v2.18": {Paths: []string{"internal/cli/flow.go", "docs/COMMANDS.md"}},
		"v2.19": {Paths: []string{"internal/cli/flow.go", "docs/COMMANDS.md"}},
	}
	l := PlanWith([]string{"v2.18", "v2.19"}, prints, sharedOK)
	if want := []string{"v2.18"}; !reflect.DeepEqual(l.Deps["v2.19"], want) {
		t.Fatalf("deps %v, want %v", l.Deps["v2.19"], want)
	}
	if want := []string{"shares internal/cli/flow.go with v2.18"}; !reflect.DeepEqual(l.Why["v2.19"], want) {
		t.Errorf("why %q, want %q", l.Why["v2.19"], want)
	}
	if len(l.Shared["v2.19"]) != 0 {
		t.Errorf("an ordered plan has notes %q", l.Shared["v2.19"])
	}
}

// TestPlanWithTransitiveOrder: a plan ordered after an earlier one through a third plan gets no note for the
// docs it shares with it.
func TestPlanWithTransitiveOrder(t *testing.T) {
	prints := map[string]Footprint{
		"a": {Paths: []string{"internal/a/x.go", "docs/A.md"}},
		"b": {Paths: []string{"internal/a/x.go", "internal/b/y.go"}},
		"c": {Paths: []string{"internal/b/y.go", "docs/A.md"}},
	}
	l := PlanWith([]string{"a", "b", "c"}, prints, sharedOK)
	if want := []string{"b"}; !reflect.DeepEqual(l.Deps["c"], want) {
		t.Fatalf("deps of c %v, want %v", l.Deps["c"], want)
	}
	if len(l.Shared) != 0 {
		t.Errorf("notes %v", l.Shared)
	}
}

// TestOverlapWithFolders: a folder the globs match whole (docs/ for docs/**) does not order plans; a folder
// they match only in part (internal/ for *.md) still does; a shared-ok file inside a plain folder is left out.
func TestOverlapWithFolders(t *testing.T) {
	cases := []struct {
		name       string
		a, b       []string
		overlap    bool
		why        string
		shared     []string
		sharedGlob []string
	}{
		{"docs folder and a doc", []string{"docs/"}, []string{"docs/COMMANDS.md"}, false, "", []string{"docs/COMMANDS.md"}, sharedOK},
		{"two docs folders", []string{"docs/"}, []string{"docs/"}, false, "", []string{"docs/"}, sharedOK},
		{"docs subfolder", []string{"docs/agents/"}, []string{"docs/agents/x.md"}, false, "", []string{"docs/agents/x.md"}, sharedOK},
		{"skills folder", []string{"skills/wavego/"}, []string{"skills/wavego/SKILL.md"}, false, "", []string{"skills/wavego/SKILL.md"}, sharedOK},
		{"a plain folder", []string{"internal/"}, []string{"internal/x.go"}, true, "shares internal/x.go", nil, sharedOK},
		{"a doc in a plain folder", []string{"internal/x/"}, []string{"internal/x/README.md"}, false, "", []string{"internal/x/README.md"}, sharedOK},
		{"docs/* is not the whole folder", []string{"docs/"}, []string{"docs/a/b.go"}, true, "shares docs/a/b.go", nil, []string{"docs/*"}},
		{"the root folder", []string{"./"}, []string{"docs/x.md"}, false, "", []string{"docs/x.md"}, sharedOK},
		{"the root folder and code", []string{"./"}, []string{"main.go"}, true, "shares main.go", nil, sharedOK},
		{"no globs", []string{"docs/"}, []string{"docs/x.md"}, true, "shares docs/x.md", nil, nil},
	}
	for _, c := range cases {
		ok, why, shared := OverlapWith(Footprint{Paths: c.a}, Footprint{Paths: c.b}, c.sharedGlob)
		if ok != c.overlap || why != c.why || !reflect.DeepEqual(shared, c.shared) {
			t.Errorf("%s: %v %q %q, want %v %q %q", c.name, ok, why, shared, c.overlap, c.why, c.shared)
		}
	}
	// Services are unchanged, and Overlap is OverlapWith with no globs.
	a := Footprint{Paths: []string{"docs/x.md"}, Services: []string{"db"}}
	b := Footprint{Paths: []string{"docs/x.md"}, Services: []string{"db"}}
	if ok, why, shared := OverlapWith(a, b, sharedOK); !ok || why != "shares the service db" || len(shared) != 1 {
		t.Errorf("services: %v %q %q", ok, why, shared)
	}
	if ok, why := Overlap(a, b); !ok || why != "shares docs/x.md" {
		t.Errorf("Overlap: %v %q", ok, why)
	}
	if ok, why, shared := OverlapWith(Footprint{Everything: true, Why: "no footprint"}, b, sharedOK); !ok || why != "no footprint" || shared != nil {
		t.Errorf("everything: %v %q %q", ok, why, shared)
	}
}

// TestCreateDryRunSharedNotes: Create plans with the config's flow.shared_ok, and with it emptied orders as
// before.
func TestCreateDryRunSharedNotes(t *testing.T) {
	h := newHarness(t)
	planLanes, planLanesWith = Plan, PlanWith
	h.plan("a", "pa", "internal/a/", "docs/COMMANDS.md")
	h.plan("b", "pb", "internal/b/", "docs/COMMANDS.md")
	d := h.deps()
	d.Cfg.Flow.SharedOK = append([]string{}, config.DefaultSharedOK...)
	out, err := Create(context.Background(), d, CreateIn{Repo: h.root, Plans: []string{"a", "b"}, DryRun: true})
	if err != nil || len(out.Problems) > 0 {
		t.Fatal(err, out.Problems)
	}
	if want := [][]string{{"a"}, {"b"}}; !reflect.DeepEqual(out.Lanes.Lanes, want) {
		t.Errorf("lanes %v, want %v", out.Lanes.Lanes, want)
	}
	if want := []string{"also changes docs/COMMANDS.md with a (merged at its land)"}; !reflect.DeepEqual(out.Lanes.Shared["b"], want) {
		t.Errorf("notes %q, want %q", out.Lanes.Shared["b"], want)
	}
	d.Cfg.Flow.SharedOK = []string{}
	out, err = Create(context.Background(), d, CreateIn{Repo: h.root, Plans: []string{"a", "b"}, DryRun: true})
	if err != nil || len(out.Problems) > 0 {
		t.Fatal(err, out.Problems)
	}
	if want := [][]string{{"a", "b"}}; !reflect.DeepEqual(out.Lanes.Lanes, want) {
		t.Errorf("empty shared_ok: lanes %v, want %v", out.Lanes.Lanes, want)
	}
}
