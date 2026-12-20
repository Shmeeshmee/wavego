package plan

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func writePlan(t *testing.T, tsv string) (string, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "docs", "p")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "RUN.tsv"), []byte(tsv), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, "docs/p/"
}

func mustParse(t *testing.T, tsv string) *core.Plan {
	t.Helper()
	p, err := Parse([]byte(tsv))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return p
}

func TestLoadSampleDemo(t *testing.T) {
	p, err := Load(RepoDir(repoRoot(t), "testdata/plans/demo"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Dir != "testdata/plans/demo" || p.Prefix != "todo1" || p.Base != "main" {
		t.Fatalf("dir/prefix/base: %q %q %q", p.Dir, p.Prefix, p.Base)
	}
	if !strings.HasPrefix(p.Title, "Example to-do app") {
		t.Errorf("title %q", p.Title)
	}
	if p.Defaults != (core.Settings{Model: "claude-sonnet-5-5", Effort: "medium"}) ||
		p.Integrate != (core.Settings{Model: "claude-opus-5-5"}) {
		t.Errorf("defaults %+v, integrate %+v", p.Defaults, p.Integrate)
	}
	want := [][]core.PackageID{{"0.1"}, {"1.1", "1.2", "1.3", "1.4", "1.5", "1.6", "1.7", "1.10"}, {"2.1"}}
	if !reflect.DeepEqual(p.Batches, want) {
		t.Errorf("batches %v", p.Batches)
	}
	if len(p.Packages) != 10 {
		t.Fatalf("packages: %d", len(p.Packages))
	}
	if p.Packages[0].ID != "0.1" || p.Packages[0].Tickets != nil ||
		p.Packages[0].Settings != (core.Settings{Model: "claude-opus-5-5", Effort: "high"}) {
		t.Errorf("0.1: %+v", p.Packages[0])
	}
	var held []core.PackageID
	for _, pk := range p.Packages {
		if pk.Hold {
			held = append(held, pk.ID)
		}
	}
	if !reflect.DeepEqual(held, []core.PackageID{"1.7"}) {
		t.Errorf("held %v, want [1.7]", held)
	}
	one, _ := p.Package("1.1")
	ten, ok := p.Package("1.10")
	if !ok || one.Title == ten.Title || !strings.HasPrefix(ten.Title, "Web page:") ||
		ten.Settings != (core.Settings{Effort: "high"}) || one.Settings != (core.Settings{}) {
		t.Errorf("1.1 %+v, 1.10 %+v", one, ten)
	}
	if s := p.Resolve("1.3", core.Settings{}); s != (core.Settings{Model: "claude-sonnet-5-5", Effort: "low"}) {
		t.Errorf("1.3 settings %+v, want the plan model and its own effort", s)
	}
	last := p.Packages[9]
	if last.ID != "2.1" || !reflect.DeepEqual(last.Tickets, []string{"#1", "#2", "#8"}) ||
		!strings.HasPrefix(last.Title, "Wiring:") || last.Hold {
		t.Errorf("2.1: %+v", last)
	}

	md, err := os.ReadFile(filepath.Join(repoRoot(t), "testdata/plans/demo/IMPLEMENTATION_PLAN.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, pk := range p.Packages {
		s, err := Section(md, pk.ID)
		if err != nil {
			t.Errorf("section %s: %v", pk.ID, err)
			continue
		}
		if !strings.HasPrefix(s, "### "+string(pk.ID)+" ") {
			t.Errorf("section %s starts %q", pk.ID, firstLine(s))
		}
		if strings.Contains(s[1:], "\n### ") || strings.Contains(s, "\n## ") {
			t.Errorf("section %s runs into the next heading", pk.ID)
		}
	}
	if _, ok := Named(md, "Rules for every package", nil); !ok {
		t.Error("Named: Rules for every package not found")
	}
}

func firstLine(s string) string { l, _, _ := strings.Cut(s, "\n"); return l }

func TestLoadByPositionWithoutColumnHeader(t *testing.T) {
	root, dir := writePlan(t, "# prefix: x1\n1.1\tT-1\tFirst\t-\n1.2\t-\tSecond\thold\textra\n")
	p, err := Load(RepoDir(root, dir))
	if err != nil {
		t.Fatal(err)
	}
	if p.Dir != "docs/p" {
		t.Errorf("dir %q", p.Dir)
	}
	want := []core.Package{
		{ID: "1.1", Tickets: []string{"T-1"}, Title: "First"},
		{ID: "1.2", Title: "Second", Hold: true},
	}
	if !reflect.DeepEqual(p.Packages, want) {
		t.Errorf("packages %+v", p.Packages)
	}
	if p.Batches != nil {
		t.Errorf("batches %v", p.Batches)
	}
}

func TestColumnsByNameAnyOrder(t *testing.T) {
	for _, hdr := range []string{
		"# package\ttickets\ttitle\thold\tmodel\teffort",
		"# package\teffort\tmodel\ttitle\thold\ttickets",
	} {
		cols := strings.Split(strings.TrimPrefix(hdr, "# "), "\t")
		row := func(vals map[string]string) string {
			var f []string
			for _, c := range cols {
				f = append(f, vals[c])
			}
			return strings.Join(f, "\t")
		}
		tsv := "# prefix: x1\n" + hdr + "\n" +
			row(map[string]string{"package": "1.1", "tickets": "A-1", "title": "One", "hold": "-", "model": "opus", "effort": "high"}) + "\n" +
			row(map[string]string{"package": "1.2", "tickets": "", "title": "Two", "hold": "hold", "model": "-", "effort": ""}) + "\n"
		p := mustParse(t, tsv)
		want := []core.Package{
			{ID: "1.1", Tickets: []string{"A-1"}, Title: "One", Settings: core.Settings{Model: "opus", Effort: "high"}},
			{ID: "1.2", Title: "Two", Hold: true},
		}
		if !reflect.DeepEqual(p.Packages, want) {
			t.Errorf("%q: packages %+v", hdr, p.Packages)
		}
	}
}

func TestUnknownColumnAndKeysIgnored(t *testing.T) {
	p := mustParse(t, "# prefix: x1\n# epic: E-1\n# stack: no\n# package\tcolour\ttitle\n1.1\tred\tOne\n")
	if len(p.Packages) != 1 || p.Packages[0].Title != "One" || p.Packages[0].Tickets != nil {
		t.Errorf("%+v", p.Packages)
	}
}

func TestDashAndEmptyAreUnset(t *testing.T) {
	p := mustParse(t, "# prefix: x1\n# model: -\n# effort:\n# package\ttickets\ttitle\thold\tmodel\teffort\n1.1\t-\t-\t-\t-\t-\n1.2\t\t\t\t\t\n")
	for _, pk := range p.Packages {
		if pk.Tickets != nil || pk.Title != "" || pk.Hold || pk.Model != "" || pk.Effort != "" {
			t.Errorf("%s not unset: %+v", pk.ID, pk)
		}
	}
	if p.Defaults != (core.Settings{}) {
		t.Errorf("defaults %+v", p.Defaults)
	}
}

func TestHeaderKeys(t *testing.T) {
	p := mustParse(t, strings.Join([]string{
		"# prefix: wgo1",
		"# title: The title: with a colon",
		"# base: develop",
		"# model: opus",
		"# effort: high",
		"# integrate-model: sonnet",
		"# integrate-effort: low",
		"# timeout: 2h",
		"# idle-timeout: 15m",
		"# mem: 4G",
		"# pr: batch",
		"1.1\t-\tOne",
	}, "\n"))
	if p.Prefix != "wgo1" || p.Title != "The title: with a colon" || p.Base != "develop" {
		t.Errorf("%+v", p)
	}
	if p.Defaults != (core.Settings{Model: "opus", Effort: "high"}) || p.Integrate != (core.Settings{Model: "sonnet", Effort: "low"}) {
		t.Errorf("settings %+v %+v", p.Defaults, p.Integrate)
	}
	if p.Timeout != 2*time.Hour || p.IdleTimeout != 15*time.Minute || p.MemEstimate != 4<<30 || p.PR != core.PRBatch {
		t.Errorf("timeout %v idle %v mem %d pr %q", p.Timeout, p.IdleTimeout, p.MemEstimate, p.PR)
	}
}

func TestMCPAndPurgeKeys(t *testing.T) {
	root, dir := writePlan(t, "# prefix: x1\n# mcp: inherit\n# purge: keep\n1.1\t-\tOne\n")
	p, err := Load(RepoDir(root, dir))
	if err != nil {
		t.Fatal(err)
	}
	if p.MCP != "inherit" || p.Purge != "keep" {
		t.Errorf("mcp %q purge %q", p.MCP, p.Purge)
	}
	p = mustParse(t, "# prefix: x1\n# mcp: None\n# purge: plan\n1.1\n")
	if p.MCP != "none" || p.Purge != "plan" {
		t.Errorf("mcp %q purge %q", p.MCP, p.Purge)
	}
	p = mustParse(t, "# prefix: x1\n# mcp: -\n1.1\n")
	if p.MCP != "" || p.Purge != "" {
		t.Errorf("unset: mcp %q purge %q", p.MCP, p.Purge)
	}
	root, dir = writePlan(t, "# prefix: x1\n# purge: never\n1.1\n")
	if _, err := Load(RepoDir(root, dir)); err == nil || !strings.Contains(err.Error(), "RUN.tsv: line 2: purge:") {
		t.Fatalf("bad purge: %v", err)
	}
}

func TestIDsAreStrings(t *testing.T) {
	p := mustParse(t, "# prefix: x1\n# batch: 1.1 1.10\n1.1\t-\tOne\n1.10\t-\tTen\n")
	if len(p.Packages) != 2 {
		t.Fatalf("%+v", p.Packages)
	}
	if a, _ := p.Package("1.10"); a.Title != "Ten" {
		t.Errorf("1.10: %+v", a)
	}
	if a, _ := p.Package("1.1"); a.Title != "One" {
		t.Errorf("1.1: %+v", a)
	}
	if _, ok := p.Package("1.100"); ok {
		t.Error("1.100 found")
	}
}

func TestErrorsNameTheLine(t *testing.T) {
	cases := []struct {
		name, tsv, want string
	}{
		{"no prefix", "# title: t\n1.1\t-\tOne\n", "no \"# prefix:\" line"},
		{"two batches", "# prefix: x\n# batch: 1.1\n# batch: 1.2 1.1\n1.1\n1.2\n", "line 3: package 1.1 is already in the batch on line 2"},
		{"twice in one batch", "# prefix: x\n# batch: 1.1 1.1\n1.1\n", "line 2: package 1.1 is named twice"},
		{"batch without row", "# prefix: x\n1.1\n# batch: 1.1 1.9\n", "line 3: batch names package 1.9, which has no row"},
		{"duplicate row", "# prefix: x\n1.1\t-\tOne\n\n1.1\t-\tAgain\n", "line 4: package 1.1 has a second row (the first is on line 2)"},
		{"empty batch", "# prefix: x\n# batch:\n1.1\n", "line 2: empty batch"},
		{"empty batch spaces", "# prefix: x\n# batch:   \n1.1\n", "line 2: empty batch"},
		{"bad pr", "# prefix: x\n# pr: sometimes\n", "line 2: pr:"},
		{"bad timeout", "# prefix: x\n# timeout: soon\n", "line 2: timeout:"},
		{"bad mem", "# prefix: x\n# mem: lots\n", "line 2: mem:"},
		{"bad mcp", "# prefix: x\n\n# mcp: some\n", "line 3: mcp: \"some\" is not a setting; use none or inherit"},
		{"bad purge", "# prefix: x\n# purge: all\n", "line 2: purge: \"all\" is not a setting; use plan or keep"},
		{"row without id", "# prefix: x\n-\t-\tNo id\n", "line 2: row without a package id"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse([]byte(c.tsv))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err %v, want %q", err, c.want)
			}
		})
	}
}

func TestLoadErrorNamesFileAndLine(t *testing.T) {
	root, dir := writePlan(t, "# prefix: x\n1.1\n1.1\n")
	_, err := Load(RepoDir(root, dir))
	if err == nil || !strings.Contains(err.Error(), "RUN.tsv: line 3:") {
		t.Fatalf("err %v", err)
	}
	_, err = Load(RepoDir(t.TempDir(), "docs/none"))
	if err == nil || !strings.Contains(err.Error(), "needs a RUN.tsv") {
		t.Fatalf("missing file: %v", err)
	}
}

func TestCRLFAndBOM(t *testing.T) {
	p := mustParse(t, "\ufeff# prefix: x1\r\n# batch: 1.1\r\n1.1\tT\tOne\r\n")
	if p.Prefix != "x1" || p.Packages[0].Title != "One" || len(p.Batches) != 1 {
		t.Errorf("%+v", p)
	}
}

const sampleMD = "# Plan\n\n" +
	"## Rules for every package\n\nrule one\n\n" +
	"## Batch 2\n\n" +
	"### 1.1 First\n\nbody 1.1\n\n" +
	"### 1.10 Tenth\n\nbody 1.10\n\n" +
	"### 1.3 Third\n\nbody 1.3\n\n#### Detail\n\ndeeper\n\n```sh\n## not a heading\n```\n\nafter fence\n\n" +
	"### 1.4 Fourth\n\nbody 1.4\n\n" +
	"## Batch 3\n\n" +
	"#### 2.1 Deep one\n\nbody 2.1\n\n" +
	"## §1 Module\n\nmod\n\n## §10 Ten\n\nten\n\n## §2 Plan types (`core`)\n\ntypes\n"

func TestSectionEndsAtSameOrHigherLevel(t *testing.T) {
	s, err := Section([]byte(sampleMD), "1.3")
	if err != nil {
		t.Fatal(err)
	}
	want := "### 1.3 Third\n\nbody 1.3\n\n#### Detail\n\ndeeper\n\n```sh\n## not a heading\n```\n\nafter fence\n"
	if s != want {
		t.Errorf("got %q", s)
	}
	s, _ = Section([]byte(sampleMD), "1.4")
	if s != "### 1.4 Fourth\n\nbody 1.4\n" {
		t.Errorf("1.4 ends at the higher level: %q", s)
	}
	s, _ = Section([]byte(sampleMD), "2.1")
	if !strings.HasPrefix(s, "#### 2.1 Deep one") || strings.Contains(s, "§1") {
		t.Errorf("2.1 at any level: %q", s)
	}
}

func TestSectionPrefixIDs(t *testing.T) {
	s, err := Section([]byte(sampleMD), "1.1")
	if err != nil || s != "### 1.1 First\n\nbody 1.1\n" {
		t.Errorf("1.1: %q %v", s, err)
	}
	s, err = Section([]byte(sampleMD), "1.10")
	if err != nil || s != "### 1.10 Tenth\n\nbody 1.10\n" {
		t.Errorf("1.10: %q %v", s, err)
	}
	if _, err := Section([]byte(sampleMD), "1.2"); err == nil || !strings.Contains(err.Error(), "### 1.2") {
		t.Errorf("missing: %v", err)
	}
}

func TestNamed(t *testing.T) {
	s, ok := Named([]byte(sampleMD), "Rules for every package", nil)
	if !ok || s != "## Rules for every package\n\nrule one\n" {
		t.Errorf("%q %v", s, ok)
	}
	if _, ok := Named([]byte(sampleMD), "### Rules for every package", nil); ok {
		t.Error("level given with #s must match")
	}
	if _, ok := Named([]byte(sampleMD), "## Rules for every package", nil); !ok {
		t.Error("with ## not found")
	}
	if _, ok := Named([]byte(sampleMD), "Check sets", nil); ok {
		t.Error("absent heading found")
	}
	if _, ok := Named([]byte(sampleMD), "not a heading", nil); ok {
		t.Error("heading inside a fence found")
	}
}

func TestNumberedSection(t *testing.T) {
	s, ok := NumberedSection([]byte(sampleMD), "1")
	if !ok || s != "## §1 Module\n\nmod\n" {
		t.Errorf("§1: %q %v", s, ok)
	}
	s, ok = NumberedSection([]byte(sampleMD), "10")
	if !ok || s != "## §10 Ten\n\nten\n" {
		t.Errorf("§10: %q %v", s, ok)
	}
	s, ok = NumberedSection([]byte(sampleMD), "§2")
	if !ok || !strings.HasPrefix(s, "## §2 Plan types") {
		t.Errorf("§2: %q %v", s, ok)
	}
	if _, ok := NumberedSection([]byte(sampleMD), "3"); ok {
		t.Error("§3 found")
	}
}

func TestInterfaceRefs(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"**Reads:** `SPEC.md` §3 and §6 (points 3 to 5); `INTERFACES.md` §2. Sample: x", []string{"2"}},
		{"Reads INTERFACES.md §2, §3 (environment), §8 (brief).", []string{"2", "3", "8"}},
		{"`INTERFACES.md` §3, §4 (the notes under the table) and §9", []string{"3", "4", "9"}},
		{"`INTERFACES.md` §4 to §8", []string{"4", "5", "6", "7", "8"}},
		{"INTERFACES.md §6 (Docker); SPEC §7. Then INTERFACES.md §6 and §1.", []string{"6", "1"}},
		{"`INTERFACES.md` all of it", nil},
		{"SPEC.md §4 only", nil},
	}
	for _, c := range cases {
		if got := InterfaceRefs(c.in); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %v want %v", c.in, got, c.want)
		}
	}
}

func TestOwnPlanSections(t *testing.T) {
	md, err := os.ReadFile(filepath.Join(repoRoot(t), "testdata/plans/demo/IMPLEMENTATION_PLAN.md"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := Section(md, "1.1")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(InterfaceRefs(s), []string{"2"}) {
		t.Errorf("1.1 refs %v", InterfaceRefs(s))
	}
}

func TestNamedStopsAtPackageHeading(t *testing.T) {
	md := []byte("# Plan\n\n## Rules for every package\n\nrule one\n\n#### Detail of the rules\n\nkept\n\n" +
		"### 1.1 First\n\nbody 1.1\n\n### 1.2 Second\n\nbody 1.2\n\n## Check sets\n\nchecks\n")
	ids := []core.PackageID{"1.1", "1.2"}
	s, ok := Named(md, "Rules for every package", ids)
	if want := "## Rules for every package\n\nrule one\n\n#### Detail of the rules\n\nkept\n"; !ok || s != want {
		t.Errorf("got %q %v, want %q", s, ok, want)
	}
	// Without the ids the old rule holds: the section runs to the next heading of its level.
	s, _ = Named(md, "Rules for every package", nil)
	if !strings.Contains(s, "body 1.2") {
		t.Errorf("without ids: %q", s)
	}
	// A heading that only shares a prefix with an id does not end the section.
	s, _ = Named([]byte("## Rules\n\nr\n\n### 1.10 Tenth\n\nten\n"), "Rules", []core.PackageID{"1.1"})
	if !strings.Contains(s, "ten") {
		t.Errorf("1.10 taken for 1.1: %q", s)
	}
}

// F7: with no model and no effort in the plan or the config, the session settings are empty, so wavego passes
// neither flag and the claude command decides.
func TestNoBuiltInModel(t *testing.T) {
	p, err := Parse([]byte("# prefix: dm\n# batch: 1.1\n1.1\t-\tFirst\t-\n"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	if cfg.Run.Model != "" || cfg.Run.Effort != "" {
		t.Errorf("config default model/effort: %q/%q", cfg.Run.Model, cfg.Run.Effort)
	}
	got := p.Resolve("1.1", core.Settings{Model: cfg.Run.Model, Effort: cfg.Run.Effort})
	if got != (core.Settings{}) {
		t.Errorf("settings: %+v, want empty", got)
	}
	if got := p.Integrate; got != (core.Settings{}) {
		t.Errorf("integration settings: %+v, want empty", got)
	}
}

// TestBudgetHeader shows that "# budget:" takes an amount with or without the dollar sign, and that a bad
// value names its line.
func TestBudgetHeader(t *testing.T) {
	for tsv, want := range map[string]float64{
		"# prefix: x\n# budget: 25\n1.1\n":      25,
		"# prefix: x\n# budget: $25\n1.1\n":     25,
		"# prefix: x\n# budget: $ 12.50\n1.1\n": 12.5,
		"# prefix: x\n# budget: -\n1.1\n":       0,
		"# prefix: x\n1.1\n":                    0,
	} {
		p, err := Parse([]byte(tsv))
		if err != nil || p.Budget != want {
			t.Errorf("%q: budget %v err %v; want %v", tsv, p.Budget, err, want)
		}
	}
	for _, tsv := range []string{"# prefix: x\n\n# budget: lots\n1.1\n", "# prefix: x\n\n# budget: -5\n1.1\n", "# prefix: x\n\n# budget: $$5\n1.1\n"} {
		_, err := Parse([]byte(tsv))
		if err == nil || !strings.Contains(err.Error(), "line 3: budget:") {
			t.Errorf("%q: err %v; want it to name line 3", tsv, err)
		}
	}
}
