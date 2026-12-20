package report_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// TestMain fixes the local time zone, which the run ids are made in, so the golden files hold everywhere.
func TestMain(m *testing.M) {
	time.Local = time.UTC
	os.Exit(m.Run())
}

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// golden compares got with testdata/<name>.golden (rewritten with -update).
func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("%v (run the test with -update to write it)", err)
	}
	if string(want) != got {
		t.Fatalf("%s differs from the golden file (-update rewrites it)\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

// now is the fixed "now" of the tests: an hour after the running seed run started.
var now = storetest.Start.Add(9*24*time.Hour + time.Hour)

// fixture is the seed plus a stopped run, with package and integration reports on disk.
type fixture struct {
	st                         *store.Store
	finished, running, stopped string
	ids                        []string
}

func setup(t *testing.T) *fixture {
	t.Helper()
	home := t.TempDir()
	ids := storetest.Seed(t, home)
	clk := core.NewFakeClock(storetest.Start.Add(10 * 24 * time.Hour))
	st, err := store.OpenWith(home, store.Options{Clock: clk, NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	// The plan frozen in run.json gives the types of the report's table (v1.7): 1.1 its own, 1.2 the header's.
	pl := &core.Plan{Dir: "docs/s1", Prefix: "s1", Base: "main", DefaultType: "feature",
		Packages: []core.Package{{ID: "1.1", Type: "contracts"}, {ID: "1.2"}, {ID: "2.1"}}}
	r, err := st.CreateRun(core.RunMeta{Repo: storetest.RepoA, PlanDir: "docs/s1", Prefix: "s1", Feature: "feat/s1", Plan: pl})
	if err != nil {
		t.Fatal(err)
	}
	emit := func(typ string, batch int, pkg core.PackageID, step time.Duration, data any) {
		e := core.NewEvent(typ, data)
		e.Batch, e.Pkg = batch, pkg
		if err := r.Emit(e); err != nil {
			t.Fatal(err)
		}
		clk.Advance(step)
	}
	u := func(in, out int64, cost float64, models ...string) core.Usage {
		x := core.Usage{Input: in, Output: out, CacheRead: 10 * in, CacheWrite: in, CostUSD: cost, ByModel: map[string]core.Usage{}}
		for _, m := range models {
			n := int64(len(models))
			x.ByModel[m] = core.Usage{Input: in / n, Output: out / n, CacheRead: 10 * in / n, CacheWrite: in / n, CostUSD: cost / float64(n)}
		}
		return x
	}
	s := time.Second
	emit(core.EvRunStarted, 0, "", s, core.RunStartedData{ID: r.ID(), Project: storetest.ProjectA, Repo: storetest.RepoA,
		Plan: "docs/s1", Prefix: "s1", Feature: "feat/s1", PR: core.PRPlan, Max: 2, Batches: [][]core.PackageID{{"1.1", "1.2"}, {"2.1"}}})
	emit(core.EvBatchStarted, 1, "", s, core.BatchStartedData{Packages: []core.PackageID{"1.1", "1.2"}, BaseHead: "0000"})
	emit(core.EvPkgQueued, 1, "1.1", 0, core.PkgQueuedData{Lease: "l1", Estimate: 4 << 30})
	emit(core.EvPkgQueued, 1, "1.2", s, core.PkgQueuedData{Lease: "l2", Estimate: 4 << 30})
	emit(core.EvPkgAdmitted, 1, "1.1", 0, core.PkgAdmittedData{WaitedMS: 1000})
	emit(core.EvSessionStarted, 1, "1.1", s, core.SessionStartedData{Kind: "package", Model: storetest.Model, Effort: "high", SessionID: "sess-11"})
	emit(core.EvPkgAdmitted, 1, "1.2", 0, core.PkgAdmittedData{WaitedMS: 5000})
	emit(core.EvSessionStarted, 1, "1.2", 2*s, core.SessionStartedData{Kind: "package", Model: storetest.Model, Effort: "medium", SessionID: "sess-12"})
	emit(core.EvToolStarted, 1, "1.1", 3*s, core.ToolStartedData{ID: "a", Name: "Edit", Summary: "/repo/a.go"})
	emit(core.EvToolFinished, 1, "1.1", s, core.ToolFinishedData{ID: "a", OK: true, DurationMS: 3000})
	emit(core.EvToolStarted, 1, "1.2", s, core.ToolStartedData{ID: "g", Name: "Agent", Summary: "Find the failing test"})
	emit(core.EvToolStarted, 1, "1.2", 2*s, core.ToolStartedData{ID: "h", Name: "Read", Summary: "/repo/x_test.go", ParentTool: "g", AgentID: "ag"})
	emit(core.EvToolFinished, 1, "1.2", s, core.ToolFinishedData{ID: "h", OK: true, DurationMS: 2000})
	emit(core.EvToolFinished, 1, "1.2", s, core.ToolFinishedData{ID: "g", OK: true, DurationMS: 6000})
	emit(core.EvCheckFinished, 1, "1.1", s, core.CheckFinishedData{Name: "go test", OK: true, DurationMS: 2000, Log: "checks/1-go-test.log"})
	emit(core.EvSessionExited, 1, "1.1", 0, core.SessionExitedData{DurationMS: 15000, Turns: 4, TerminalReason: "completed",
		Usage: u(4000, 800, 2.0, storetest.Model)})
	emit(core.EvMemPeak, 1, "1.1", 0, core.MemPeakData{CgroupBytes: 2 << 30, DockerBytes: 1 << 30, Estimate: 4 << 30})
	emit(core.EvPkgFinalized, 1, "1.1", s, core.PkgFinalizedData{Verdict: core.VerdictDone, Commit: "1111111111aa"})
	emit(core.EvCheckFinished, 1, "1.2", s, core.CheckFinishedData{Name: "go vet", OK: false, Exit: 1, DurationMS: 1000, Log: "checks/1-go-vet.log"})
	emit(core.EvSessionExited, 1, "1.2", 0, core.SessionExitedData{Exit: 1, DurationMS: 14000, Turns: 7, Error: "check failed",
		Usage: u(2000, 600, 1.0, storetest.Model, storetest.Subagent)})
	emit(core.EvPkgFinalized, 1, "1.2", s, core.PkgFinalizedData{Verdict: core.VerdictFailed, Stage: core.StageVerify, Reason: "go vet failed"})
	emit(core.EvWarning, 0, "", 0, core.WarningData{Text: "the effort of 1.2 was not passed"})
	emit(core.EvRunFinished, 0, "", 0, core.RunFinishedData{Status: core.RunStopped, Reason: "1.2 failed"})

	write := func(path, text string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(r.Dir(), "packages", "1.1", "report.md"), "PACKAGE: 1.1 First\nSTATUS: done\n")
	write(filepath.Join(r.Dir(), "packages", "1.2", "report.md"), "PACKAGE: 1.2 Second\nSTATUS: stopped\nSTOP REASON: go vet\n")
	fin, err := st.OpenRun(ids[0])
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(fin.Dir(), "packages", "1.1", "report.md"), "PACKAGE: 1.1\nSTATUS: done\n")
	write(filepath.Join(fin.Dir(), "packages", "1.2", "report.md"), "PACKAGE: 1.2\nSTATUS: done\n")
	write(filepath.Join(fin.Dir(), "batches", "1", "report.md"), "BATCH 1 integrated\n")
	return &fixture{st: st, finished: ids[0], running: ids[3], stopped: r.ID(), ids: ids}
}

func (f *fixture) view(t *testing.T, id string) *report.View {
	t.Helper()
	r, err := f.st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	v, err := report.Load(r)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestStatusGolden(t *testing.T) {
	f := setup(t)
	for name, id := range map[string]string{"finished": f.finished, "running": f.running, "stopped": f.stopped} {
		t.Run(name, func(t *testing.T) {
			var b bytes.Buffer
			if err := f.view(t, id).WriteStatus(&b, now); err != nil {
				t.Fatal(err)
			}
			golden(t, "status-"+name, b.String())
		})
	}
	var b bytes.Buffer
	f.view(t, f.running).WriteStatus(&b, now)
	if !strings.Contains(b.String(), "running for 1h00m") || !strings.Contains(b.String(), "3.2      queued") {
		t.Fatalf("running run:\n%s", b.String())
	}
}

func TestReportGolden(t *testing.T) {
	f := setup(t)
	fin := f.view(t, f.finished).Markdown(now)
	golden(t, "report-finished", fin)
	stop := f.view(t, f.stopped).Markdown(now)
	golden(t, "report-stopped", stop)

	for _, want := range []string{"| Batch | Package | Type | Result | Commit | Model | Effort | Duration | Queue wait |",
		"| 1 | 1.1 | - | done |", "| 1 | integration | - |",
		"## Totals per model", "| claude-opus-5-5 |", "| **all** |", "Pull request: " + storetest.PRURL} {
		if !strings.Contains(fin, want) {
			t.Errorf("finished report lacks %q", want)
		}
	}
	// The Type column (v1.7): the finished run has no plan in run.json, so no types; the stopped run's plan gives
	// 1.1 its own type and 1.2 the header's; an integration has none.
	for _, want := range []string{"| 1 | 1.1 | contracts | done |", "| 1 | 1.2 | feature | failed |", "| 1 | integration | - |"} {
		if !strings.Contains(stop, want) {
			t.Errorf("stopped report lacks %q", want)
		}
	}
	// Reports in order: 1.1, 1.2, then the integration.
	i1, i2, i3 := strings.Index(fin, "PACKAGE: 1.1"), strings.Index(fin, "PACKAGE: 1.2"), strings.Index(fin, "BATCH 1 integrated")
	if i1 < 0 || !(i1 < i2 && i2 < i3) {
		t.Errorf("reports out of order: %d %d %d", i1, i2, i3)
	}
	// The stopped run: per-model totals split the subagent's share; left to do names the commands.
	for _, want := range []string{"| claude-haiku-4-5 |", "verify: go vet failed", "the effort of 1.2 was not passed",
		"`wavego logs " + f.stopped + " 1.2`", "`wavego resume " + f.stopped + "`", "not done yet: 2.1"} {
		if !strings.Contains(stop, want) {
			t.Errorf("stopped report lacks %q", want)
		}
	}
}

func TestWriteReportFile(t *testing.T) {
	f := setup(t)
	r, _ := f.st.OpenRun(f.stopped)
	md, err := report.Write(r, now)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(r.Dir(), report.FileName))
	if err != nil || string(b) != md {
		t.Fatalf("RUN-REPORT.md: %v", err)
	}
}

func TestTraceGolden(t *testing.T) {
	f := setup(t)
	cases := []struct {
		name, id string
		pkg      core.PackageID
	}{{"finished", f.finished, ""}, {"stopped", f.stopped, ""}, {"stopped-1.2", f.stopped, "1.2"}, {"running", f.running, ""}}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var b bytes.Buffer
			if err := f.view(t, c.id).WriteTrace(&b, c.pkg, now); err != nil {
				t.Fatal(err)
			}
			golden(t, "trace-"+c.name, b.String())
		})
	}
	var b bytes.Buffer
	f.view(t, f.stopped).WriteTrace(&b, "", now)
	indent := func(prefix string) int {
		for _, l := range strings.Split(b.String(), "\n") {
			if rest := l[min(len(l), 10):]; strings.HasPrefix(strings.TrimLeft(rest, " "), prefix) {
				return len(rest) - len(strings.TrimLeft(rest, " "))
			}
		}
		t.Fatalf("no line %q in\n%s", prefix, b.String())
		return 0
	}
	if !(indent("run ") < indent("batch 1") && indent("batch 1") < indent("1.2") && indent("1.2") < indent("session") &&
		indent("session") < indent("Agent") && indent("Agent") < indent("Read")) {
		t.Fatalf("nesting wrong:\n%s", b.String())
	}
	if !strings.Contains(b.String(), "Agent  6s") || !strings.Contains(b.String(), "Read  2s") {
		t.Fatalf("durations missing:\n%s", b.String())
	}
	if err := f.view(t, f.stopped).WriteTrace(&b, "9.9", now); err == nil {
		t.Fatal("an unknown package is not an error")
	}
}

func TestLogsGolden(t *testing.T) {
	in, err := os.ReadFile(filepath.Join("testdata", "stream.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := (report.Transcript{W: &b}).Render(bytes.NewReader(in)); err != nil {
		t.Fatal(err)
	}
	golden(t, "logs", b.String())
	if strings.Contains(b.String(), "SECRET PLAN") || !strings.Contains(b.String(), "    > Read: /repo/x_test.go") {
		t.Fatalf("thinking shown or subagent not indented:\n%s", b.String())
	}
	b.Reset()
	if err := (report.Transcript{W: &b, Raw: true}).Render(bytes.NewReader(in)); err != nil {
		t.Fatal(err)
	}
	golden(t, "logs-raw", b.String())
	if b.String() != string(in) {
		t.Fatal("--raw changed the lines")
	}

	// The sample of testdata/claude-cli renders with nothing unreadable.
	sample, err := os.ReadFile(filepath.Join("..", "..", "testdata", "claude-cli", "stream-sample.jsonl"))
	if err != nil {
		t.Skip("no sample:", err)
	}
	b.Reset()
	(report.Transcript{W: &b}).Render(bytes.NewReader(sample))
	if strings.Contains(b.String(), "?? ") || !strings.Contains(b.String(), "> Bash: echo hello") ||
		!strings.Contains(b.String(), "hello plum") || !strings.Contains(b.String(), "== result: ok") {
		t.Fatalf("sample:\n%s", b.String())
	}
}

func TestFollow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stream.jsonl")
	lines, _ := os.ReadFile(filepath.Join("testdata", "stream.jsonl"))
	all := strings.SplitAfter(string(lines), "\n")
	var done atomic.Bool
	var out bytes.Buffer
	errc := make(chan error, 1)
	go func() {
		errc <- (report.Transcript{W: &out}).Follow(context.Background(), path, done.Load, 2*time.Millisecond)
	}()
	time.Sleep(10 * time.Millisecond) // the file does not exist yet
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	for i, l := range all {
		if i == 3 {
			f.WriteString(l[:10]) // half a line, then the rest
			time.Sleep(5 * time.Millisecond)
			f.WriteString(l[10:])
			continue
		}
		f.WriteString(l)
		time.Sleep(time.Millisecond)
	}
	f.Close()
	done.Store(true)
	select {
	case err := <-errc:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Follow did not return after done")
	}
	var want bytes.Buffer
	(report.Transcript{W: &want}).Render(bytes.NewReader(lines))
	if out.String() != want.String() {
		t.Fatalf("follow:\n%s\nwant:\n%s", out.String(), want.String())
	}

	// A transcript that never appears is an error once the session is over.
	err = (report.Transcript{W: &out}).Follow(context.Background(), path+".none", func() bool { return true }, time.Millisecond)
	if err == nil {
		t.Fatal("a missing transcript is not an error")
	}
}

func TestSessionOver(t *testing.T) {
	ev := func(typ string, pkg core.PackageID) core.Event {
		e := core.NewEvent(typ, struct{}{})
		e.Pkg = pkg
		return e
	}
	evs := []core.Event{ev(core.EvRunStarted, ""), ev(core.EvSessionStarted, "1.1")}
	if report.SessionOver(evs, "1.1") || report.SessionOver(evs, "1.2") {
		t.Fatal("over too early")
	}
	evs = append(evs, ev(core.EvSessionExited, "1.1"))
	if !report.SessionOver(evs, "1.1") || report.SessionOver(evs, "1.2") {
		t.Fatal("1.1 exited, 1.2 never started")
	}
	evs = append(evs, ev(core.EvRunFinished, ""))
	if !report.SessionOver(evs, "1.2") {
		t.Fatal("run over")
	}
}

func TestJSONParsesBack(t *testing.T) {
	f := setup(t)
	for _, id := range []string{f.finished, f.running, f.stopped} {
		doc := f.view(t, id).Doc(now)
		b, err := report.JSON(doc)
		if err != nil {
			t.Fatal(err)
		}
		var back report.StatusDoc
		if err := json.Unmarshal(b, &back); err != nil {
			t.Fatal(err)
		}
		b2, _ := report.JSON(back)
		if !bytes.Equal(b, b2) || back.ID != id || len(back.Batches) == 0 {
			t.Fatalf("round trip of %s:\n%s\n%s", id, b, b2)
		}
	}
	doc := f.view(t, f.stopped).Doc(now)
	if doc.Status != core.RunStopped || doc.Batches[0].Packages[1].Stage != core.StageVerify || doc.Ended == nil ||
		doc.Batches[0].Packages[1].WaitedMS != 5000 || doc.Usage.CostUSD != 3.0 {
		t.Fatalf("%+v", doc)
	}
	runs, err := f.st.Runs(core.RunFilter{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := report.JSON(report.RunDocs(runs))
	var back []report.RunDoc
	if err := json.Unmarshal(b, &back); err != nil || len(back) != 5 {
		t.Fatalf("%v %d", err, len(back))
	}
}

func TestList(t *testing.T) {
	f := setup(t)
	runs, _ := f.st.Runs(core.RunFilter{})
	var b bytes.Buffer
	if err := report.WriteList(&b, runs, now); err != nil {
		t.Fatal(err)
	}
	golden(t, "list", b.String())
	b.Reset()
	report.WriteList(&b, nil, now)
	if !strings.Contains(b.String(), "no runs") {
		t.Fatal(b.String())
	}
}

func TestClipboard(t *testing.T) {
	env := func(kv ...string) func(string) string {
		return func(k string) string {
			for i := 0; i < len(kv); i += 2 {
				if kv[i] == k {
					return kv[i+1]
				}
			}
			return ""
		}
	}
	var piped []string
	pipe := func(input, name string, args ...string) error {
		piped = append(piped, name+" "+strings.Join(args, " ")+": "+input)
		return nil
	}
	have := func(names ...string) func(string) (string, error) {
		return func(n string) (string, error) {
			for _, x := range names {
				if x == n {
					return "/usr/bin/" + n, nil
				}
			}
			return "", errors.New("not found")
		}
	}
	cases := []struct {
		c    report.Clipboard
		msg  string
		pipe string
	}{
		{report.Clipboard{Getenv: env(), LookPath: have("wl-copy", "xclip"), Pipe: pipe}, "skipped, no display", ""},
		{report.Clipboard{Getenv: env("WAYLAND_DISPLAY", "wayland-0", "DISPLAY", ":0"), LookPath: have("wl-copy", "xclip"), Pipe: pipe},
			"copied with wl-copy", "wl-copy : text"},
		{report.Clipboard{Getenv: env("WAYLAND_DISPLAY", "wayland-0", "DISPLAY", ":0"), LookPath: have("xclip"), Pipe: pipe},
			"copied with xclip", "xclip -selection clipboard: text"},
		{report.Clipboard{Getenv: env("DISPLAY", ":0"), LookPath: have(), Pipe: pipe}, "neither wl-copy nor xclip", ""},
	}
	for _, c := range cases {
		piped = nil
		msg, err := c.c.Copy("text")
		if err != nil || !strings.Contains(msg, c.msg) || strings.Join(piped, "") != c.pipe {
			t.Errorf("%q %v %q; want %q %q", msg, err, piped, c.msg, c.pipe)
		}
	}
	fail := report.Clipboard{Getenv: env("DISPLAY", ":0"), LookPath: have("xclip"),
		Pipe: func(string, string, ...string) error { return errors.New("boom") }}
	if _, err := fail.Copy("x"); err == nil {
		t.Error("a failing tool is not reported")
	}
}

func TestFormats(t *testing.T) {
	for in, want := range map[time.Duration]string{0: "-", 400 * time.Millisecond: "<1s", 12 * time.Second: "12s",
		185 * time.Second: "3m05s", 62 * time.Minute: "1h02m"} {
		if got := report.Dur(in); got != want {
			t.Errorf("Dur(%v) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[int64]string{0: "0", 950: "950", 1234: "1.2k", 3_400_000: "3.4M"} {
		if got := report.Tokens(in); got != want {
			t.Errorf("Tokens(%d) = %q, want %q", in, got, want)
		}
	}
	if report.Bytes(3<<30) != "3.0G" || report.Bytes(512<<20) != "512M" || report.Bytes(0) != "-" {
		t.Error("Bytes")
	}
}
