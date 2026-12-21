package web

// The Tests tab (v2.23 SPEC T4): /tests lists the recent test runs, newest first, and /tests/<run> shows one
// run's areas with their reports, the findings with their evidence and the issue or ticket each became;
// /api/tests and /api/tests/<run> answer the same as JSON. Evidence is served from the run's folder only,
// through /tests/<run>/files/<area package>/<path>.
//
// What a test run is made of: its run.json options (where, commit, and what it follows: deploy, land, flow,
// plan_run), its events (test.started, test.area, test.filed, test.finished) and, per area package, the
// session's report.md and findings.json in the package's folder, the evidence beside it.

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/testrun"
)

// TestsEmpty is the sentence of the Tests page when there is no test run.
const TestsEmpty = "There are no test runs. A repository with a .wavego/TESTS.md is tested after every successful staging " +
	"deploy, or on demand with wavego test (--local or --staging)."

// TestLogMax is how much of a log the run page shows inline; the rest is behind the file's link.
const TestLogMax = 64 << 10

// The run.json options of a test run this page reads.
const (
	TestOptWhere   = "where"
	TestOptCommit  = "commit"
	TestOptDeploy  = "after_deploy"
	TestOptLand    = "after_land"
	TestOptFlow    = "after_flow"
	TestOptPlanRun = "after_plan_run"
)

// TestLink is one run a test run follows: its kind (deploy, land, flow, plan run), its id and its page.
type TestLink struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	URL  string `json:"url"`
}

// TestAreaRow is one area of a test run: its name, its package, how its session ended and its findings.
type TestAreaRow struct {
	Name     string `json:"name"`
	Pkg      string `json:"pkg"`
	Status   string `json:"status"`
	Findings int    `json:"findings"`
}

// TestRunRow is one test run on the Tests page.
type TestRunRow struct {
	ID       string        `json:"id"`
	URL      string        `json:"url"`
	Project  string        `json:"project"`
	Repo     string        `json:"repo"`
	RepoName string        `json:"repo_name"`
	Status   string        `json:"status"`
	Started  string        `json:"started"`
	Where    string        `json:"where"`
	Commit   string        `json:"commit"`
	Short    string        `json:"short"` // the commit's first 7 characters
	Areas    []TestAreaRow `json:"areas"`
	Findings int           `json:"findings"`
	Filed    int           `json:"filed"`
	Follows  []TestLink    `json:"follows"`
}

// TestsPage is the data of /tests and /api/tests: a page of the test runs, newest first.
type TestsPage struct {
	Rows  []TestRunRow `json:"rows"`
	All   int          `json:"all"`
	Pager Pager        `json:"pager"`
	Live  bool         `json:"live"`
	Empty string       `json:"empty,omitempty"`
	Error string       `json:"error,omitempty"`
}

func (p TestsPage) head() (string, string, bool) { return "Tests", "tests", p.Live }

// TestEvidence is one file a finding names: its path relative to the findings' folder, its address on this
// page, and for a log its text (cut to TestLogMax). Missing: the file is not there.
type TestEvidence struct {
	Path    string `json:"path"`
	URL     string `json:"url"`
	Image   bool   `json:"image"`
	Text    string `json:"text,omitempty"`
	Cut     bool   `json:"cut,omitempty"`
	Missing bool   `json:"missing,omitempty"`
}

// TestFiled is the issue or ticket a finding became; Again when an open one got a comment instead.
type TestFiled struct {
	URL   string `json:"url"`
	Again bool   `json:"again"`
}

// TestFinding is one finding on the run page.
type TestFinding struct {
	Title       string         `json:"title"`
	Area        string         `json:"area"`
	Severity    string         `json:"severity"`
	Steps       []string       `json:"steps"`
	Expected    string         `json:"expected"`
	Actual      string         `json:"actual"`
	Fingerprint string         `json:"fingerprint"`
	Evidence    []TestEvidence `json:"evidence"`
	Filed       *TestFiled     `json:"filed,omitempty"`
}

// TestAreaDetail is one area on the run page: the row, the session's report and its findings.
type TestAreaDetail struct {
	TestAreaRow
	Report string        `json:"report"`
	Error  string        `json:"error,omitempty"` // why its findings could not be read
	List   []TestFinding `json:"list"`
	PkgURL string        `json:"pkg_url"`
}

// TestsRunPage is the data of /tests/<run> and /api/tests/<run>.
type TestsRunPage struct {
	Run   TestRunRow       `json:"run"`
	Areas []TestAreaDetail `json:"areas"`
	Live  bool             `json:"live"`
}

func (p TestsRunPage) head() (string, string, bool) { return "Test run " + p.Run.ID, "tests", p.Live }

// testFiledEvent is the data of test.filed as read here: core.TestFiledData, and a finding's title or
// fingerprint when the event carries one, so the issue goes to its own finding rather than by order.
type testFiledEvent struct {
	core.TestFiledData
	Title       string `json:"title,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// testRun is what the page knows of one test run.
type testRun struct {
	row   TestRunRow
	dir   string
	pkgs  []core.PackageID
	filed []testFiledEvent
	live  bool
}

func (s *Server) testsData(r *http.Request) (any, error) {
	p := TestsPage{Rows: []TestRunRow{}}
	runs, err := s.st.Runs(core.RunFilter{Prefix: core.TestPrefix})
	if err != nil {
		return nil, err
	}
	var kept []core.RunSummary
	for _, rs := range runs {
		if rs.Prefix == core.TestPrefix {
			kept = append(kept, rs)
		}
	}
	p.All = len(kept)
	p.Pager = NewPager(r, "", TablePage, len(kept))
	for _, rs := range kept[p.Pager.From:p.Pager.To] {
		tr, err := s.testRun(rs.ID)
		if err != nil {
			if p.Error == "" {
				p.Error = "test run " + rs.ID + " cannot be read: " + err.Error()
			}
			continue
		}
		p.Live = p.Live || tr.live
		p.Rows = append(p.Rows, tr.row)
	}
	if p.All == 0 {
		p.Empty = TestsEmpty
	}
	return p, nil
}

func (s *Server) testRunData(r *http.Request) (any, error) {
	tr, err := s.testRun(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	p := TestsRunPage{Run: tr.row, Areas: []TestAreaDetail{}, Live: tr.live}
	used := make([]bool, len(tr.filed))
	for i, pkg := range tr.pkgs {
		a := TestAreaDetail{TestAreaRow: tr.row.Areas[i], List: []TestFinding{}, PkgURL: "/runs/" + tr.row.ID + "/" + string(pkg)}
		dir := filepath.Join(tr.dir, "packages", string(pkg))
		if b, err := os.ReadFile(filepath.Join(dir, "report.md")); err == nil {
			a.Report = string(b)
		}
		list, err := testrun.ReadFindings(filepath.Join(dir, testrun.FindingsFile))
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			a.Error = strings.ReplaceAll(err.Error(), tr.dir+string(filepath.Separator), "")
		default:
			for _, f := range list {
				a.List = append(a.List, s.testFinding(tr, pkg, dir, a.Name, f, used))
			}
		}
		p.Areas = append(p.Areas, a)
	}
	return p, nil
}

// testFinding is finding f of area package pkg with its evidence and the issue it became.
func (s *Server) testFinding(tr testRun, pkg core.PackageID, dir, area string, f testrun.Finding, used []bool) TestFinding {
	if f.Area == "" {
		f.Area = area
	}
	tf := TestFinding{Title: f.Title, Area: f.Area, Severity: f.Severity, Steps: f.Steps, Expected: f.Expected, Actual: f.Actual,
		Fingerprint: testrun.Fingerprint(f), Evidence: []TestEvidence{}}
	if tf.Steps == nil {
		tf.Steps = []string{}
	}
	root, rootErr := os.OpenRoot(tr.dir)
	if rootErr == nil {
		defer root.Close()
	}
	for _, e := range f.Evidence {
		ev := TestEvidence{Path: e, URL: "/tests/" + tr.row.ID + "/files/" + string(pkg) + "/" + e, Image: imageFile(e)}
		rel := path.Join("packages", string(pkg), e)
		if rootErr != nil {
			ev.Missing = true
		} else if fi, err := root.Stat(rel); err != nil || !fi.Mode().IsRegular() {
			ev.Missing = true
		} else if !ev.Image {
			ev.Text, ev.Cut = readCut(root, rel, TestLogMax)
		}
		tf.Evidence = append(tf.Evidence, ev)
	}
	// the issue: the filed event naming this finding, else the next unused one of its area
	match := func(ok func(testFiledEvent) bool) bool {
		for i, fe := range tr.filed {
			if !used[i] && ok(fe) {
				used[i] = true
				tf.Filed = &TestFiled{URL: fe.URL, Again: fe.Again}
				return true
			}
		}
		return false
	}
	if !match(func(fe testFiledEvent) bool {
		return fe.Fingerprint == tf.Fingerprint || (fe.Title != "" && normalTitle(fe.Title) == normalTitle(f.Title) && fe.Area == f.Area)
	}) {
		match(func(fe testFiledEvent) bool { return fe.Fingerprint == "" && fe.Title == "" && fe.Area == f.Area })
	}
	return tf
}

func normalTitle(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

// readCut reads up to max bytes of the file rel of root as text; true when there was more.
func readCut(root *os.Root, rel string, max int) (string, bool) {
	fh, err := root.Open(rel)
	if err != nil {
		return "", false
	}
	defer fh.Close()
	b, _ := io.ReadAll(io.LimitReader(fh, int64(max)+1))
	cut := len(b) > max
	if cut {
		b = b[:max]
		for len(b) > 0 && !utf8.Valid(b) {
			b = b[:len(b)-1]
		}
	}
	return string(b), cut
}

// imageTypes are the evidence files shown as images, by extension, with the type they are served as.
var imageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp"}

func imageFile(p string) bool { _, ok := imageTypes[strings.ToLower(path.Ext(p))]; return ok }

// testRun reads test run id: its row, folder, area packages and filed events. A run that is not a test run
// is not found.
func (s *Server) testRun(id string) (testRun, error) {
	run, st, evs, err := s.openRun(id)
	if err != nil {
		return testRun{}, err
	}
	if st.Prefix != core.TestPrefix && !strings.HasPrefix(id, core.TestPrefix+"-") {
		return testRun{}, errNotFound("run " + id + " is not a test run; see /runs/" + id)
	}
	opts := runOptions(run.Dir())
	tr := testRun{dir: run.Dir(), live: st.Status == core.RunRunning || st.Status == core.RunDraining || st.Status == core.RunWaiting}
	row := TestRunRow{ID: st.ID, URL: "/tests/" + st.ID, Project: st.Project, Repo: st.Repo, RepoName: filepath.Base(st.Repo),
		Status: st.Status, Where: opts[TestOptWhere], Commit: opts[TestOptCommit], Areas: []TestAreaRow{}, Follows: []TestLink{}}
	if st.Repo == "" {
		row.RepoName = ""
	}
	areaOf := map[core.PackageID]core.TestAreaData{}
	finished, sawFinished := core.TestFinishedData{}, false
	for _, e := range evs {
		switch e.Type {
		case core.EvRunStarted:
			if row.Started == "" {
				row.Started = fmtTimeIn(e.Time, s.loc)
			}
		case core.EvTestStarted:
			var d core.TestStartedData
			if json.Unmarshal(e.Data, &d) == nil {
				if d.Where != "" {
					row.Where = d.Where
				}
				if d.Commit != "" {
					row.Commit = d.Commit
				}
			}
		case core.EvTestArea:
			var d core.TestAreaData
			if json.Unmarshal(e.Data, &d) == nil {
				pkg := e.Pkg
				if pkg == "" {
					pkg = core.PackageID(d.Area)
				}
				areaOf[pkg] = d
			}
		case core.EvTestFiled:
			var d testFiledEvent
			if json.Unmarshal(e.Data, &d) == nil && d.URL != "" {
				if d.Area == "" {
					d.Area = string(e.Pkg)
				}
				tr.filed = append(tr.filed, d)
			}
		case core.EvTestFinished:
			if json.Unmarshal(e.Data, &finished) == nil {
				sawFinished = true
			}
		}
	}
	row.Short = row.Commit
	if len(row.Short) > 7 {
		row.Short = row.Short[:7]
	}
	sum := 0
	for _, b := range st.Batches {
		for _, p := range b.Packages {
			a := TestAreaRow{Name: string(p.ID), Pkg: string(p.ID), Status: p.Status}
			if d, ok := areaOf[p.ID]; ok {
				if d.Area != "" {
					a.Name = d.Area
				}
				if d.Status != "" {
					a.Status = d.Status
				}
				a.Findings = d.Findings
			}
			sum += a.Findings
			row.Areas = append(row.Areas, a)
			tr.pkgs = append(tr.pkgs, p.ID)
		}
	}
	row.Findings, row.Filed = sum, len(tr.filed)
	if sawFinished {
		row.Findings, row.Filed = finished.Findings, finished.Filed
	}
	for _, l := range []struct{ key, kind, url string }{
		{TestOptDeploy, "deploy", "/runs/"}, {TestOptLand, "land", "/runs/"}, {TestOptFlow, "flow", "/flows"}, {TestOptPlanRun, "plan run", "/runs/"},
	} {
		if v := opts[l.key]; v != "" {
			u := l.url
			if strings.HasSuffix(u, "/") {
				u += v
			}
			row.Follows = append(row.Follows, TestLink{Kind: l.kind, ID: v, URL: u})
		}
	}
	tr.row = row
	return tr, nil
}

// runOptions reads the options of a run folder's run.json; empty when it has none.
func runOptions(dir string) map[string]string {
	var rf struct {
		Options map[string]string `json:"options"`
	}
	if b, err := os.ReadFile(filepath.Join(dir, "run.json")); err == nil {
		_ = json.Unmarshal(b, &rf)
	}
	if rf.Options == nil {
		rf.Options = map[string]string{}
	}
	return rf.Options
}

// testFile serves one evidence file of a test run: /tests/<run>/files/<area package>/<path>. The path must be
// a relative one inside the package's folder, and the file is opened through the run's folder as a root, so
// neither ".." nor a symbolic link reaches anything outside it. Images are served as their type, anything
// else as plain text.
func (s *Server) testFile(w http.ResponseWriter, r *http.Request) {
	tr, err := s.testRun(r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pkg, name := core.PackageID(r.PathValue("pkg")), r.PathValue("file")
	known := false
	for _, p := range tr.pkgs {
		known = known || p == pkg
	}
	if !known {
		s.fail(w, r, errNotFound("test run "+tr.row.ID+" has no area package "+string(pkg)))
		return
	}
	if !inRunFolder(name) || !inRunFolder(string(pkg)) {
		s.fail(w, r, errNotFound("refused: "+name+" is not a path inside the run's folder"))
		return
	}
	root, err := os.OpenRoot(tr.dir)
	if err != nil {
		s.fail(w, r, errNotFound("the folder of test run "+tr.row.ID+" is gone (removed by gc?)"))
		return
	}
	defer root.Close()
	rel := path.Join("packages", string(pkg), name)
	fi, err := root.Stat(rel)
	if err != nil || !fi.Mode().IsRegular() {
		if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, os.ErrNotExist) {
			s.fail(w, r, errNotFound("refused: "+name+" is not a file inside the run's folder"))
			return
		}
		s.fail(w, r, errNotFound("no file "+name+" in the folder of area "+string(pkg)))
		return
	}
	fh, err := root.Open(rel)
	if err != nil {
		s.fail(w, r, errNotFound("refused: "+name+" is not a file inside the run's folder"))
		return
	}
	defer fh.Close()
	ct := "text/plain; charset=utf-8"
	if t, ok := imageTypes[strings.ToLower(path.Ext(name))]; ok {
		ct = t
	}
	w.Header().Set("Content-Type", ct)
	_, _ = io.Copy(w, fh)
}

// inRunFolder reports whether p is a relative, slash-separated path that stays inside its folder.
func inRunFolder(p string) bool {
	if p == "" || strings.ContainsRune(p, '\\') || strings.ContainsRune(p, 0) {
		return false
	}
	c := path.Clean(p)
	return !path.IsAbs(c) && c != "." && c != ".." && !strings.HasPrefix(c, "../")
}
