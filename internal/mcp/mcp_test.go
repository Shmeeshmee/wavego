package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// fakeQueue is a queue with fixed leases.
type fakeQueue struct {
	leases      []core.Lease
	pausedUntil time.Time
	pauseReason string
	estimates   []core.EstimateRow
}

func (q *fakeQueue) Estimate(string, string, string, int64) int64 { return 0 }
func (q *fakeQueue) Enqueue(core.LeaseRequest) (string, error)    { return "", nil }
func (q *fakeQueue) TryAdmit(string) (bool, string, error)        { return false, "", nil }
func (q *fakeQueue) Used(string, int64) error                     { return nil }
func (q *fakeQueue) Release(string, int64) error                  { return nil }
func (q *fakeQueue) Snapshot() ([]core.Lease, error)              { return q.leases, nil }
func (q *fakeQueue) Pause(time.Time, string) error                { return nil }
func (q *fakeQueue) Estimates() ([]core.EstimateRow, error)       { return q.estimates, nil }
func (q *fakeQueue) Paused() (time.Time, string, bool) {
	return q.pausedUntil, q.pauseReason, !q.pausedUntil.IsZero()
}
func (q *fakeQueue) Close() error { return nil }

type env struct {
	t      *testing.T
	ids    []string
	st     *store.Store
	repo   string // an allowed repository with docs/p1/RUN.tsv
	runner *core.FakeRunner
	queue  *fakeQueue
	in     *io.PipeWriter // the server's stdin
	out    *bufio.Reader  // the server's stdout
	nextID int
}

const runTSV = "# prefix: p1\n# title: a plan\n# package\ttickets\ttitle\n1.1\t-\tone\n1.2\t-\ttwo\n"

// setup seeds a store, allows the seed's beta repository and a temporary repository, and starts Serve on
// pipes. The seed's alpha repository is not allowed.
func setup(t *testing.T, wait time.Duration) *env { t.Helper(); return setupWith(t, wait, nil) }

// setupWith is setup with the deps changed by mod before the server starts.
func setupWith(t *testing.T, wait time.Duration, mod func(*Deps)) *env {
	t.Helper()
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	ids := storetest.Seed(t, home)
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "docs", "p1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "docs", "p1", "RUN.tsv"), []byte(runTSV), 0o644); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, ids: ids, st: st, repo: normRepo(repo), runner: &core.FakeRunner{}}
	q := &fakeQueue{leases: []core.Lease{
		{ID: "l1", LeaseRequest: core.LeaseRequest{RunID: ids[3], Project: storetest.ProjectB, Pkg: "3.1", Estimate: 4 << 30},
			State: "running", StartedAt: storetest.Start},
		{ID: "l0", LeaseRequest: core.LeaseRequest{RunID: "other-20261101-000000", Project: "other", Pkg: "9.9"},
			State: "queued", EnqueuedAt: storetest.Start, Reason: "memory"},
		{ID: "l2", LeaseRequest: core.LeaseRequest{RunID: ids[3], Project: storetest.ProjectB, Pkg: "3.2", Estimate: 4 << 30},
			State: "queued", EnqueuedAt: storetest.Start.Add(time.Hour), Reason: "needs 4 GiB, 2 GiB free"},
	}}
	e.queue = q
	d := Deps{
		AllowRepos: []string{storetest.RepoB, repo},
		Store:      st,
		OpenQueue:  func() (core.Queue, error) { return q, nil },
		Runner:     e.runner,
		Self:       "/bin/wavego",
		Version:    "test",
		Wait:       wait,
		LandWait:   wait,
	}
	if mod != nil {
		mod(&d)
	}
	e.start(d)
	e.initialize("2025-06-18")
	return e
}

// start runs Serve on pipes; the server stops when the test ends.
func (e *env) start(d Deps) {
	e.t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := Serve(context.Background(), d, inR, outW)
		outW.Close()
		done <- err
	}()
	e.in, e.out = inW, bufio.NewReader(outR)
	e.t.Cleanup(func() {
		inW.Close()
		go io.Copy(io.Discard, outR)
		if err := <-done; err != nil {
			e.t.Errorf("Serve: %v", err)
		}
	})
}

// send writes one line to the server.
func (e *env) send(line string) {
	e.t.Helper()
	if _, err := io.WriteString(e.in, line+"\n"); err != nil {
		e.t.Fatal(err)
	}
}

// wireMsg is one line the server wrote.
type wireMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	raw string
}

// recv reads one line from the server and checks it is a JSON-RPC 2.0 object.
func (e *env) recv() wireMsg {
	e.t.Helper()
	line, err := e.out.ReadString('\n')
	if err != nil {
		e.t.Fatalf("read: %v (%q)", err, line)
	}
	var m wireMsg
	if err := json.Unmarshal([]byte(line), &m); err != nil || m.JSONRPC != "2.0" {
		e.t.Fatalf("not a protocol line: %v %q", err, line)
	}
	m.raw = line
	return m
}

// request sends a request with a fresh id and returns its answer.
func (e *env) request(method string, params any) wireMsg {
	e.t.Helper()
	e.nextID++
	req := map[string]any{"jsonrpc": "2.0", "id": e.nextID, "method": method}
	if params != nil {
		req["params"] = params
	}
	b, _ := json.Marshal(req)
	e.send(string(b))
	m := e.recv()
	if string(m.ID) != strconv.Itoa(e.nextID) {
		e.t.Fatalf("answer id %s, want %d: %s", m.ID, e.nextID, m.raw)
	}
	return m
}

// initialize does the initialize exchange and returns the protocol version the server answered.
func (e *env) initialize(version string) string {
	e.t.Helper()
	m := e.request("initialize", map[string]any{"protocolVersion": version, "capabilities": map[string]any{},
		"clientInfo": map[string]string{"name": "test", "version": "1"}})
	if m.Error != nil {
		e.t.Fatalf("initialize: %+v", m.Error)
	}
	var r struct {
		ProtocolVersion string                     `json:"protocolVersion"`
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
		ServerInfo      struct{ Name, Version string }
	}
	if err := json.Unmarshal(m.Result, &r); err != nil {
		e.t.Fatal(err)
	}
	if _, ok := r.Capabilities["tools"]; !ok || r.ServerInfo.Name != "wavego" || r.ServerInfo.Version != "test" {
		e.t.Fatalf("initialize result %s", m.Result)
	}
	e.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	return r.ProtocolVersion
}

// call calls a tool and returns its text and whether it is an error.
func (e *env) call(name string, args map[string]any) (string, bool) {
	e.t.Helper()
	params := map[string]any{"name": name}
	if args != nil {
		params["arguments"] = args
	}
	m := e.request("tools/call", params)
	if m.Error != nil {
		e.t.Fatalf("%s: %+v", name, m.Error)
	}
	var res struct {
		Content []struct{ Type, Text string } `json:"content"`
		IsError bool                          `json:"isError"`
	}
	if err := json.Unmarshal(m.Result, &res); err != nil {
		e.t.Fatalf("%s: %v %s", name, err, m.Result)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if c.Type == "text" {
			b.WriteString(c.Text)
		}
	}
	return b.String(), res.IsError
}

func TestToolListIsExactlyEight(t *testing.T) {
	e := setup(t, 0)
	m := e.request("tools/list", nil)
	if m.Error != nil {
		t.Fatalf("tools/list: %+v", m.Error)
	}
	var res struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(m.Result, &res); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
		var schema struct {
			Type       string                     `json:"type"`
			Properties map[string]json.RawMessage `json:"properties"`
		}
		if !json.Valid(tl.InputSchema) || json.Unmarshal(tl.InputSchema, &schema) != nil ||
			schema.Type != "object" || len(schema.Properties) == 0 {
			t.Errorf("%s has no valid input schema: %s", tl.Name, tl.InputSchema)
		}
		if tl.Description == "" {
			t.Errorf("%s has no description", tl.Name)
		}
	}
	slices.Sort(names)
	want := slices.Clone(Tools)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Fatalf("tools %v, want %v", names, want)
	}
	for _, forbidden := range []string{"rollback", "gc", "config"} {
		for _, n := range names {
			if strings.Contains(n, forbidden) {
				t.Errorf("tool %s offers %s", n, forbidden)
			}
		}
	}
}

func TestStartRunsDetachedWithPRAndMax(t *testing.T) {
	e := setup(t, 0)
	e.runner.On("/bin/wavego run", core.Response{Stdout: "started p1-20261204-101500 in the background\n"})
	out, isErr := e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "docs/p1", "pr": "batch", "max": 2})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	if !strings.Contains(out, `"run":"p1-20261204-101500"`) {
		t.Fatalf("no run id: %s", out)
	}
	calls := e.runner.Calls()
	if len(calls) != 1 {
		t.Fatalf("calls %v", e.runner.Lines())
	}
	if got, want := calls[0].Line(), "/bin/wavego run docs/p1 --all --detach --pr batch --max 2"; got != want {
		t.Fatalf("ran %q, want %q", got, want)
	}
	if calls[0].Dir != e.repo {
		t.Fatalf("ran in %q, want %q", calls[0].Dir, e.repo)
	}

	// Packages named run as one batch; pr and max left out are not passed.
	e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "docs/p1", "packages": []string{"1.1", "1.2"}})
	if got, want := e.runner.Calls()[1].Line(), "/bin/wavego run docs/p1 1.1 1.2 --detach"; got != want {
		t.Fatalf("ran %q, want %q", got, want)
	}
}

func TestStartErrors(t *testing.T) {
	e := setup(t, 0)
	e.runner.On("/bin/wavego run", core.Response{Stderr: "wavego: run: p1 is running already\n", Exit: 2})
	out, isErr := e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "docs/p1"})
	if !isErr || !strings.Contains(out, "running already") {
		t.Fatalf("failed run not reported: %v %s", isErr, out)
	}
	for _, args := range []map[string]any{
		{"repo": e.repo, "plan": "../x"},
		{"repo": e.repo, "plan": "/abs"},
		{"repo": e.repo, "plan": "docs/none"},
		{"repo": e.repo, "plan": "docs/p1", "pr": "maybe"},
		{"repo": e.repo, "plan": "docs/p1", "packages": []string{"--force"}},
	} {
		if out, isErr := e.call(ToolStart, args); !isErr {
			t.Errorf("%v accepted: %s", args, out)
		}
	}
	if n := len(e.runner.Calls()); n != 1 {
		t.Fatalf("bad input executed wavego: %v", e.runner.Lines())
	}
}

func TestRepositoryOutsideTheListIsRefusedByEveryTool(t *testing.T) {
	e := setup(t, 0)
	outside := t.TempDir()
	alphaRun := e.ids[0] // a run of storetest.RepoA, which is not allowed
	cases := map[string]map[string]any{
		ToolProjects: {"repo": storetest.RepoA},
		ToolStart:    {"repo": outside, "plan": "docs/p1"},
		ToolPlan:     {"action": "list", "repo": outside},
		ToolStatus:   {"run": alphaRun},
		ToolReport:   {"run": alphaRun},
		ToolStop:     {"run": alphaRun},
		ToolResume:   {"run": alphaRun},
		ToolQueue:    {"repo": storetest.RepoA},
		ToolLand:     {"repo": outside, "dry_run": true},
		ToolTickets:  {"action": "create", "repo": outside, "title": "t"},
		ToolAnswer:   {"action": "answer", "id": "p:" + alphaRun + ":1.1", "text": "yes"},
		ToolFlow:     {"action": "create", "repo": outside, "plans": []string{"demo"}},
		ToolSync:     {"repo": outside},
		ToolTest:     {"repo": outside},
		ToolLook:     {"page": "run", "id": alphaRun},
		ToolTidy:     {"action": "list", "repo": outside},
		ToolProgress: {"repo": outside},
	}
	if len(cases) != len(Tools) {
		t.Fatalf("a tool is missing from the cases")
	}
	for name, args := range cases {
		out, isErr := e.call(name, args)
		want := "mcp.allow_repos"
		if args["run"] != nil || name == ToolAnswer || name == ToolLook {
			// A run id is looked up in the allowed repositories alone (v2.3 SPEC §2).
			want = "run " + alphaRun + " is in no allowed repository"
		}
		if !isErr || !strings.Contains(out, want) {
			t.Errorf("%s %v not refused: %v %s", name, args, isErr, out)
		}
	}
	// wave_status by repository is refused too.
	if out, isErr := e.call(ToolStatus, map[string]any{"repo": storetest.RepoA}); !isErr {
		t.Errorf("status of RepoA not refused: %s", out)
	}
	if len(e.runner.Calls()) != 0 {
		t.Fatalf("a refused call executed wavego: %v", e.runner.Lines())
	}
	if runs, _ := e.st.Runs(core.RunFilter{Unread: true}); len(runs) != 4 {
		t.Fatalf("a refused report marked a run read: %d unread", len(runs))
	}
	// Listing does not show what is not allowed.
	out, _ := e.call(ToolProjects, nil)
	if strings.Contains(out, storetest.RepoA) || !strings.Contains(out, e.repo) || !strings.Contains(out, `"prefix":"p1"`) {
		t.Fatalf("projects: %s", out)
	}
	out, _ = e.call(ToolQueue, nil)
	if !strings.Contains(out, `"other_waiting":1`) || strings.Contains(out, "9.9") {
		t.Fatalf("queue shows a run outside the list: %s", out)
	}
}

func TestReportMarksReadAndHasNoTranscript(t *testing.T) {
	e := setup(t, 0)
	id := e.ids[2] // beta, finished
	r, err := e.st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "THE-TRANSCRIPT-SAYS-THIS"
	os.WriteFile(filepath.Join(r.Dir(), "RUN-REPORT.md"), []byte("# Run report\nstatus: finished\n"), 0o644)
	pkg := r.PkgDir("1.1")
	os.WriteFile(filepath.Join(pkg, "report.md"), []byte("PACKAGE: 1.1\nSTATUS: done\n"), 0o644)
	for _, f := range []string{"stream.jsonl", "stderr.log", "brief.md", "prompt.txt"} {
		os.WriteFile(filepath.Join(pkg, f), []byte(secret+"\n"), 0o644)
	}

	out, isErr := e.call(ToolReport, map[string]any{"run": id, "full": true})
	if isErr || !strings.Contains(out, "# Run report") || strings.Contains(out, secret) {
		t.Fatalf("report: %v %s", isErr, out)
	}
	runs, err := e.st.Runs(core.RunFilter{Unread: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, rs := range runs {
		if rs.ID == id {
			t.Fatalf("run %s not marked read", id)
		}
	}
	out, isErr = e.call(ToolReport, map[string]any{"run": id, "pkg": "1.1"})
	if isErr || !strings.Contains(out, "STATUS: done") || strings.Contains(out, secret) {
		t.Fatalf("package report: %v %s", isErr, out)
	}
	if out, isErr := e.call(ToolReport, map[string]any{"run": id, "pkg": "../x"}); !isErr {
		t.Fatalf("a path as package accepted: %s", out)
	}

	// A running run's report says so and does not mark the run read.
	out, isErr = e.call(ToolReport, map[string]any{"run": e.ids[3], "full": true})
	if isErr || !strings.Contains(out, "no RUN-REPORT.md yet") {
		t.Fatalf("running report: %v %s", isErr, out)
	}
	runs, _ = e.st.Runs(core.RunFilter{Unread: true})
	found := false
	for _, rs := range runs {
		found = found || rs.ID == e.ids[3]
	}
	if !found {
		t.Fatal("a running run was marked read")
	}
}

func TestStatusOfRunningRunIsSmall(t *testing.T) {
	e := setup(t, 0)
	out, isErr := e.call(ToolStatus, map[string]any{"run": e.ids[3]})
	if isErr {
		t.Fatalf("error: %s", out)
	}
	if len(out) > StatusLimit {
		t.Fatalf("status is %d characters", len(out))
	}
	var ro runOut
	if err := json.Unmarshal([]byte(out), &ro); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if ro.ID != e.ids[3] || ro.Status != core.RunRunning || len(ro.Batches) != 1 {
		t.Fatalf("status %+v", ro)
	}
	var queued *pkgOut
	for i, p := range ro.Batches[0].Packages {
		if p.ID == "3.2" {
			queued = &ro.Batches[0].Packages[i]
		}
	}
	if queued == nil || queued.Status != core.PkgQueued || queued.Queue != 2 {
		t.Fatalf("3.2 should be queued second on the machine: %+v", ro.Batches[0].Packages)
	}

	// Every active run of the allowed repositories: only the beta run.
	out, _ = e.call(ToolStatus, nil)
	var all []runOut
	if err := json.Unmarshal([]byte(withoutTotals(out)), &all); err != nil || len(all) != 1 || all[0].ID != e.ids[3] {
		t.Fatalf("active runs: %v %s", err, out)
	}
	if len(out) > StatusLimit {
		t.Fatalf("status is %d characters", len(out))
	}
}

func TestStatusShrinksLargeRuns(t *testing.T) {
	o := runOut{ID: "x", Status: core.RunRunning}
	for n := 1; n <= 6; n++ {
		b := batchOut{N: n, Status: core.BatchDone}
		if n == 6 {
			b.Status = core.BatchRunning
		}
		for i := 0; i < 40; i++ {
			b.Packages = append(b.Packages, pkgOut{ID: "1." + strings.Repeat("9", i%5), Status: core.PkgDone,
				Reason: strings.Repeat("r", 100), Commit: "abcdef012345"})
		}
		o.Batches = append(o.Batches, b)
	}
	for level := 1; level <= 3; level++ {
		shrink(&o, level)
	}
	b, _ := json.Marshal(o)
	if len(b) > StatusLimit {
		t.Fatalf("still %d characters", len(b))
	}
	if o.Batches[0].Counts[core.PkgDone] != 40 || o.Batches[5].More != 20 {
		t.Fatalf("shrunk %+v", o.Batches[0])
	}
}

func TestNoToolBlocksOnARunStillGoing(t *testing.T) {
	if DefaultWait >= 2*time.Second {
		t.Fatalf("DefaultWait %v: tools must answer within two seconds", DefaultWait)
	}
	e := setup(t, 100*time.Millisecond)
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	e.runner.OnFunc("/bin/wavego", func(core.Call) core.Response { <-block; return core.Response{} })
	running := e.ids[3]
	cases := []struct {
		name string
		args map[string]any
	}{
		{ToolStart, map[string]any{"repo": e.repo, "plan": "docs/p1"}},
		{ToolStatus, map[string]any{"run": running}},
		{ToolStatus, nil},
		{ToolReport, map[string]any{"run": running}},
		{ToolReport, map[string]any{"run": running, "pkg": "3.1"}},
		{ToolStop, map[string]any{"run": running}},
		{ToolStop, map[string]any{"run": running, "now": true}},
		{ToolResume, map[string]any{"run": e.ids[2]}},
		{ToolQueue, nil},
		{ToolProjects, nil},
	}
	for _, c := range cases {
		t0 := time.Now()
		out, isErr := e.call(c.name, c.args)
		if d := time.Since(t0); d > 2*time.Second {
			t.Errorf("%s %v took %v", c.name, c.args, d)
		}
		if isErr {
			t.Errorf("%s %v: %s", c.name, c.args, out)
		}
	}
	lines := strings.Join(e.runner.Lines(), "\n")
	for _, want := range []string{
		"/bin/wavego stop " + running,
		"/bin/wavego stop " + running + " --now",
		"/bin/wavego resume " + e.ids[2] + " --detach",
	} {
		if !strings.Contains(lines, want) {
			t.Errorf("did not run %q; ran:\n%s", want, lines)
		}
	}
}

func TestStopAndResumeRefuseTheWrongState(t *testing.T) {
	e := setup(t, 0)
	out, isErr := e.call(ToolStop, map[string]any{"run": e.ids[2]})
	if isErr || !strings.Contains(out, "nothing to stop") {
		t.Fatalf("stop of a finished run: %v %s", isErr, out)
	}
	if out, isErr := e.call(ToolResume, map[string]any{"run": e.ids[3]}); !isErr {
		t.Fatalf("resume of a running run accepted: %s", out)
	}
	if out, isErr := e.call(ToolStatus, map[string]any{"run": "nope-20260101-000000"}); !isErr {
		t.Fatalf("unknown run accepted: %s", out)
	}
	if len(e.runner.Calls()) != 0 {
		t.Fatalf("ran %v", e.runner.Lines())
	}
}

func TestAllowListNormalizes(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip("no symlinks")
	}
	s := &server{allow: map[string]string{normRepo(link + "/"): link}}
	if _, err := s.allowed(dir); err != nil {
		t.Fatalf("symlinked allow entry: %v", err)
	}
	if _, err := s.allowed(dir + "/../" + filepath.Base(dir)); err != nil {
		t.Fatalf("unclean path: %v", err)
	}
	if _, err := s.allowed(""); err == nil {
		t.Fatal("empty repo accepted")
	}
}
