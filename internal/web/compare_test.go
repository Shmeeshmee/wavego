package web

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// selected is the run a picker of the compare page has chosen, "" for none.
func selected(t *testing.T, body, name string) string {
	t.Helper()
	sel := regexp.MustCompile(`(?s)<select class="field" id="cmp-` + name + `" name="` + name + `">(.*?)</select>`).FindStringSubmatch(body)
	if sel == nil {
		t.Fatalf("no picker %s in the page:\n%s", name, body)
	}
	m := regexp.MustCompile(`<option value="([^"]*)" selected>`).FindAllStringSubmatch(sel[1], -1)
	if len(m) != 1 {
		t.Fatalf("picker %s has %d chosen options:\n%s", name, len(m), sel[1])
	}
	return m[0][1]
}

// options is the runs a picker offers.
func options(t *testing.T, body, name string) []string {
	t.Helper()
	sel := regexp.MustCompile(`(?s)id="cmp-` + name + `" name="` + name + `">(.*?)</select>`).FindStringSubmatch(body)
	if sel == nil {
		t.Fatalf("no picker %s", name)
	}
	var ids []string
	for _, m := range regexp.MustCompile(`<option value="([^"]+)"`).FindAllStringSubmatch(sel[1], -1) {
		ids = append(ids, m[1])
	}
	return ids
}

func TestCompareNoRunChosen(t *testing.T) {
	t.Parallel()
	f := setup(t)
	body := f.page(t, "/compare", `<form class="cmp-pick" method="get" action="/compare">`,
		"Choose two runs to compare: the first one in the left list, the other one in the right list.")
	for _, name := range []string{"a", "b"} {
		if got := selected(t, body, name); got != "" {
			t.Errorf("picker %s chose %q", name, got)
		}
		if got := options(t, body, name); len(got) != len(f.ids) {
			t.Errorf("picker %s offers %v, want the %d seeded runs", name, got, len(f.ids))
		}
	}
	if strings.Contains(body, "cmp-totals") {
		t.Fatal("a table of totals with no run chosen")
	}
	f.noOtherHost(t, "/compare")
	for _, p := range []string{"/static/compare.js", "/static/compare.css"} {
		if code, _, _ := f.get(t, p); code != http.StatusOK {
			t.Errorf("%s: %d", p, code)
		}
	}
}

func TestCompareOnlyA(t *testing.T) {
	t.Parallel()
	f := setup(t)
	a := f.ids[0]
	body := f.page(t, "/compare?a="+a, "Choose a second run to compare "+a+" with.")
	if got := selected(t, body, "a"); got != a {
		t.Fatalf("picker a chose %q, want %s", got, a)
	}
	if got := selected(t, body, "b"); got != "" {
		t.Fatalf("picker b chose %q", got)
	}
	var j CompareJSON
	m := f.api(t, "/api/compare?a="+a, &j)
	if j.A == nil || j.A.ID != a || m["b"] != nil || len(j.Packages) != 0 {
		t.Fatalf("api %+v", m)
	}
}

func TestCompareBoth(t *testing.T) {
	t.Parallel()
	f := setup(t)
	a, b := f.ids[0], f.ids[2] // a1: 1.1 and 1.2; b1: 1.1
	body := f.page(t, "/compare?a="+a+"&b="+b)
	if selected(t, body, "a") != a || selected(t, body, "b") != b {
		t.Fatal("the pickers do not show the chosen runs")
	}
	// Every total of SPEC §7, side by side, with its difference and unit.
	want := map[string][3]string{
		"status":      {"finished", "finished", "no difference"},
		"wall":        {" s", " s", ""},
		"session":     {"2 min 30 s", "1 min 30 s", "-1 min 0 s"},
		"cost":        {"$4.10", "$0.60", "-$3.50"},
		"tokens":      {"37,850 tokens", "7,350 tokens", "-30,500 tokens"},
		"cache_share": {"83.3%", "83.3%", "no difference"},
		"done":        {"2 packages", "1 package", "-1 package"},
		"not_done":    {"0 packages", "0 packages", "no difference"},
		"resumes":     {"0 resumes", "0 resumes", "no difference"},
		"peak":        {"5.0 GiB", "1.0 GiB", "-4.0 GiB"},
	}
	row := regexp.MustCompile(`<tr data-key="([a-z_]+)"><th scope="row">[^<]+</th><td class="num"[^>]*>([^<]*)</td><td class="num"[^>]*>([^<]*)</td><td class="num cmp-diff[^"]*">([^<]*)`)
	got := map[string][3]string{}
	for _, m := range row.FindAllStringSubmatch(body, -1) {
		got[m[1]] = [3]string{m[2], m[3], m[4]}
	}
	if len(got) != len(want) {
		t.Fatalf("totals %v, want %d rows:\n%s", got, len(want), body)
	}
	for k, w := range want {
		g, ok := got[k]
		if !ok {
			t.Errorf("no total %s", k)
			continue
		}
		for i := range w {
			if !strings.Contains(g[i], w[i]) || g[i] == "" {
				t.Errorf("total %s: %q, want %q", k, g, w)
				break
			}
		}
	}
	// Packages matched by id with differences; the unmatched one under its run; links to every run and package.
	for _, w := range []string{
		`<tr data-pkg="1.1"><th scope="row">1.1</th>`,
		`<a class="cmp-open" href="/runs/` + a + `/1.1">`, `<a class="cmp-open" href="/runs/` + b + `/1.1">`,
		`<td class="num cmp-diff">no difference</td><td class="num cmp-diff better">-$1.00 <span class="cmp-pct">(-66.7%)</span> <span class="cmp-mark">better</span></td></tr>`,
		`<h2>Only in <a href="/runs/` + a + `">` + a + `</a></h2>`,
		`<table class="table data-table cmp-table cmp-only" data-run="` + a + `">`,
		`<tr data-pkg="1.2"><th scope="row"><a href="/runs/` + a + `/1.2">1.2</a></th>`,
		`<h2>Only in <a href="/runs/` + b + `">` + b + `</a></h2>`,
		"Every package of this run is also in the other one.",
		`<a href="/runs/` + b + `">` + b + `</a></th>`,
	} {
		if !strings.Contains(body, w) {
			t.Errorf("no %q in the page", w)
		}
	}
	if strings.Count(body, `data-pkg="1.2"`) != 1 {
		t.Error("1.2 is listed more than once")
	}

	var j CompareJSON
	f.api(t, "/api/compare?a="+a+"&b="+b, &j)
	if j.A == nil || j.B == nil || j.A.ID != a || j.B.ID != b || len(j.Totals) != 10 || len(j.Packages) != 2 {
		t.Fatalf("api %+v", j)
	}
	p := j.Packages[0]
	if p.ID != "1.1" || p.A == nil || p.B == nil || p.CostDiffUSD > -0.99 || p.CostDiffUSD < -1.01 || p.DurationDiffMS != 0 {
		t.Fatalf("matched package %+v", p)
	}
	if q := j.Packages[1]; q.ID != "1.2" || q.A == nil || q.B != nil {
		t.Fatalf("unmatched package %+v", q)
	}
	if j.A.Done != 2 || j.B.Done != 1 || j.A.PeakBytes != 5<<30 || j.A.SessionMS != 150000 {
		t.Fatalf("totals %+v", j.A)
	}
}

func TestCompareFilterNarrowsPickers(t *testing.T) {
	t.Parallel()
	f := setup(t)
	body := f.page(t, "/compare?q=project:"+storetest.ProjectB+"+colour:red&a="+f.ids[0], `<code>colour:red</code>: `)
	for _, name := range []string{"a", "b"} {
		got := strings.Join(options(t, body, name), " ")
		// The chosen run stays even when the filter leaves it out; the others are beta's.
		want := strings.Join([]string{f.ids[0], f.ids[3], f.ids[2]}, " ")
		if got != want {
			t.Errorf("picker %s offers %q, want %q", name, got, want)
		}
	}
	if !strings.Contains(body, `value="project:`+storetest.ProjectB+` colour:red"`) {
		t.Error("the filter box does not keep the filter")
	}
	body = f.page(t, "/compare?q=nothing-matches-this", "No run matches this filter.")
	if len(options(t, body, "a")) != 0 {
		t.Error("a run is offered that the filter does not keep")
	}
}

func TestCompareUnknownRun(t *testing.T) {
	t.Parallel()
	f := setup(t)
	for _, p := range []string{"/compare?a=no-such-run", "/compare?a=" + f.ids[0] + "&b=no-such-run", "/api/compare?a=no-such-run"} {
		code, _, body := f.get(t, p)
		if code != http.StatusNotFound || !strings.Contains(body, `There is no run \"no-such-run\".`) && !strings.Contains(body, `There is no run &#34;no-such-run&#34;.`) {
			t.Errorf("GET %s: %d\n%s", p, code, body)
		}
	}
}

func TestCompareSameRun(t *testing.T) {
	t.Parallel()
	f := setup(t)
	a := f.ids[0]
	body := f.page(t, "/compare?a="+a+"&b="+a, "Run "+a+" is chosen on both sides. Choose another run for one side to see the differences.")
	if strings.Contains(body, "cmp-totals") || strings.Contains(body, "no difference") {
		t.Fatal("a table of zeros for the same run")
	}
	var j CompareJSON
	f.api(t, "/api/compare?a="+a+"&b="+a, &j)
	if !j.Same || len(j.Totals) != 0 || len(j.Packages) != 0 || j.Message == "" {
		t.Fatalf("api %+v", j)
	}
}
