package web

import (
	"html/template"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The contracts of v2.4's pager (INTERFACES §3): NewPager's parameters, the sizes it accepts, and the pager
// slot under every paged table.

func newPagerAt(t *testing.T, target, table string, defaultPer, total int) Pager {
	t.Helper()
	return NewPager(httptest.NewRequest("GET", "http://127.0.0.1:7878"+target, nil), table, defaultPer, total)
}

// TestNewPagerParams shows NewPager reading per and page for a page with one table, per_<table> and
// page_<table> otherwise, each table ignoring the others' parameters.
func TestNewPagerParams(t *testing.T) {
	for _, c := range []struct {
		target, table       string
		per, page, from, to int
		pages               int
	}{
		{"/", "", 25, 1, 0, 25, 4},
		{"/?per=10&page=3", "", 10, 3, 20, 30, 9},
		{"/?per_runs=50&page_runs=2", "", 25, 1, 0, 25, 4}, // a one-table page ignores the suffixed form
		{"/?per_runs=50&page_runs=2", "runs", 50, 2, 50, 87, 2},
		{"/?per=10&page=3", "runs", 25, 1, 0, 25, 4}, // a table ignores the bare form
		{"/?per_runs=100&page_runs=1&per_tools=10&page_tools=4", "tools", 10, 4, 30, 40, 9},
		{"/?page_runs=9", "runs", 25, 4, 75, 87, 4}, // past the end: the last page
		{"/?page_runs=0", "runs", 25, 1, 0, 25, 4},  // below 1: the first
		{"/?page_runs=x", "runs", 25, 1, 0, 25, 4},  // not a number: the first
	} {
		p := newPagerAt(t, c.target, c.table, 25, 87)
		if p.Table != c.table || p.Per != c.per || p.Page != c.page || p.From != c.from || p.To != c.to ||
			p.Pages != c.pages || p.Total != 87 || !slices.Equal(p.Sizes, []int{10, 25, 50, 100}) {
			t.Errorf("%s table %q: %+v", c.target, c.table, p)
		}
	}
}

// TestNewPagerSizes shows a size outside 10, 25, 50 and 100, or not a number, refused for the default.
func TestNewPagerSizes(t *testing.T) {
	for _, n := range []string{"10", "25", "50", "100"} {
		if p := newPagerAt(t, "/?per_runs="+n, "runs", 25, 300); p.Per != map[string]int{"10": 10, "25": 25, "50": 50, "100": 100}[n] {
			t.Errorf("per_runs=%s: per %d", n, p.Per)
		}
	}
	for _, bad := range []string{"0", "-10", "7", "20", "101", "1000", "x", "", "25.0", "1e2"} {
		for _, c := range []struct{ target, table string }{{"/?per=" + url.QueryEscape(bad), ""}, {"/?per_runs=" + url.QueryEscape(bad), "runs"}} {
			if p := newPagerAt(t, c.target, c.table, 50, 300); p.Per != 50 || p.Pages != 6 {
				t.Errorf("%s: per %d, pages %d; want the default 50 and 6 pages", c.target, p.Per, p.Pages)
			}
		}
	}
}

// TestNewPagerLink shows Link keeping the address's other parameters, the other tables' per_ and page_ among
// them, and leaving out the first page and the default size.
func TestNewPagerLink(t *testing.T) {
	p := newPagerAt(t, "/runs/x?sort=cost&per_tools=10&page_tools=2&page_checks=3", "checks", 50, 200)
	for _, c := range []struct {
		page, per int
		want      url.Values
	}{
		{2, 50, url.Values{"sort": {"cost"}, "per_tools": {"10"}, "page_tools": {"2"}, "page_checks": {"2"}}},
		{1, 50, url.Values{"sort": {"cost"}, "per_tools": {"10"}, "page_tools": {"2"}}},
		{1, 25, url.Values{"sort": {"cost"}, "per_tools": {"10"}, "page_tools": {"2"}, "per_checks": {"25"}}},
	} {
		l := p.Link(c.page, c.per)
		if !strings.HasPrefix(l, "?") || l[1:] != c.want.Encode() {
			t.Errorf("Link(%d, %d) = %q, want ?%s", c.page, c.per, l, c.want.Encode())
		}
	}
	if p.Prev != "?"+(url.Values{"sort": {"cost"}, "per_tools": {"10"}, "page_tools": {"2"}, "page_checks": {"2"}}).Encode() || p.Next == "" {
		t.Errorf("prev %q next %q", p.Prev, p.Next)
	}
	if l := newPagerAt(t, "/?page=2", "", 25, 60).Link(1, 25); l != "?" {
		t.Errorf("the first page at the default size of a bare address: %q", l)
	}
}

// pagedTables are the paged tables of the pages, by template: the argument of each one's pager slot.
var pagedTables = map[string][]string{
	"queue.html":   {".RunningPager", ".WaitingPager", ".EstimatesPager", ".ActivePager", ".RecentPager"},
	"run.html":     {".Pager", "$.BranchesPager"},
	"pkg.html":     {".ToolsPager", ".ChecksPager", ".MemoryPager"},
	"ov_body.html": {".Table.Pager", ".Runs.Pager"},
}

// TestPagerSlots shows every paged table ending with the pager slot, and no table paged another way.
func TestPagerSlots(t *testing.T) {
	slot := regexp.MustCompile(`\{\{template "pager" ([^}]+)\}\}`)
	for name, want := range pagedTables {
		b, err := templateFS.ReadFile("templates/" + name)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, m := range slot.FindAllStringSubmatch(string(b), -1) {
			got = append(got, m[1])
		}
		if slices.Sort(got); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
			t.Errorf("%s: pager slots %v, want %v", name, got, want)
		}
		if strings.Contains(string(b), "{{pager ") || strings.Contains(string(b), `"ovpager"`) {
			t.Errorf("%s: a table is still paged without the pager template", name)
		}
	}
}

// TestPagerLeftoversGone shows the pager of the earlier versions removed (v2.5): no source of the package
// names its constructors, and the pager template renders a Pager NewPager did not build as nothing.
func TestPagerLeftoversGone(t *testing.T) {
	gone := []string{"table" + "Pager(", "new" + "Pager(", "page" + "Param(", ".Si" + "zed", "{{.Un" + "it}}"}
	for _, dir := range []string{".", "templates"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			name := filepath.Join(dir, e.Name())
			if e.IsDir() || !(strings.HasSuffix(name, ".go") || strings.HasSuffix(name, ".html")) {
				continue
			}
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range gone {
				if strings.Contains(string(b), g) {
					t.Errorf("%s still names %s", name, g)
				}
			}
		}
	}
	tp := template.Must(template.New("t").Funcs(funcs).ParseFS(templateFS, "templates/pager.html"))
	var b strings.Builder
	if err := tp.ExecuteTemplate(&b, "pager", Pager{Page: 2, Pages: 3, Total: 1200, Prev: "?page=1", Next: "?page=3"}); err != nil {
		t.Fatal(err)
	}
	if b.String() != "" {
		t.Errorf("a pager NewPager did not build renders %q", b.String())
	}
}
