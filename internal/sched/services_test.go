package sched

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// withServices rewrites the world's RUN.tsv: header is the "# services:" value ("" for no header), and svc
// gives each package's value of a services column ("" for the plan's default).
func withServices(t *testing.T, w *world, header string, svc map[core.PackageID]string) {
	t.Helper()
	path := filepath.Join(w.root, planDir, "RUN.tsv")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	if header != "" {
		out = append(out, "# services: "+header)
	}
	for _, l := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		switch {
		case strings.HasPrefix(l, "# package\t"):
			l += "\tservices"
		case !strings.HasPrefix(l, "#"):
			id, _, _ := strings.Cut(l, "\t")
			for len(strings.Split(l, "\t")) < 4 {
				l += "\t"
			}
			l += "\t" + svc[core.PackageID(id)]
		}
		out = append(out, l)
	}
	writeFile(t, path, strings.Join(out, "\n")+"\n")
}

func queued(t *testing.T, w *world) map[core.PackageID]core.PkgQueuedData {
	t.Helper()
	out := map[core.PackageID]core.PkgQueuedData{}
	for _, e := range w.events() {
		if e.Type == core.EvPkgQueued {
			var d core.PkgQueuedData
			_ = e.Decode(&d)
			out[e.Pkg] = d
		}
	}
	return out
}

func TestLeasesCarryTheClass(t *testing.T) {
	w := newWorld(t, "1.1 1.2 1.3 1.4")
	withServices(t, w, "db", map[core.PackageID]string{"1.1": "none", "1.2": "all", "1.3": "redis,db"})
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	classes := map[core.PackageID]string{}
	for _, r := range w.queue.reqs {
		classes[r.Pkg] = r.Class
	}
	want := map[core.PackageID]string{"1.1": "bare", "1.2": "stack", "1.3": "svc:db,redis", "1.4": "svc:db", "batch-1": "svc:db"}
	if !reflect.DeepEqual(classes, want) {
		t.Fatalf("lease classes %v, want %v", classes, want)
	}
	q := queued(t, w)
	if q["1.1"].Class != "bare" || !reflect.DeepEqual(q["1.1"].Services, []string{"none"}) ||
		q["1.3"].Class != "svc:db,redis" || !reflect.DeepEqual(q["1.3"].Services, []string{"redis", "db"}) {
		t.Fatalf("pkg.queued %+v", q)
	}
	// Docker memory is sampled for every package but the bare one.
	for _, wt := range w.dock.bytes {
		if strings.HasSuffix(wt, "1.1") {
			t.Fatalf("the bare package's Docker memory was sampled: %v", w.dock.bytes)
		}
	}
	if !strings.Contains(strings.Join(w.dock.bytes, " "), "1.2") {
		t.Fatalf("the stack package's Docker memory was not sampled: %v", w.dock.bytes)
	}
}

func TestOldPlanLeasesAreStack(t *testing.T) {
	w := newWorld(t, "1.1")
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	for _, r := range w.queue.reqs {
		if r.Class != core.ClassStack {
			t.Fatalf("lease %+v", r)
		}
	}
	if q := queued(t, w)["1.1"]; q.Class != "" || q.Services != nil {
		t.Fatalf("an old plan's pkg.queued names services: %+v", q)
	}
	if !strings.Contains(strings.Join(w.dock.bytes, " "), "1.1") {
		t.Fatalf("Docker memory not sampled: %v", w.dock.bytes)
	}
}

func TestBareLeaseUsesTheClassEstimate(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	withServices(t, w, "", map[core.PackageID]string{"1.1": "none", "1.2": "all"})
	w.queue.estimate = func(class string) int64 {
		if class == core.ClassBare {
			return 2 << 30
		}
		return 6 << 30
	}
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatal(err)
	}
	est := map[core.PackageID]int64{}
	for _, r := range w.queue.reqs {
		est[r.Pkg] = r.Estimate
	}
	if est["1.1"] != 2<<30 || est["1.2"] != 6<<30 {
		t.Fatalf("estimates %v", est)
	}
}

func TestExtraServiceWarnsAndPackageStaysDone(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	withServices(t, w, "", map[core.PackageID]string{"1.1": "db", "1.2": "all"})
	w.dock.services = []string{"db", "mail", "redis"}
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	var extras []core.Event
	for _, e := range w.events() {
		if e.Type == core.EvServicesExtra {
			extras = append(extras, e)
		}
	}
	if len(extras) != 1 || extras[0].Pkg != "1.1" {
		t.Fatalf("services.extra events %+v", extras)
	}
	var d core.ServicesExtraData
	if err := extras[0].Decode(&d); err != nil || !reflect.DeepEqual(d.Services, []string{"mail", "redis"}) {
		t.Fatalf("services.extra data %+v %v", d, err)
	}
	st := core.Fold(w.events())
	for _, p := range st.Batches[0].Packages {
		if p.Status != core.PkgDone {
			t.Fatalf("%s is %s, want done", p.ID, p.Status)
		}
	}
	if !strings.Contains(w.out.String(), "mail, redis") {
		t.Errorf("no warning line:\n%s", w.out.String())
	}
}

func TestDryRunShowsServicesClassEstimateSource(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	withServices(t, w, "db", map[core.PackageID]string{"1.1": "none"})
	w.queue.rows = []core.EstimateRow{{Project: "repo", Kind: core.KindPackage, Class: "svc:db", Source: core.EstimateLearned,
		Peaks: []int64{1, 2}}}
	o := w.opts()
	o.DryRun = true
	if _, err := Run(context.Background(), w.deps(), o); err != nil {
		t.Fatal(err)
	}
	out := w.out.String()
	for _, want := range []string{"services none, class bare", "(default for bare, memory.bare_estimate)",
		"services db, class svc:db", "(learned from 2 sessions)"} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %q:\n%s", want, out)
		}
	}
}

func TestUnknownServiceFailsTheDryRun(t *testing.T) {
	w := newWorld(t, "1.1 1.2")
	withServices(t, w, "", map[core.PackageID]string{"1.1": "none", "1.2": "db,cache"})
	o := w.opts()
	o.DryRun = true

	// Without a compose file the names are taken as given.
	if _, err := Run(context.Background(), w.deps(), o); err != nil {
		t.Fatalf("no compose file: %v", err)
	}
	w.dock.compose = []string{"db", "web"}
	_, err := Run(context.Background(), w.deps(), o)
	if err == nil || !errors.As(err, new(*core.UsageError)) || !strings.Contains(err.Error(), "RUN.tsv line") ||
		!strings.Contains(err.Error(), `"cache"`) {
		t.Fatalf("err = %v", err)
	}
	// The start of a real run refuses it too.
	if _, err := Run(context.Background(), w.deps(), w.opts()); err == nil || !strings.Contains(err.Error(), `"cache"`) {
		t.Fatalf("run: %v", err)
	}
	if w.launc.started() != 0 {
		t.Fatal("a session started")
	}
}

// TestQueuedCarriesBriefSizes: pkg.queued records the brief's size without and with the files of its Reads
// line (v1.7), and an integration records neither.
func TestQueuedCarriesBriefSizes(t *testing.T) {
	w := newWorld(t, "1.1")
	impl := filepath.Join(w.root, planDir, "IMPLEMENTATION_PLAN.md")
	b, err := os.ReadFile(impl)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, impl, strings.Replace(string(b), "Do it.", "- **Reads:** `internal/x/notes.txt`.\n\nDo it.", 1))
	writeFile(t, filepath.Join(w.root, "internal", "x", "notes.txt"), strings.Repeat("a line to read\n", 40))
	if err := w.wait(w.start(w.opts())); err != nil {
		t.Fatalf("run: %v\n%s", err, w.out.String())
	}
	q := queued(t, w)
	if p := q["1.1"]; p.BriefBytes == 0 || p.BriefInlinedBytes < p.BriefBytes+600 {
		t.Fatalf("package 1.1 pkg.queued %+v: want both sizes, the second with the 600-byte file", p)
	}
	if i := q["batch-1"]; i.BriefBytes != 0 || i.BriefInlinedBytes != 0 {
		t.Fatalf("integration pkg.queued %+v: want no sizes", i)
	}
}
