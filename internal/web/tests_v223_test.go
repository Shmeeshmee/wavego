package web

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
	"github.com/Shmeeshmee/wavego/internal/testrun"
)

// The Tests tab of v2.23 (SPEC T4).

const testFindings = `[
 {"title": "Login fails on submit", "area": "auth", "severity": "high", "steps": ["open /login", "sign in as the test user"],
  "expected": "the dashboard", "actual": "a 500 page", "evidence": ["shots/login.png", "logs/server.log"]},
 {"title": "Slow profile", "area": "auth", "severity": "low", "evidence": ["missing.png"]}
]`

// seedTestRun writes a finished staging test run of two areas following a deploy, a land, a flow and a plan
// run: auth with two findings, one filed and one seen again, and checkout with none. It returns its id and
// its folder.
func seedTestRun(t *testing.T, f *fixture) (string, string) {
	t.Helper()
	r, err := f.st.CreateRun(core.RunMeta{Repo: storetest.RepoA, Prefix: core.TestPrefix, Options: map[string]string{
		TestOptWhere: "staging", TestOptCommit: "abcdef0123456789", TestOptDeploy: "deploy-20261220-100000",
		TestOptLand: "land-20261220-090000", TestOptFlow: "flow-7", TestOptPlanRun: "wgo34-20261219-080000"}})
	if err != nil {
		t.Fatal(err)
	}
	pkgs := []core.PackageID{"auth", "checkout"}
	second := testrun.Finding{Title: "Slow profile", Area: "auth"}
	for _, e := range []core.Event{
		ev(core.EvRunStarted, 0, "", core.RunStartedData{ID: r.ID(), Project: storetest.ProjectA, Repo: storetest.RepoA,
			Prefix: core.TestPrefix, Batches: [][]core.PackageID{pkgs}}),
		ev(core.EvBatchStarted, 1, "", core.BatchStartedData{Packages: pkgs}),
		ev(core.EvTestStarted, 0, "", core.TestStartedData{Where: "staging", Commit: "abcdef0123456789", Areas: []string{"auth", "checkout"}}),
		ev(core.EvPkgQueued, 1, "auth", core.PkgQueuedData{Lease: "l1"}),
		ev(core.EvPkgQueued, 1, "checkout", core.PkgQueuedData{Lease: "l2"}),
		ev(core.EvPkgFinalized, 1, "auth", core.PkgFinalizedData{Verdict: core.PkgDone}),
		ev(core.EvPkgFinalized, 1, "checkout", core.PkgFinalizedData{Verdict: core.PkgDone}),
		ev(core.EvTestArea, 1, "auth", core.TestAreaData{Area: "auth", Status: core.PkgDone, Findings: 2}),
		ev(core.EvTestArea, 1, "checkout", core.TestAreaData{Area: "checkout", Status: core.PkgDone}),
		// the second finding's event names it by fingerprint, so it goes to it although it comes first
		ev(core.EvTestFiled, 1, "auth", map[string]any{"area": "auth", "url": "https://github.com/acme/app/issues/31", "again": true,
			"fingerprint": testrun.Fingerprint(second)}),
		ev(core.EvTestFiled, 1, "auth", core.TestFiledData{Area: "auth", URL: "https://github.com/acme/app/issues/30"}),
		ev(core.EvTestFinished, 0, "", core.TestFinishedData{Findings: 2, Filed: 2}),
		ev(core.EvRunFinished, 0, "", core.RunFinishedData{Status: core.RunFinished}),
	} {
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	auth := filepath.Join(r.Dir(), "packages", "auth")
	write(t, filepath.Join(auth, testrun.FindingsFile), testFindings)
	write(t, filepath.Join(auth, "report.md"), "PACKAGE: auth\nSTATUS: done\nAUTH-REPORT\n")
	write(t, filepath.Join(auth, "shots", "login.png"), "\x89PNG-fake")
	write(t, filepath.Join(auth, "logs", "server.log"), "GET /login 500\nSERVER-LOG-LINE\n")
	write(t, filepath.Join(r.Dir(), "packages", "checkout", "report.md"), "PACKAGE: checkout\nSTATUS: done\n")
	write(t, filepath.Join(r.Dir(), "packages", "checkout", testrun.FindingsFile), "[]")
	return r.ID(), r.Dir()
}

// TestTestsPageList: /tests lists the test runs newest first with what they tested and where, the commit,
// the areas, the result in words and what they followed; plan runs are not on it.
func TestTestsPageList(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.page(t, "/tests", TestsEmpty)
	older, _ := seedTestRun(t, f)
	f.clk.Advance(time.Hour)
	newer, _ := seedTestRun(t, f)
	body := f.page(t, "/tests", "<h1>Tests</h1>",
		`<a class="heading-title" href="/tests/`+newer+`">Tested auth and checkout, staging</a>`, `href="/tests/`+older+`"`,
		`<code title="abcdef0123456789">abcdef0</code>`,
		`<span class="badge badge-done" title="done">auth</span><span class="badge badge-done" title="done">checkout</span>`,
		`>2 findings, all filed</span>`,
		`after flow <a class="link" href="/flows?flow=flow-7" title="flow-7">flow-7</a>`,
		`<a href="/tests" class="here" aria-current="page">Tests</a>`)
	if strings.Index(body, "/tests/"+newer) > strings.Index(body, "/tests/"+older) {
		t.Error("the test runs are not newest first")
	}
	if strings.Contains(body, f.ids[0]) {
		t.Error("a plan run is on the Tests page")
	}
	var p TestsPage
	f.api(t, "/api/tests", &p)
	if p.All != 2 || len(p.Rows) != 2 || p.Rows[0].ID != newer {
		t.Fatalf("api: %+v", p)
	}
	row := p.Rows[0]
	if row.Where != "staging" || row.Commit != "abcdef0123456789" || row.Findings != 2 || row.Filed != 2 ||
		len(row.Areas) != 2 || row.Areas[0] != (TestAreaRow{Name: "auth", Pkg: "auth", Status: "done", Findings: 2}) ||
		len(row.Follows) != 4 || row.Follows[0] != (TestLink{Kind: "deploy", ID: "deploy-20261220-100000", URL: "/runs/deploy-20261220-100000"}) {
		t.Errorf("api row: %+v", row)
	}
}

// TestTestRunPage: /tests/<run> shows each area's report, the findings with steps, expected and actual, the
// screenshot inline from the run folder, the log as text, and the issue each became.
func TestTestRunPage(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id, _ := seedTestRun(t, f)
	files := "/tests/" + id + "/files/auth/"
	body := f.page(t, "/tests/"+id, `<h1><span class="heading">`, "Tested auth and checkout, staging", `<span class="heading-sub">`+id+`</span>`, "AUTH-REPORT", "Login fails on submit", "<li>open /login</li>",
		"the dashboard", "a 500 page", `<img src="`+files+`shots/login.png" alt="shots/login.png"`,
		`<a href="`+files+`logs/server.log">logs/server.log</a>`, "SERVER-LOG-LINE",
		`filed: <a href="https://github.com/acme/app/issues/30">`,
		`seen again: <a href="https://github.com/acme/app/issues/31">`,
		"missing.png: not in the run's folder", "no findings",
		`deploy <a class="link" href="/runs/deploy-20261220-100000"`, `land <a class="link" href="/runs/land-20261220-090000"`,
		`flow <a class="link" href="/flows?flow=flow-7"`, `plan run <a class="link" href="/runs/wgo34-20261219-080000"`, `<a href="/tests" class="here" aria-current="page">Tests</a>`)
	// the first finding's issue is #30, the second's #31
	if i, j := strings.Index(body, "Login fails on submit"), strings.Index(body, "issues/30"); i < 0 || j < i ||
		j > strings.Index(body, "Slow profile") {
		t.Error("issue #30 is not on the first finding")
	}
	var p TestsRunPage
	f.api(t, "/api/tests/"+id, &p)
	if len(p.Areas) != 2 || len(p.Areas[0].List) != 2 || len(p.Areas[1].List) != 0 {
		t.Fatalf("api: %+v", p)
	}
	a := p.Areas[0].List[0]
	if a.Filed == nil || a.Filed.URL != "https://github.com/acme/app/issues/30" || a.Filed.Again ||
		len(a.Evidence) != 2 || !a.Evidence[0].Image || a.Evidence[1].Image || !strings.Contains(a.Evidence[1].Text, "SERVER-LOG-LINE") {
		t.Errorf("first finding: %+v", a)
	}
	if b := p.Areas[0].List[1]; b.Filed == nil || !b.Filed.Again || !b.Evidence[0].Missing {
		t.Errorf("second finding: %+v", b)
	}
	// a run that is not a test run is not found
	if code, _, _ := f.get(t, "/tests/"+f.ids[0]); code != http.StatusNotFound {
		t.Errorf("a plan run on /tests: %d", code)
	}
	if code, _, _ := f.get(t, "/api/tests/no-such-run"); code != http.StatusNotFound {
		t.Errorf("an unknown run: %d", code)
	}
}

// TestTestFiles: evidence is served from the run folder, images as their type and logs as text; a path that
// leaves the folder, by ".." or by a symbolic link, is refused.
func TestTestFiles(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id, dir := seedTestRun(t, f)
	files := "/tests/" + id + "/files/auth/"
	code, ct, body := f.get(t, files+"shots/login.png")
	if code != http.StatusOK || ct != "image/png" || body != "\x89PNG-fake" {
		t.Errorf("the screenshot: %d %s %q", code, ct, body)
	}
	code, ct, body = f.get(t, files+"logs/server.log")
	if code != http.StatusOK || !strings.HasPrefix(ct, "text/plain") || !strings.Contains(body, "SERVER-LOG-LINE") {
		t.Errorf("the log: %d %s %q", code, ct, body)
	}
	// outside the run folder: a secret beside it, reached by ".." and by a link
	secret := filepath.Join(filepath.Dir(dir), "secret.txt")
	write(t, secret, "OUTSIDE-SECRET")
	if err := os.Symlink(secret, filepath.Join(dir, "packages", "auth", "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(dir), filepath.Join(dir, "packages", "auth", "up")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		files + "..%2F..%2F..%2Fsecret.txt",
		files + "shots%2F..%2F..%2F..%2F..%2Fsecret.txt",
		files + "link.txt",
		files + "up/secret.txt",
		files + "%2Fetc%2Fpasswd",
		"/tests/" + id + "/files/..%2F..%2F/secret.txt",
		"/tests/" + id + "/files/nobody/report.md",
		"/tests/" + f.ids[0] + "/files/1.1/report.md",
	} {
		code, _, body := f.get(t, p)
		if code == http.StatusOK || strings.Contains(body, "OUTSIDE-SECRET") {
			t.Errorf("%s: %d, want it refused\n%s", p, code, body)
		}
	}
	// files of the package's folder other than evidence are still inside the run folder
	if code, _, body := f.get(t, files+"report.md"); code != http.StatusOK || !strings.Contains(body, "AUTH-REPORT") {
		t.Errorf("report.md: %d", code)
	}
}

// TestTestsNavigation: the Tests link sits between Flows and Settings on every page.
func TestTestsNavigation(t *testing.T) {
	t.Parallel()
	f := setup(t)
	for _, p := range []string{"/", "/tickets", "/tests"} {
		body := f.page(t, p, `<a href="/tests"`)
		fl, ts, se := strings.Index(body, `<a href="/flows"`), strings.Index(body, `<a href="/tests"`), strings.Index(body, `<a href="/settings"`)
		if fl < 0 || se < 0 || fl > ts || ts > se {
			t.Errorf("%s: the Tests link is not between Flows and Settings: %d %d %d", p, fl, ts, se)
		}
	}
	if body := f.page(t, "/tickets"); strings.Contains(body, `href="/tests" class="here"`) {
		t.Error("the Tests link is marked on another page")
	}
}
