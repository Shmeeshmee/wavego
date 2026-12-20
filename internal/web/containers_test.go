package web

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/nodetest"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// fakeDocker answers Containers per worktree and Logs per container id, and records what it was asked.
type fakeDocker struct {
	mu        sync.Mutex
	available bool
	byWT      map[string][]core.Container
	logs      map[string]string
	err       error
	asked     []string // "containers <worktree> <main>" and "logs <id> <tail>"
}

func (d *fakeDocker) note(s string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.asked = append(d.asked, s)
}

func (d *fakeDocker) Available() bool                  { return d.available }
func (d *fakeDocker) Projects(string, string) []string { return nil }
func (d *fakeDocker) Stop(string, string) (int, error) { d.note("stop"); return 0, nil }
func (d *fakeDocker) Remove(string, string) (int, int, int, error) {
	d.note("remove")
	return 0, 0, 0, nil
}
func (d *fakeDocker) Bytes(string, string) int64                { return 0 }
func (d *fakeDocker) Services(string, string) ([]string, error) { return nil, nil }
func (d *fakeDocker) ComposeServices(string) ([]string, error)  { return nil, nil }
func (d *fakeDocker) Containers(wt, main string) ([]core.Container, error) {
	d.note("containers " + wt + " " + main)
	return d.byWT[wt], d.err
}
func (d *fakeDocker) Logs(id string, tail int) ([]byte, error) {
	d.note("logs " + id + " " + strconv.Itoa(tail))
	text, ok := d.logs[id]
	if !ok {
		return nil, errors.New("no such container")
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	if len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	return []byte(strings.Join(lines, "\n") + "\n"), nil
}

func (d *fakeDocker) calls() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.asked...)
}

type cfix struct {
	srv          *httptest.Server
	dk           *fakeDocker
	run          string
	repo, liveWT string
	runDir       string
}

const liveLog = "starting the server\n" +
	"level=error msg=\"connection refused\"\n" +
	"listening on :8080\n" +
	"panic: runtime error: index out of range\n" +
	"goroutine 1 [running]:\n" +
	"main.main()\n" +
	"Traceback (most recent call last):\n" +
	"ValueError: bad value\n" +
	"no errors so far\n"

// setupContainers makes a run with four packages: 1.1 with a live worktree and two containers, 1.2 whose
// worktree is gone and whose containers were saved, 1.3 whose worktree is gone with nothing saved, 1.4 that
// never got a worktree.
func setupContainers(t *testing.T) *cfix {
	t.Helper()
	home := t.TempDir()
	clk := core.NewFakeClock(time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC))
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	repo := filepath.Join(t.TempDir(), "example-app")
	liveWT := filepath.Join(t.TempDir(), "example-app-demo-1.1")
	if err := os.MkdirAll(liveWT, 0o755); err != nil {
		t.Fatal(err)
	}
	r, err := st.CreateRun(core.RunMeta{Repo: repo, PlanDir: "docs/demo", Prefix: "demo", Feature: "feat/demo"})
	if err != nil {
		t.Fatal(err)
	}
	emit := func(typ string, pkg core.PackageID, data any) {
		e := core.NewEvent(typ, data)
		e.Batch, e.Pkg = 1, pkg
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
		clk.Advance(time.Second)
	}
	pkgs := []core.PackageID{"1.1", "1.2", "1.3", "1.4"}
	emit(core.EvRunStarted, "", core.RunStartedData{ID: r.ID(), Project: "example-app", Repo: repo, Plan: "docs/demo",
		Prefix: "demo", Feature: "feat/demo", PR: core.PRPlan, Max: 3, Batches: [][]core.PackageID{pkgs}})
	emit(core.EvBatchStarted, "", core.BatchStartedData{Packages: pkgs, BaseHead: "0000"})
	emit(core.EvPkgWorktree, "1.1", core.PkgWorktreeData{Path: liveWT, Branch: "wt/demo/1.1", Created: true})
	emit(core.EvPkgWorktree, "1.2", core.PkgWorktreeData{Path: filepath.Join(t.TempDir(), "gone-1.2"), Branch: "wt/demo/1.2", Created: true})
	emit(core.EvPkgWorktree, "1.3", core.PkgWorktreeData{Path: filepath.Join(t.TempDir(), "gone-1.3"), Branch: "wt/demo/1.3", Created: true})

	saved := []core.Container{{ID: "eeee5555", Name: "example-app-demo-1-2-db-1", Service: "db", Project: "example-app-demo-1-2",
		Image: "postgres:16", State: "exited", ExitCode: 1, Restarts: 3, StartedAt: time.Date(2026, 12, 5, 8, 0, 0, 0, time.UTC)}}
	sdir := filepath.Join(r.Dir(), "packages", "1.2", "containers")
	b, _ := json.Marshal(saved)
	write(t, filepath.Join(sdir, "containers.json"), string(b))
	write(t, filepath.Join(sdir, "db.log"), "ready\nFATAL: password authentication failed\nbye\n")
	write(t, filepath.Join(sdir, "web.log"), "a log of a service not in the saved list\n")
	at := time.Date(2026, 12, 5, 8, 30, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(sdir, "containers.json"), at, at); err != nil {
		t.Fatal(err)
	}

	dk := &fakeDocker{available: true, byWT: map[string][]core.Container{
		liveWT: {
			{ID: "aaaa1111", Name: "example-app-demo-1-1-db-1", Service: "db", Project: "example-app-demo-1-1", Image: "postgres:16",
				State: "running", Health: "healthy", MemBytes: 64 << 20, StartedAt: time.Date(2026, 12, 5, 8, 59, 0, 0, time.UTC)},
			{ID: "bbbb2222", Name: "example-app-demo-1-1-web-1", Service: "web", Project: "example-app-demo-1-1", Image: "nginx:1.27",
				State: "exited", ExitCode: 137, Restarts: 2},
		},
	}, logs: map[string]string{"aaaa1111": liveLog, "bbbb2222": "bye\n"}}
	s, err := New(Options{Store: st, Token: testToken, Clock: clk, Docker: dk})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return &cfix{srv: srv, dk: dk, run: r.ID(), repo: repo, liveWT: liveWT, runDir: r.Dir()}
}

func (f *cfix) do(t *testing.T, method, path string) (int, string, string) {
	t.Helper()
	req, err := http.NewRequest(method, f.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, res.Header.Get("Content-Type"), string(b)
}

func (f *cfix) json(t *testing.T, path string, want int, v any) {
	t.Helper()
	code, ct, body := f.do(t, "GET", path)
	if code != want || !strings.Contains(ct, "application/json") {
		t.Fatalf("GET %s: %d %s %s", path, code, ct, body)
	}
	if err := json.Unmarshal([]byte(body), v); err != nil {
		t.Fatalf("GET %s: %v in %s", path, err, body)
	}
}

type apiContainers struct {
	Live       bool           `json:"live"`
	SavedAt    string         `json:"saved_at"`
	Containers []ContainerRow `json:"containers"`
	Message    string         `json:"message"`
}

type apiLog struct {
	Lines     []LogLine `json:"lines"`
	Truncated bool      `json:"truncated"`
	SavedAt   string    `json:"saved_at"`
	Live      bool      `json:"live"`
}

func TestContainersLiveList(t *testing.T) {
	t.Parallel()
	f := setupContainers(t)
	var got apiContainers
	f.json(t, "/api/runs/"+f.run+"/1.1/containers", 200, &got)
	if !got.Live || got.SavedAt != "" || len(got.Containers) != 2 {
		t.Fatalf("got %+v", got)
	}
	db := got.Containers[0]
	if db.Service != "db" || db.State != "running" || db.Health != "healthy" || db.MemBytes != 64<<20 || db.Pkg != "1.1" ||
		!db.StartedAt.Equal(time.Date(2026, 12, 5, 8, 59, 0, 0, time.UTC)) || !db.Live {
		t.Fatalf("db = %+v", db)
	}
	if web := got.Containers[1]; web.ExitCode != 137 || web.Restarts != 2 || web.State != "exited" {
		t.Fatalf("web = %+v", web)
	}
	// Docker is asked for the package's own worktree, with the run's main checkout left out.
	if c := f.dk.calls(); len(c) != 1 || c[0] != "containers "+f.liveWT+" "+f.repo {
		t.Fatalf("asked %v", c)
	}

	code, ct, body := f.do(t, "GET", "/runs/"+f.run+"/1.1/containers")
	if code != 200 || !strings.Contains(ct, "text/html") {
		t.Fatalf("fragment: %d %s", code, ct)
	}
	for _, want := range []string{"example-app-demo-1-1-db-1", "postgres:16", "healthy", "64.0 MiB", "badge badge-running",
		"badge badge-failed", ">137<", "Show log", "?log=db", "Exit code", "Memory", "Restarts"} {
		if !strings.Contains(body, want) {
			t.Errorf("fragment lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<html") || strings.Contains(body, "<nav") {
		t.Errorf("the fragment has the layout:\n%s", body)
	}
}

func TestContainersLogErrorsMarked(t *testing.T) {
	t.Parallel()
	f := setupContainers(t)
	var got apiLog
	f.json(t, "/api/runs/"+f.run+"/1.1/containers/db/logs?tail=300&errors=0", 200, &got)
	if len(got.Lines) != 9 || got.Truncated || !got.Live {
		t.Fatalf("got %+v", got)
	}
	marked := map[int]bool{}
	for _, l := range got.Lines {
		if l.Error {
			marked[l.N] = true
		}
	}
	// error, panic, the goroutine start, the traceback start and the Python error name; not "no errors".
	for _, n := range []int{2, 4, 5, 7, 8} {
		if !marked[n] {
			t.Errorf("line %d not marked: %+v", n, got.Lines)
		}
	}
	for _, n := range []int{1, 3, 6, 9} {
		if marked[n] {
			t.Errorf("line %d marked: %+v", n, got.Lines)
		}
	}
	if c := f.dk.calls(); c[len(c)-1] != "logs aaaa1111 300" {
		t.Fatalf("asked %v", c)
	}

	var only apiLog
	f.json(t, "/api/runs/"+f.run+"/1.1/containers/db/logs?errors=1", 200, &only)
	if len(only.Lines) != 5 || only.Lines[0].N != 2 || only.Lines[1].N != 4 {
		t.Fatalf("errors only: %+v", only.Lines)
	}
	for _, l := range only.Lines {
		if !l.Error {
			t.Fatalf("errors only shows %+v", l)
		}
	}

	// A short tail is cut and says so; the limit is 2,000 lines.
	var short apiLog
	f.json(t, "/api/runs/"+f.run+"/1.1/containers/db/logs?tail=3", 200, &short)
	if len(short.Lines) != 3 || !short.Truncated || short.Lines[2].Text != "no errors so far" {
		t.Fatalf("tail 3: %+v", short)
	}
	f.json(t, "/api/runs/"+f.run+"/1.1/containers/db/logs?tail=99999", 200, &short)
	if c := f.dk.calls(); c[len(c)-1] != "logs aaaa1111 2000" {
		t.Fatalf("asked %v", c)
	}
	var bad map[string]string
	f.json(t, "/api/runs/"+f.run+"/1.1/containers/db/logs?tail=many", 400, &bad)
	f.json(t, "/api/runs/"+f.run+"/1.1/containers/db/logs?errors=yes", 400, &bad)

	// The fragment with the log open marks the error lines and offers the errors-only view.
	code, _, body := f.do(t, "GET", "/runs/"+f.run+"/1.1/containers?log=db")
	if code != 200 {
		t.Fatalf("fragment: %d %s", code, body)
	}
	for _, want := range []string{`<pre class="log">`, `log-line log-error" data-n="4"`, "panic: runtime error", "Errors only (5)",
		"errors=1", "Close the log", "9 of the last 9 lines shown"} {
		if !strings.Contains(body, want) {
			t.Errorf("log fragment lacks %q:\n%s", want, body)
		}
	}
	_, _, body = f.do(t, "GET", "/runs/"+f.run+"/1.1/containers?log=db&errors=1")
	if strings.Contains(body, "listening on :8080") || !strings.Contains(body, "ValueError: bad value") {
		t.Errorf("errors-only fragment:\n%s", body)
	}
}

func TestContainersServiceNotOwnIs404(t *testing.T) {
	t.Parallel()
	f := setupContainers(t)
	for _, path := range []string{
		"/api/runs/" + f.run + "/1.1/containers/cache/logs",    // no such service in 1.1
		"/api/runs/" + f.run + "/1.1/containers/aaaa1111/logs", // a container id is not a service
		"/api/runs/" + f.run + "/1.1/containers/example-app-demo-1-1-db-1/logs",
		"/api/runs/" + f.run + "/1.3/containers/db/logs",              // 1.3 has nothing
		"/api/runs/" + f.run + "/1.2/containers/web/logs",             // web.log is on disk, but not in the saved list
		"/api/runs/" + f.run + "/1.2/containers/..%2Fcontainers/logs", // a path is never a service
		"/api/runs/" + f.run + "/all/containers/db/logs",
		"/api/runs/" + f.run + "/9.9/containers/db/logs",
		"/api/runs/nosuch-20261205-000000/1.1/containers/db/logs",
	} {
		var body map[string]string
		f.json(t, path, 404, &body)
		if body["error"] == "" {
			t.Errorf("%s: %v", path, body)
		}
	}
	for _, c := range f.dk.calls() {
		if strings.HasPrefix(c, "logs ") {
			t.Fatalf("a log was read for a service not in the list: %v", f.dk.calls())
		}
	}
	code, _, body := f.do(t, "GET", "/runs/"+f.run+"/1.1/containers?log=cache")
	if code != 404 || !strings.Contains(body, "This log cannot be shown") || !strings.Contains(body, "example-app-demo-1-1-db-1") {
		t.Fatalf("fragment: %d %s", code, body)
	}
}

func TestContainersSavedWhenWorktreeGone(t *testing.T) {
	t.Parallel()
	f := setupContainers(t)
	var got apiContainers
	f.json(t, "/api/runs/"+f.run+"/1.2/containers", 200, &got)
	if got.Live || got.SavedAt != "2026-12-05T08:30:00Z" || len(got.Containers) != 1 {
		t.Fatalf("got %+v", got)
	}
	if c := got.Containers[0]; c.Service != "db" || c.ExitCode != 1 || c.Restarts != 3 || c.Live {
		t.Fatalf("saved = %+v", c)
	}
	for _, c := range f.dk.calls() {
		if strings.HasPrefix(c, "containers") {
			t.Fatalf("Docker asked for a gone worktree: %v", f.dk.calls())
		}
	}
	_, _, body := f.do(t, "GET", "/runs/"+f.run+"/1.2/containers")
	want := "Saved when the package stopped, at " + time.Date(2026, 12, 5, 8, 30, 0, 0, time.UTC).Local().Format("2006-01-02 15:04")
	if !strings.Contains(body, want) {
		t.Fatalf("fragment lacks %q:\n%s", want, body)
	}
	var lg apiLog
	f.json(t, "/api/runs/"+f.run+"/1.2/containers/db/logs?errors=1", 200, &lg)
	if lg.Live || lg.SavedAt == "" || len(lg.Lines) != 1 || lg.Lines[0].N != 2 || !strings.Contains(lg.Lines[0].Text, "FATAL") {
		t.Fatalf("saved log: %+v", lg)
	}
	f.json(t, "/api/runs/"+f.run+"/1.2/containers/db/logs?tail=2", 200, &lg)
	if !lg.Truncated || len(lg.Lines) != 2 || lg.Lines[1].Text != "bye" {
		t.Fatalf("saved tail: %+v", lg)
	}
}

func TestContainersNeither(t *testing.T) {
	t.Parallel()
	f := setupContainers(t)
	for pkg, want := range map[string]string{
		"1.3": "This package has no containers, and none were saved when it stopped.",
		"1.4": "This package has no worktree yet, so it has no containers.",
	} {
		var got apiContainers
		f.json(t, "/api/runs/"+f.run+"/"+pkg+"/containers", 200, &got)
		if got.Live || len(got.Containers) != 0 || got.Message != want {
			t.Errorf("%s: %+v", pkg, got)
		}
		_, _, body := f.do(t, "GET", "/runs/"+f.run+"/"+pkg+"/containers")
		if !strings.Contains(body, `<p class="empty">`+want+`</p>`) {
			t.Errorf("%s fragment:\n%s", pkg, body)
		}
	}
}

func TestContainersWithoutDockerOneSentence(t *testing.T) {
	t.Parallel()
	f := setupContainers(t)
	f.dk.available = false
	f.dk.byWT = nil
	var got apiContainers
	f.json(t, "/api/runs/"+f.run+"/1.1/containers", 200, &got)
	if got.Message != "Docker is not available on this machine, so no containers can be shown." || len(got.Containers) != 0 {
		t.Fatalf("got %+v", got)
	}
	// Docker that fails is a sentence too, not an error page.
	f.dk.available, f.dk.err = true, errors.New("Cannot connect to the Docker daemon")
	code, _, body := f.do(t, "GET", "/runs/"+f.run+"/1.1/containers")
	if code != 200 || !strings.Contains(body, "Docker did not answer") {
		t.Fatalf("%d %s", code, body)
	}
}

func TestContainersRunPanel(t *testing.T) {
	t.Parallel()
	f := setupContainers(t)
	var got apiContainers
	f.json(t, "/api/runs/"+f.run+"/all/containers", 200, &got)
	if !got.Live || got.SavedAt != "2026-12-05T08:30:00Z" || len(got.Containers) != 3 {
		t.Fatalf("got %+v", got)
	}
	_, _, body := f.do(t, "GET", "/runs/"+f.run+"/all/containers")
	for _, want := range []string{"<th>Package</th>", "Package 1.2: saved when the package stopped", "log=db&amp;of=1.1", "log=db&amp;of=1.2"} {
		if !strings.Contains(body, want) {
			t.Errorf("run panel lacks %q:\n%s", want, body)
		}
	}
	code, _, body := f.do(t, "GET", "/runs/"+f.run+"/all/containers?log=db&of=1.2")
	if code != 200 || !strings.Contains(body, "FATAL: password authentication failed") || !strings.Contains(body, "(package 1.2)") {
		t.Fatalf("run panel log: %d %s", code, body)
	}
}

func TestContainersOnlyGet(t *testing.T) {
	t.Parallel()
	f := setupContainers(t)
	for _, path := range []string{
		"/runs/" + f.run + "/1.1/containers",
		"/api/runs/" + f.run + "/1.1/containers",
		"/api/runs/" + f.run + "/1.1/containers/db/logs",
	} {
		for _, m := range []string{"POST", "PUT", "PATCH", "DELETE", "HEAD"} {
			code, _, _ := f.do(t, m, path)
			if code < 400 {
				t.Errorf("%s %s: %d", m, path, code)
			}
		}
	}
	for _, c := range f.dk.calls() {
		if c == "stop" || c == "remove" || strings.HasPrefix(c, "logs") || strings.HasPrefix(c, "containers") {
			t.Fatalf("a refused request reached Docker: %v", f.dk.calls())
		}
	}
}

func TestIsErrorLine(t *testing.T) {
	t.Parallel()
	for line, want := range map[string]bool{
		"ERROR: no config":                        true,
		"level=error msg=x":                       true,
		"err: boom":                               true,
		"ValueError: bad value":                   true,
		"FATAL: database is gone":                 true,
		"panic: nil map":                          true,
		"java.lang.RuntimeException: x":           true,
		"Traceback (most recent call last):":      true,
		"goroutine 7 [running]:":                  true,
		"0 errors, 0 warnings":                    false,
		"listening on :8080":                      false,
		"terrorist detection is a word inside it": false,
	} {
		if got := IsErrorLine(line); got != want {
			t.Errorf("IsErrorLine(%q) = %v, want %v", line, got, want)
		}
	}
}

// TestContainersScript checks containers.js: it parses, asks only its own fragment, and reads the section's
// data-run and data-pkg; node parses it.
func TestContainersScript(t *testing.T) {
	t.Parallel()
	b, err := staticFS.ReadFile("static/containers.js")
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	for _, want := range []string{`getElementById("containers")`, `"data-run"`, `"data-pkg"`, `"all"`, "/containers",
		"onRefresh", "data-containers-url"} {
		if !strings.Contains(js, want) {
			t.Errorf("containers.js lacks %q", want)
		}
	}
	for _, bad := range []string{"http://", "https://", "eval(", "postJSON"} {
		if strings.Contains(js, bad) {
			t.Errorf("containers.js has %q", bad)
		}
	}
	p := filepath.Join(t.TempDir(), "containers.js")
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := nodetest.Run(t, "", "--check", p); err != nil {
		t.Fatalf("node --check: %v %s", err, out)
	}
}
