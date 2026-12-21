package flow

import (
	"errors"
	"io/fs"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// memSource is a plan source held in memory.
type memSource struct {
	name  string
	files map[string]string
	err   error // returned for INTERFACES.md when set
}

func (m memSource) Kind() string { return "store" }
func (m memSource) Name() string { return m.name }
func (m memSource) Path() string { return "/plans/" + m.name }
func (m memSource) ReadFile(name string) ([]byte, error) {
	if name == interfacesFile && m.err != nil {
		return nil, m.err
	}
	s, ok := m.files[name]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return []byte(s), nil
}
func (m memSource) Files() ([]string, error) {
	var out []string
	for k := range m.files {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}

const runTSV = "# prefix: abc1\n1.1\t\tOne\t\n"

func interfaces(rows ...string) string {
	return "# Interfaces\n\n## §1 Who owns which file\n\n| Package | Files |\n|---|---|\n" +
		strings.Join(rows, "\n") + "\n\n## §2 Types\n\n| x | `internal/not/this.go` |\n"
}

func TestFootprintPaths(t *testing.T) {
	cases := []struct {
		name string
		rows []string
		want []string
	}{
		{"backticks only", []string{"| 1.1 | new `internal/flow/lanes.go` and internal/other.go |"}, []string{"internal/flow/lanes.go"}},
		{"token needs a slash or a dot", []string{"| 1.1 | `internal/a.go`, `Makefile`, `RUN.tsv`, `go test ./x` |"}, []string{"RUN.tsv", "internal/a.go"}},
		{"glob cut at star", []string{"| 1.1 | `docs/*.md`, `internal/web/templates/*_x.html` |"}, []string{"docs/", "internal/web/templates/"}},
		{"glob at the top", []string{"| 1.1 | `*.md` |"}, []string{"./"}},
		{"folder by slash", []string{"| 1.1 | `internal/billing/`, `cmd/fakegh/` |"}, []string{"cmd/fakegh/", "internal/billing/"}},
		{"go package pattern", []string{"| 1.1 | `./internal/flow/...` |"}, []string{"internal/flow/"}},
		{"cleaned and deduplicated", []string{"| 1.1 | `./internal//a.go` |", "| 1.2 | `internal/a.go`, `internal/b/../c.go` |"}, []string{"internal/a.go", "internal/c.go"}},
		{"escaped pipe stays in cell", []string{"| 1.1 | `a\\|b.go` `x/y.go` |"}, []string{"a|b.go", "x/y.go"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := FootprintOf(memSource{name: "p", files: map[string]string{interfacesFile: interfaces(c.rows...), "RUN.tsv": runTSV}})
			if f.Everything {
				t.Fatalf("everything: %s", f.Why)
			}
			if !reflect.DeepEqual(f.Paths, c.want) {
				t.Fatalf("paths %q, want %q", f.Paths, c.want)
			}
		})
	}
}

func TestFootprintFilesColumn(t *testing.T) {
	md := "## §1 Files\n\n| Package | Title | Paths | Notes |\n|:--|--|--:|--|\n| 1.1 | `x.y` | `a/b.go` | `n/o.go` |\n"
	f := FootprintOf(memSource{files: map[string]string{interfacesFile: md, "RUN.tsv": runTSV}})
	if f.Everything || !reflect.DeepEqual(f.Paths, []string{"a/b.go"}) {
		t.Fatalf("%+v", f)
	}
}

func TestFootprintEverything(t *testing.T) {
	cases := []struct {
		name  string
		files map[string]string
		err   error
		why   string
	}{
		{"no INTERFACES.md", map[string]string{"RUN.tsv": runTSV}, nil, "INTERFACES §1 not readable: no INTERFACES.md"},
		{"unreadable", map[string]string{"RUN.tsv": runTSV}, errors.New("permission denied"), "INTERFACES §1 not readable: permission denied"},
		{"no §1", map[string]string{interfacesFile: "# I\n\n## §2 Types\n", "RUN.tsv": runTSV}, nil, "INTERFACES §1 not readable: INTERFACES.md has no §1"},
		{"no table", map[string]string{interfacesFile: "## §1 Files\n\nEach package owns `a/b.go`.\n", "RUN.tsv": runTSV}, nil, "INTERFACES §1 not readable: §1 has no table"},
		{"row without a path", map[string]string{interfacesFile: interfaces("| 1.1 | `a/b.go` |", "| 1.2 | the tests |"), "RUN.tsv": runTSV}, nil, "INTERFACES §1 not readable: the row for 1.2 names no path"},
		{"RUN.tsv does not load", map[string]string{interfacesFile: interfaces("| 1.1 | `a/b.go` |"), "RUN.tsv": "1.1\t\tOne\t\n"}, nil, "RUN.tsv not readable: "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := FootprintOf(memSource{name: "p", files: c.files, err: c.err})
			if !f.Everything || !strings.HasPrefix(f.Why, c.why) || f.Paths != nil {
				t.Fatalf("got %+v, want everything with %q", f, c.why)
			}
		})
	}
}

func TestFootprintServices(t *testing.T) {
	cases := []struct {
		name string
		run  string
		want []string
	}{
		{"no services", runTSV, nil},
		{"headers and column", "# prefix: a\n# services: db\n# integrate-services: redis, db\n# package\ttitle\tservices\n1.1\tOne\tweb\n1.2\tTwo\tnone\n1.3\tThree\t\n", []string{"db", "redis", "web"}},
		{"none ignored", "# prefix: a\n# services: none\n# integrate-services:\n# package\ttitle\tservices\n1.1\tOne\t-\n", nil},
		{"all from the column", "# prefix: a\n# services: db\n# package\ttitle\tservices\n1.1\tOne\tall\n", []string{"all"}},
		{"all from integrate", "# prefix: a\n# integrate-services: ALL\n1.1\t\tOne\t\n", []string{"all"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := FootprintOf(memSource{files: map[string]string{interfacesFile: interfaces("| 1.1 | `a/b.go` |"), "RUN.tsv": c.run}})
			if f.Everything {
				t.Fatalf("everything: %s", f.Why)
			}
			if !reflect.DeepEqual(f.Services, c.want) {
				t.Fatalf("services %q, want %q", f.Services, c.want)
			}
		})
	}
}

func TestOverlap(t *testing.T) {
	ev := Footprint{Everything: true, Why: "INTERFACES §1 not readable: no INTERFACES.md"}
	cases := []struct {
		name string
		a, b Footprint
		ok   bool
		why  string
	}{
		{"same file", Footprint{Paths: []string{"internal/land/pr.go"}}, Footprint{Paths: []string{"a.go", "internal/land/pr.go"}}, true, "shares internal/land/pr.go"},
		{"folder contains file", Footprint{Paths: []string{"internal/flow/"}}, Footprint{Paths: []string{"internal/flow/x.go"}}, true, "shares internal/flow/x.go"},
		{"file in folder, other side", Footprint{Paths: []string{"internal/flow/x/y.go"}}, Footprint{Paths: []string{"internal/flow/"}}, true, "shares internal/flow/x/y.go"},
		{"segments compared whole", Footprint{Paths: []string{"internal/flow/"}}, Footprint{Paths: []string{"internal/flowx.go", "internal/flowx/"}}, false, ""},
		{"file is not a folder", Footprint{Paths: []string{"internal/flow"}}, Footprint{Paths: []string{"internal/flow/x.go"}}, false, ""},
		{"root folder", Footprint{Paths: []string{"./"}}, Footprint{Paths: []string{"x.go"}}, true, "shares x.go"},
		{"disjoint", Footprint{Paths: []string{"a/"}, Services: []string{"db"}}, Footprint{Paths: []string{"b/"}, Services: []string{"web"}}, false, ""},
		{"same service", Footprint{Services: []string{"db", "web"}}, Footprint{Services: []string{"redis", "web"}}, true, "shares the service web"},
		{"all overlaps any", Footprint{Services: []string{"all"}}, Footprint{Paths: []string{"x/"}}, true, "may start all services"},
		{"all on the other side", Footprint{Paths: []string{"y/"}}, Footprint{Services: []string{"all"}}, true, "may start all services"},
		{"everything first", ev, Footprint{}, true, ev.Why},
		{"everything second", Footprint{}, ev, true, ev.Why},
		{"empty footprints", Footprint{}, Footprint{}, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ok, why := Overlap(c.a, c.b)
			if ok != c.ok || why != c.why {
				t.Fatalf("got %v %q, want %v %q", ok, why, c.ok, c.why)
			}
		})
	}
}

func TestPlan(t *testing.T) {
	prints := map[string]Footprint{
		"v2.13": {Paths: []string{"internal/land/pr.go"}},
		"v2.14": {Paths: []string{"internal/web/"}},
		"v2.15": {Paths: []string{"internal/land/"}, Services: []string{"db"}},
		"v2.16": {Paths: []string{"docs/"}, Services: []string{"db"}},
		"v2.17": {Paths: []string{"internal/web/x.go", "internal/land/pr.go"}},
		"v2.18": {Paths: []string{"cmd/"}},
	}
	got := Plan([]string{"v2.13", "v2.14", "v2.15", "v2.16", "v2.17", "v2.18"}, prints)
	wantDeps := map[string][]string{
		"v2.13": {}, "v2.14": {}, "v2.15": {"v2.13"}, "v2.16": {"v2.15"},
		"v2.17": {"v2.13", "v2.14", "v2.15"}, "v2.18": {},
	}
	wantWhy := map[string][]string{
		"v2.13": {}, "v2.14": {}, "v2.15": {"shares internal/land/pr.go with v2.13"},
		"v2.16": {"shares the service db with v2.15"},
		"v2.17": {"shares internal/land/pr.go with v2.13", "shares internal/web/x.go with v2.14", "shares internal/land/pr.go with v2.15"},
		"v2.18": {},
	}
	wantLanes := [][]string{{"v2.13", "v2.15", "v2.16", "v2.17"}, {"v2.14"}, {"v2.18"}}
	if !reflect.DeepEqual(got.Deps, wantDeps) {
		t.Errorf("deps %v, want %v", got.Deps, wantDeps)
	}
	if !reflect.DeepEqual(got.Why, wantWhy) {
		t.Errorf("why %q, want %q", got.Why, wantWhy)
	}
	if !reflect.DeepEqual(got.Lanes, wantLanes) {
		t.Errorf("lanes %v, want %v", got.Lanes, wantLanes)
	}
}

func TestPlanLatestDependencyLane(t *testing.T) {
	prints := map[string]Footprint{
		"a": {Paths: []string{"a/"}},
		"b": {Paths: []string{"b/"}},
		"c": {Paths: []string{"a/x.go", "b/y.go"}},
	}
	got := Plan([]string{"a", "b", "c"}, prints)
	if want := [][]string{{"a"}, {"b", "c"}}; !reflect.DeepEqual(got.Lanes, want) {
		t.Fatalf("lanes %v, want %v", got.Lanes, want)
	}
}

func TestPlanEverything(t *testing.T) {
	why := "INTERFACES §1 not readable: no INTERFACES.md"
	prints := map[string]Footprint{
		"a": {Paths: []string{"a/"}},
		"e": {Everything: true, Why: why},
		"b": {Paths: []string{"b/"}},
	}
	got := Plan([]string{"a", "e", "b", "missing"}, prints)
	want := map[string][]string{
		"a":       {},
		"e":       {why},
		"b":       {"e: " + why},
		"missing": {"no footprint", "no footprint", "no footprint"},
	}
	if !reflect.DeepEqual(got.Why, want) {
		t.Fatalf("why %q, want %q", got.Why, want)
	}
	if d := got.Deps["missing"]; !reflect.DeepEqual(d, []string{"a", "e", "b"}) {
		t.Fatalf("deps of missing %v", d)
	}
	if wantLanes := [][]string{{"a", "e", "b", "missing"}}; !reflect.DeepEqual(got.Lanes, wantLanes) {
		t.Fatalf("lanes %v", got.Lanes)
	}
}

func TestPlanEmpty(t *testing.T) {
	got := Plan(nil, nil)
	if len(got.Deps) != 0 || len(got.Lanes) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestFootprintRealPathsOnly(t *testing.T) {
	cases := []struct {
		name          string
		rows          []string
		paths, skippd []string
	}{
		{"paths and identifiers", []string{
			"| 1.1 | `internal/x/y.go`, `CreateOut.Estimates`, `cmd/fakegh/`, `core.Forge` |",
			"| 1.2 | `docs/*.md`, `.css`, `.wavego/RUNNER.md`, `flow.State`, `go.sum`, `v2.18`, `core.Forge` |",
		}, []string{".wavego/RUNNER.md", "cmd/fakegh/", "docs/", "go.sum", "internal/x/y.go"},
			[]string{"CreateOut.Estimates", "core.Forge", ".css", "flow.State", "v2.18"}},
		{"nothing skipped", []string{"| 1.1 | `a/b.go` |"}, []string{"a/b.go"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := FootprintOf(memSource{name: "p", files: map[string]string{interfacesFile: interfaces(c.rows...), "RUN.tsv": runTSV}})
			if f.Everything {
				t.Fatalf("everything: %s", f.Why)
			}
			if !reflect.DeepEqual(f.Paths, c.paths) || !reflect.DeepEqual(f.Skipped, c.skippd) {
				t.Fatalf("paths %q skipped %q, want %q and %q", f.Paths, f.Skipped, c.paths, c.skippd)
			}
		})
	}
}

func TestFootprintSkippedWhenEverything(t *testing.T) {
	f := FootprintOf(memSource{name: "p", files: map[string]string{interfacesFile: interfaces("| 1.1 | `a/b.go` |", "| 1.2 | `core.Forge` |"), "RUN.tsv": runTSV}})
	if !f.Everything || !strings.HasSuffix(f.Why, "the row for 1.2 names no path") || !reflect.DeepEqual(f.Skipped, []string{"core.Forge"}) {
		t.Fatalf("%+v", f)
	}
}

func TestLooksLikePath(t *testing.T) {
	cases := map[string]bool{
		"internal/x/y.go": true, "cmd/fakegh/": true, "docs/*.md": true, ".wavego/RUNNER.md": true, "go.sum": true,
		"go.mod": true, "RUN.tsv": true, "README.md": true, "*.md": true, "./internal/flow/...": true, "a.mp4": true,
		"internal/x/": true, "x.123abc": true,
		"CreateOut.Estimates": false, "core.Forge": false, ".css": false, "flow.State": false, "v2.18": false,
		"Makefile": false, "Lanes.why": false, "internal/core.Forge": false, "x.1234567": false, "x.": false,
		".gitignore": false, "go test ./x": false, "": false, "a.b-c": false,
	}
	for tok, want := range cases {
		if got := looksLikePath(tok); got != want {
			t.Errorf("looksLikePath(%q) = %v, want %v", tok, got, want)
		}
	}
}
