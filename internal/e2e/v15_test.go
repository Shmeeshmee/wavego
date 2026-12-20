package e2e

// The end-to-end scenarios of docs/v1.5/SPEC.md: after a real two-batch run the page answers every route and
// /api/overview holds the run; a setting written through the Settings endpoint reaches a waiting run, which
// then proceeds; a package that stops with containers keeps their logs on its page; and no page loads anything
// from another host or declares a fixed width wider than the content.

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// costs are the costs the fake sessions of the packages report, in dollars.
var costs = map[string]float64{"1.1": 0.25, "1.2": 0.5, "2.1": 1.0}

// costedPkg is a package that reports its cost from costs, then writes, commits and reports done.
func costedPkg(pkg string) []Step {
	return donePkg(pkg, Step{"usage": map[string]any{"input": 2000, "output": 400, "cache_read": 8000, "cache_write": 1000, "cost": costs[pkg]}})
}

// token is the write token of the served page.
func token(t *testing.T, base string) string {
	t.Helper()
	_, _, body := Get(t, base+"/settings")
	m := regexp.MustCompile(`<meta name="wavego-token" content="([0-9a-f]+)">`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no token in the Settings page:\n%s", body)
	}
	return m[1]
}

// postSettings posts a JSON body to /api/settings with the token (none when tok is "").
func postSettings(t *testing.T, base, tok, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest("POST", base+"/api/settings", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if tok != "" {
		req.Header.Set("X-Wavego-Token", tok)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(b)
}

// TestE2EPageAfterTwoBatchRun: after a two-batch run against the fake session, `wavego serve` answers the
// queue, the Overview (also filtered), the run, a package, Settings and the old addresses, and /api/overview
// holds the run's cost and packages. Every page is then checked for other hosts and widths.
func TestE2EPageAfterTwoBatchRun(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	for _, b := range Batches {
		for _, p := range b {
			h.Script(p, costedPkg(p))
		}
	}
	mustRun(t, h, 0, "run", Plan, "--all")
	assertFinished(t, h)
	st, _ := state(t, h)
	base := h.Serve()

	pages := []struct{ path, want string }{
		{"/", st.ID},
		{"/overview", st.ID},
		{"/overview?q=status:finished&range=24h", st.ID},
		{"/runs/" + st.ID, "2.1"},
		{"/runs/" + st.ID + "/1.2", "1.2"},
		{"/runs/" + st.ID + "/batch-1", "batch-1"},
		{"/settings", "memory.max_sessions"},
		{"/graphs", "Overview"},
		{"/weekly?project=" + filepath.Base(h.Repo), "project:" + filepath.Base(h.Repo)},
	}
	for _, p := range pages {
		code, resp, body := Get(t, base+p.path)
		if code != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") || !strings.Contains(body, p.want) {
			t.Errorf("GET %s: %d %s, want 200 with %q\n%s", p.path, code, resp.Header.Get("Content-Type"), p.want, body)
		}
	}
	// A filter that leaves the run out says so in words.
	if _, _, body := Get(t, base+"/overview?q=status:stopped&range=24h"); strings.Contains(body, `href="/runs/`+st.ID+`"`) ||
		!strings.Contains(body, "No run started in this range with this filter") {
		t.Errorf("the Overview filtered on stopped runs still lists %s or has no empty sentence", st.ID)
	}

	var run struct {
		Run struct {
			CostUSD  float64 `json:"cost_usd"`
			Packages int     `json:"packages"`
		} `json:"run"`
	}
	getJSON(t, base+"/api/runs/"+st.ID, &run)
	var sum float64
	for _, c := range costs {
		sum += c
	}
	if run.Run.CostUSD < sum {
		t.Fatalf("the run costs $%.2f, less than its packages' $%.2f", run.Run.CostUSD, sum)
	}
	var ov struct {
		Totals core.Cards `json:"totals"`
		Charts []struct {
			ID     string   `json:"id"`
			Open   []string `json:"open"`
			Series []struct {
				Data []float64 `json:"data"`
			} `json:"series"`
		} `json:"charts"`
		Projects []string `json:"projects"`
	}
	raw := getJSON(t, base+"/api/overview?q="+url.QueryEscape("status:finished")+"&range=24h", &ov)
	if ov.Totals.Runs != 1 || math.Abs(ov.Totals.Cost-run.Run.CostUSD) > 1e-6 || ov.Totals.PackagesDone != 3 {
		t.Errorf("overview totals %+v, want 1 run, $%.2f, 3 packages done\n%s", ov.Totals, run.Run.CostUSD, raw)
	}
	if len(ov.Projects) != 1 || ov.Projects[0] != filepath.Base(h.Repo) {
		t.Errorf("overview projects %q", ov.Projects)
	}
	// The most expensive packages hold the run's three (and its integrations), each with its cost and a link to its page.
	got := map[string]float64{}
	for _, c := range ov.Charts {
		if c.ID != "expensive" || len(c.Series) != 1 {
			continue
		}
		for i, o := range c.Open {
			if pkg, ok := strings.CutPrefix(o, "/runs/"+st.ID+"/"); ok && i < len(c.Series[0].Data) {
				got[pkg] = c.Series[0].Data[i]
			}
		}
	}
	for pkg := range got {
		if _, ok := costs[pkg]; !ok && !strings.HasPrefix(pkg, "batch-") {
			t.Errorf("the most expensive packages name %s, which is not of the run\n%s", pkg, raw)
		}
	}
	for pkg, c := range costs {
		if math.Abs(got[pkg]-c) > 1e-6 {
			t.Errorf("package %s costs $%.2f on the Overview, want $%.2f", pkg, got[pkg], c)
		}
	}

	paths := []string{"/", "/overview", "/overview?q=status:finished&range=24h", "/overview?range=all&bucket=day",
		"/overview?q=nosuchkey:x", "/runs/" + st.ID, "/runs/" + st.ID + "?sort=cost", "/runs/" + st.ID + "/1.1",
		"/runs/" + st.ID + "/batch-2", "/settings", "/graphs", "/weekly", "/runs/" + st.ID + "/1.1/containers",
		"/runs/" + st.ID + "/all/containers", "/no-such-page"}
	checkPages(t, base, paths)
}

// TestE2ESettingReachesWaitingRun: a run waits because the memory reserve leaves no room; the reserve lowered
// through POST /api/settings, with the page's token, reaches its supervisor without a restart and the run
// finishes. A write without the token is refused and changes nothing.
func TestE2ESettingReachesWaitingRun(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	h.SetMemAvailable(2560 << 20) // reserve 1G + a first estimate of 2G does not fit; reserve 256M + 2G does
	base := h.Serve()
	tok := token(t, base)
	detached(t, h, "run", Plan, "--all")
	waitFor(t, h, "the queue to hold a package for memory", func([]core.Event) bool {
		out, _ := h.Run("queue")
		return strings.Contains(out, "memory: needs")
	})
	before, err := os.ReadFile(h.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if code, body := postSettings(t, base, "", `{"memory.reserve": "256M"}`); code != http.StatusForbidden {
		t.Fatalf("a write without the token: %d %s", code, body)
	}
	if b, _ := os.ReadFile(h.ConfigPath()); string(b) != string(before) {
		t.Fatal("a refused write changed the config")
	}
	if evs := readEvents(t, onlyRun(t, h)); count(evs, core.EvPkgAdmitted, "") != 0 {
		t.Fatal("a package was admitted before the setting changed")
	}
	if code, body := postSettings(t, base, tok, `{"memory.reserve": "256M"}`); code != http.StatusOK {
		t.Fatalf("the write was refused: %d %s", code, body)
	}
	after, err := os.ReadFile(h.ConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(string(before), `reserve = "1G"`, `reserve = "256M"`, 1); string(after) != want {
		t.Errorf("the config is not the old one with only the reserve changed:\n%s\nwant\n%s", after, want)
	}
	evs := waitFor(t, h, "the run to end", finishedRuns(1))
	changed := false
	for _, e := range evs {
		var d core.SettingsChangedData
		if e.Type == core.EvSettingsChanged && e.Decode(&d) == nil && strings.Contains(strings.Join(d.Keys, " "), "memory.reserve") {
			changed = true
		}
	}
	if !changed {
		t.Errorf("no settings.changed event names memory.reserve\n%s", dump(t, h))
	}
	waitFor(t, h, "the background run's RUN-REPORT.md", func([]core.Event) bool {
		_, err := os.Stat(filepath.Join(onlyRun(t, h), "RUN-REPORT.md"))
		return err == nil
	})
	assertFinished(t, h)
}

// TestE2EStoppedPackageKeepsContainerLogs: a package that stops while its worktree has a container gets the
// container's list and log saved before the container is stopped; once the container is gone its page's
// panel shows the saved list, marked so, and the log with its error line marked.
func TestE2EStoppedPackageKeepsContainerLogs(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	calls := h.FakeDocker("1.2")
	h.Script("1.2", []Step{
		{"write": "fake/1.2.txt", "text": "half\n"},
		{"commit": "e2e(1.2): half"},
		{"report": "PACKAGE: 1.2\nSTATUS: stopped\nSTOP REASON: the database does not start\n"},
	})
	mustRun(t, h, 1, "run", Plan, "--all")
	st, _ := state(t, h)
	if p := pkgState(st, "1.2"); p == nil || p.Status == core.PkgDone {
		t.Fatalf("1.2 %+v, want not done", p)
	}
	dir := filepath.Join(onlyRun(t, h), "packages", "1.2", "containers")
	var saved []core.Container
	b, err := os.ReadFile(filepath.Join(dir, "containers.json"))
	if err != nil || json.Unmarshal(b, &saved) != nil || len(saved) != 1 || saved[0].Service != "db" {
		t.Fatalf("containers.json: %v %s", err, b)
	}
	if log, err := os.ReadFile(filepath.Join(dir, "db.log")); err != nil || !strings.Contains(string(log), "password authentication failed") {
		t.Fatalf("db.log: %v %s", err, log)
	}
	if c, err := os.ReadFile(filepath.Join(calls, "calls")); err != nil || !strings.Contains(string(c), "stop "+FakeDockerID) {
		t.Fatalf("the container was not stopped: %v\n%s", err, c)
	}

	base := h.Serve()
	pkgPath := "/runs/" + st.ID + "/1.2"
	if _, _, body := Get(t, base+pkgPath); !strings.Contains(body, `<section id="containers" data-run="`+st.ID+`" data-pkg="1.2"></section>`) ||
		!strings.Contains(body, `/static/containers.js`) {
		t.Fatalf("the package page has no containers section:\n%s", body)
	}
	_, _, panel := Get(t, base+pkgPath+"/containers")
	for _, want := range []string{"Saved when the package stopped", "repo-e2e-1-2-db-1", "postgres:16", "?log=db"} {
		if !strings.Contains(panel, want) {
			t.Errorf("the panel has no %q:\n%s", want, panel)
		}
	}
	_, _, logPanel := Get(t, base+pkgPath+"/containers?log=db")
	if !regexp.MustCompile(`log-line log-error"[^>]*><span class="log-n">2</span> FATAL:  password authentication failed`).MatchString(logPanel) ||
		!strings.Contains(logPanel, "database system is starting up") {
		t.Errorf("the saved log is not shown with its error line marked:\n%s", logPanel)
	}
	var lines struct {
		Lines []struct {
			Text  string `json:"text"`
			Error bool   `json:"error"`
		} `json:"lines"`
	}
	getJSON(t, base+"/api"+pkgPath+"/containers/db/logs?errors=1", &lines)
	if len(lines.Lines) != 1 || !lines.Lines[0].Error || !strings.Contains(lines.Lines[0].Text, "FATAL") {
		t.Errorf("errors only: %+v", lines.Lines)
	}
	checkPages(t, base, []string{pkgPath, pkgPath + "/containers", pkgPath + "/containers?log=db", "/runs/" + st.ID})
}

// getJSON fetches url, fails unless it answers 200 with JSON, decodes it into v and returns the body.
func getJSON(t *testing.T, u string, v any) string {
	t.Helper()
	code, resp, body := Get(t, u)
	if code != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("GET %s: %d %s\n%s", u, code, resp.Header.Get("Content-Type"), body)
	}
	if err := json.Unmarshal([]byte(body), v); err != nil {
		t.Fatalf("GET %s: %v\n%s", u, err, body)
	}
	return body
}

var (
	loadTag    = regexp.MustCompile(`(?i)<(script|link|img|iframe|source|embed|object|video|audio|track|form)\b[^>]*>`)
	loadAttr   = regexp.MustCompile(`(?i)\b(src|href|data|srcset|action|poster)\s*=\s*"([^"]*)"`)
	styleAttr  = regexp.MustCompile(`(?i)\bstyle\s*=\s*"([^"]*)"`)
	styleBlock = regexp.MustCompile(`(?is)<style\b[^>]*>(.*?)</style>`)
	sizeAttr   = regexp.MustCompile(`(?i)<(input|textarea|select)\b[^>]*\b(size|cols)\s*=\s*"(\d+)"`)
	widthAttr  = regexp.MustCompile(`(?i)<\w+\b[^>]*\bwidth\s*=\s*"(\d+)"`)
	comment    = regexp.MustCompile(`(?s)/\*.*?\*/`)
)

// checkPages fetches every path and fails when a page loads anything from another host, has no
// Content-Security-Policy that keeps it to its own host, or declares a fixed width wider than the content.
func checkPages(t *testing.T, base string, paths []string) {
	t.Helper()
	bound := contentBound(t, base)
	assets := map[string]bool{}
	for _, p := range paths {
		_, resp, body := Get(t, base+p)
		if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'self'") {
			t.Errorf("%s: Content-Security-Policy %q", p, csp)
		}
		for _, tag := range loadTag.FindAllString(body, -1) {
			for _, a := range loadAttr.FindAllStringSubmatch(tag, -1) {
				v := a[2]
				if strings.HasPrefix(v, "//") || regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*:`).MatchString(v) {
					t.Errorf("%s loads %q from elsewhere", p, v)
				}
				if strings.HasPrefix(v, "/static/") {
					assets[strings.SplitN(v, "?", 2)[0]] = true
				}
			}
		}
		for _, bad := range []string{"url(http", "url(//", "@import", `fetch("http`, "fetch('http"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s contains %q", p, bad)
			}
		}
		var decls []string
		for _, m := range styleAttr.FindAllStringSubmatch(body, -1) {
			decls = append(decls, m[1])
		}
		for _, m := range styleBlock.FindAllStringSubmatch(body, -1) {
			decls = append(decls, m[1])
		}
		for _, d := range decls {
			if w, what := widest(d); w > bound {
				t.Errorf("%s: %q is %.0fpx wide, wider than the content's %.0fpx", p, what, w, bound)
			}
		}
		for _, m := range sizeAttr.FindAllStringSubmatch(body, -1) {
			n, _ := strconv.Atoi(m[3])
			if w := float64(n) * chPx; w > bound {
				t.Errorf("%s: a field of %s=%d is about %.0fpx wide, wider than the content's %.0fpx", p, m[2], n, w, bound)
			}
		}
		for _, m := range widthAttr.FindAllStringSubmatch(body, -1) {
			if n, _ := strconv.Atoi(m[1]); float64(n) > bound {
				t.Errorf("%s: an element of width=%d is wider than the content's %.0fpx", p, n, bound)
			}
		}
	}
	if !assets["/static/style.css"] || !assets["/static/app.js"] {
		t.Fatalf("the pages load no stylesheet or script: %v", assets)
	}
	for a := range assets {
		code, _, body := Get(t, base+a)
		if code != http.StatusOK {
			t.Errorf("%s: %d", a, code)
			continue
		}
		if a == "/static/chart.umd.min.js" {
			continue // the bundled chart library; it is loaded from here
		}
		for _, bad := range []string{"http://", "https://", "@import", "url(//"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s names another host (%q)", a, bad)
			}
		}
		if strings.HasSuffix(a, ".css") {
			for _, rule := range regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`).FindAllStringSubmatch(comment.ReplaceAllString(body, ""), -1) {
				if strings.Contains(rule[1], ":root") {
					continue
				}
				if w, what := widest(rule[2]); w > bound {
					t.Errorf("%s: %s { %s } is %.0fpx wide, wider than the content's %.0fpx", a, strings.TrimSpace(rule[1]), what, w, bound)
				}
			}
		}
	}
}

// Sizes used to turn em and ch into pixels: the body text of the stylesheet's type scale.
const (
	emPx = 16.0 // above the body's 14px: an upper bound for every text that is not a heading or a card value
	chPx = 0.6 * 14.0
)

var (
	widthProp  = regexp.MustCompile(`(?i)(?:^|;|\s)((?:min-)?width|flex-basis|flex|grid-template-columns|inline-size|min-inline-size)\s*:\s*([^;]+)`)
	length     = regexp.MustCompile(`(\d*\.?\d+)(px|rem|em|ch)\b`)
	minPercent = regexp.MustCompile(`min\([^()]*%[^()]*\)`)
)

// widest is the widest fixed length any width declaration in decls asks for, in pixels, with the declaration.
// A min() with a percentage in it never overflows and is left out.
func widest(decls string) (float64, string) {
	var w float64
	var what string
	for _, m := range widthProp.FindAllStringSubmatch(decls, -1) {
		v := minPercent.ReplaceAllString(m[2], "")
		for _, l := range length.FindAllStringSubmatch(v, -1) {
			n, _ := strconv.ParseFloat(l[1], 64)
			switch l[2] {
			case "em", "rem":
				n *= emPx
			case "ch":
				n *= chPx
			}
			if n > w {
				w, what = n, strings.TrimSpace(m[1]+": "+m[2])
			}
		}
	}
	return w, what
}

// contentBound is the narrowest content width the stylesheet declares: --content-min less the widest gutter
// on both sides. The stylesheet must also give main the full width and that minimum.
func contentBound(t *testing.T, base string) float64 {
	t.Helper()
	_, _, css := Get(t, base+"/static/style.css")
	css = comment.ReplaceAllString(css, "")
	px := func(name, re string) float64 {
		m := regexp.MustCompile(re).FindStringSubmatch(css)
		if m == nil {
			t.Fatalf("the stylesheet declares no %s", name)
		}
		n, _ := strconv.ParseFloat(m[1], 64)
		return n
	}
	min := px("--content-min", `--content-min:\s*(\d+)px`)
	gutter := px("--gutter", `--gutter:\s*clamp\([^,]+,[^,]+,\s*(\d+)px\)`)
	if !regexp.MustCompile(`(?m)^main\s*\{[^}]*\bwidth:\s*100%;[^}]*min-width:\s*var\(--content-min\)`).MatchString(css) {
		t.Fatal("main does not take the full width with --content-min as its least")
	}
	if min-2*gutter < 400 {
		t.Fatalf("--content-min %.0fpx leaves %.0fpx between the gutters", min, min-2*gutter)
	}
	return min - 2*gutter
}

// TestWidestReadsFixedWidths: the width check finds fixed widths in every unit it knows and leaves out what
// cannot overflow.
func TestWidestReadsFixedWidths(t *testing.T) {
	fullSet(t)
	for _, c := range []struct {
		decls string
		want  float64
	}{
		{"width: 900px", 900},
		{"color: red; min-width: 40em", 40 * emPx},
		{"flex: 0 0 15em", 15 * emPx},
		{"grid-template-columns: repeat(auto-fill, minmax(min(100%, 30em), 1fr))", 0},
		{"grid-template-columns: repeat(auto-fill, minmax(700px, 1fr))", 700},
		{"width: .55em; height: 900px", .55 * emPx},
		{"max-width: 2000px; width: 100%", 0},
		{"--c: #123456", 0},
	} {
		if got, _ := widest(c.decls); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("widest(%q) = %v, want %v", c.decls, got, c.want)
		}
	}
}
