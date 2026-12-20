package web

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/filterq"
)

// The side panel of v2.6 (SPEC §1 V6, V7): the Type facet without the integration, "none" read "no type" and
// last; the integration counted under Kind; values at 0 dimmed and last.

// typedQuery is sideQuery with the type and kind facets counted.
func typedQuery() *fakeOvQuery {
	q := sideQuery()
	q.ov.Facets["type"] = []core.FacetValue{{Value: "none", Count: 22}, {Value: "feature", Count: 7}, {Value: "integration", Count: 5},
		{Value: "docs", Count: 1}}
	q.ov.Facets["kind"] = []core.FacetValue{{Value: "integration", Count: 23}, {Value: "plan", Count: 20}, {Value: "land", Count: 0}}
	return q
}

// TestSidebarTypeAndKind: "integration" is not a type but a kind, counted under Kind and picking the runs
// with an integration (kind:integration, v2.7 SPEC §5 K1); "none" reads "no type" and comes after every
// other type.
func TestSidebarTypeAndKind(t *testing.T) {
	s := ovServer(t, typedQuery())
	parseFilter, toggleTerm = filterq.Parse, filterq.Toggle
	body := getOK(t, s, "/overview")

	g := sideGroup(t, body, "type")
	names, lines := sideValues(g)
	if has(names, "integration") {
		t.Errorf("the Type facet lists integration: %v", names)
	}
	if len(names) == 0 || names[len(names)-1] != "none" {
		t.Fatalf("type values %v: none should come last", names)
	}
	if names[0] != "feature" || names[1] != "docs" {
		t.Errorf("type values %v: most runs first", names)
	}
	none := lines["none"]
	if !strings.Contains(none, `<span class="facet-name">no type</span>`) || !strings.Contains(none, `<span class="facet-count">22</span>`) ||
		!strings.Contains(none, `aria-label="only no type"`) {
		t.Errorf("none reads: %s", none)
	}

	k := sideGroup(t, body, "kind")
	kn, kl := sideValues(k)
	if strings.Join(kn, " ") != "integration plan land" {
		t.Errorf("kind values %v: most first, those at 0 last", kn)
	}
	in := kl["integration"]
	if !strings.Contains(in, `<span class="facet-count">23</span>`) || strings.Contains(in, "is-zero") {
		t.Errorf("integration under Kind: %s", in)
	}
	link := regexp.MustCompile(`<a class="pick" href="([^"]*)"`).FindStringSubmatch(in)
	if link == nil {
		t.Fatalf("no link: %s", in)
	}
	if u, _ := url.Parse(html.UnescapeString(link[1])); u.Query().Get("q") != "kind:integration" {
		t.Errorf("integration picks %s, want kind:integration", u)
	}
	if !strings.Contains(kl["land"], "is-zero") {
		t.Errorf("land at 0 should be dimmed: %s", kl["land"])
	}

	// asked for, as kind:integration or as a saved view's type:integration (K2): checked under Kind, its
	// active count there and not under Type
	for _, c := range []struct{ q, uncheck, only string }{
		{"kind:integration", "", "kind:integration"},
		{"type:integration", "", "type:integration kind:integration"},
	} {
		body = getOK(t, s, "/overview?q="+url.QueryEscape(c.q))
		k = sideGroup(t, body, "kind")
		_, kl = sideValues(k)
		if !strings.Contains(kl["integration"], "is-active") || !strings.Contains(kl["integration"], " checked") {
			t.Errorf("%s: integration asked for: %s", c.q, kl["integration"])
		}
		if !strings.Contains(k, `<h3>Kind</h3> <span class="facet-count" title="active values">1</span>`) {
			t.Errorf("%s: the Kind group should count the integration as active:\n%s", c.q, k)
		}
		if g := sideGroup(t, body, "type"); strings.Contains(g, "active values") || strings.Contains(g, `data-value="integration"`) {
			t.Errorf("%s: the Type group:\n%s", c.q, g)
		}
		link := regexp.MustCompile(`<a class="pick" href="([^"]*)"`).FindStringSubmatch(kl["integration"])
		if u, _ := url.Parse(html.UnescapeString(link[1])); u.Query().Get("q") != c.uncheck {
			t.Errorf("%s: unchecking integration gives %s", c.q, u)
		}
		om := regexp.MustCompile(`<a class="facet-only" href="([^"]*)"`).FindStringSubmatch(kl["integration"])
		if u, _ := url.Parse(html.UnescapeString(om[1])); u.Query().Get("q") != c.only {
			t.Errorf("%s: only integration: %s", c.q, u)
		}
	}
	// left out, either way: marked under Kind, and its link takes the term away
	for _, q := range []string{"-kind:integration", "-type:integration"} {
		body = getOK(t, s, "/overview?q="+url.QueryEscape(q))
		_, kl = sideValues(sideGroup(t, body, "kind"))
		if !strings.Contains(kl["integration"], "is-negated") {
			t.Errorf("%s: integration left out: %s", q, kl["integration"])
		}
		link := regexp.MustCompile(`<a class="pick" href="([^"]*)"`).FindStringSubmatch(kl["integration"])
		if u, _ := url.Parse(html.UnescapeString(link[1])); u.Query().Get("q") != "" {
			t.Errorf("%s: the link of integration gives %s", q, u)
		}
	}
}

// TestSidebarZeroDimmedLast: values at 0 carry is-zero, come after the others, and the style dims them.
func TestSidebarZeroDimmedLast(t *testing.T) {
	s := ovServer(t, typedQuery())
	parseFilter, toggleTerm = filterq.Parse, filterq.Toggle
	body := getOK(t, s, "/overview")
	for _, key := range []string{"status", "kind", "type"} {
		names, lines := sideValues(sideGroup(t, body, key))
		zero := false
		for _, n := range names {
			z := strings.Contains(lines[n], "is-zero")
			if z != strings.Contains(lines[n], `<span class="facet-count">0</span>`) {
				t.Errorf("%s %s: is-zero without a count of 0: %s", key, n, lines[n])
			}
			if zero && !z && !(key == "type" && n == "none") {
				t.Errorf("%s: %s counted after a value at 0: %v", key, n, names)
			}
			zero = zero || z
		}
	}
	css := readStatic(t, "sidebar.css")
	if !regexp.MustCompile(`\.facet-value\.is-zero \.pick, \.facet-value\.is-zero \.facet-count \{ opacity: \.6; \}`).MatchString(css) {
		t.Error("sidebar.css does not dim the values at 0")
	}
}
