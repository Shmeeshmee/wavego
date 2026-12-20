package web

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// bigStream writes a transcript of at least size bytes: one text entry a line, entry i says "entry-<i>".
func bigStream(t *testing.T, path string, size int64) int {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriterSize(f, 1<<20)
	pad := strings.Repeat("x", 900)
	var n int64
	i := 0
	for ; n < size; i++ {
		k, _ := fmt.Fprintf(w, `{"type":"assistant","message":{"content":[{"type":"text","text":"entry-%d %s"}]}}`+"\n", i, pad)
		n += int64(k)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return i
}

// heapAlloc is the bytes of the heap's live and not yet collected objects.
func heapAlloc() uint64 {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

// peakGrowth runs fn and returns how far the heap rose over its level before fn, at its highest while fn ran
// or once it returned. The garbage collector runs at GOGC 10 meanwhile, so garbage stays within a tenth of
// the live heap and the peak is what fn holds, not when a collection happens to come. The heap is sampled
// every 100µs; a page that holds the whole file holds it until it is rendered, far longer than that.
func peakGrowth(fn func()) uint64 {
	defer debug.SetGCPercent(debug.SetGCPercent(10))
	runtime.GC()
	base := heapAlloc()
	stop, peak := make(chan struct{}), make(chan uint64)
	go func() {
		top := base
		tick := time.NewTicker(100 * time.Microsecond)
		defer tick.Stop()
		for {
			if h := heapAlloc(); h > top {
				top = h
			}
			select {
			case <-stop:
				peak <- top
				return
			case <-tick.C:
			}
		}
	}()
	fn()
	close(stop)
	top := <-peak
	runtime.GC()
	if h := heapAlloc(); h > top {
		top = h
	}
	if top < base {
		return 0
	}
	return top - base
}

// TestBigTranscriptPages does not run in parallel: it measures the process's heap, and no other test may
// allocate while it does. It sees what one request holds at its highest, so a page that reads the whole
// stream into memory fails even when it shows only 200 entries.
func TestBigTranscriptPages(t *testing.T) {
	f := setup(t)
	id := f.ids[0]
	r, err := f.st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	const size, limit = 32 << 20, 8 << 20 // the stream, and what a page may hold: a page is about 0.2 MB
	total := bigStream(t, filepath.Join(r.Dir(), "packages", "1.1", "stream.jsonl"), size)

	// The first page.
	var body string
	if g := peakGrowth(func() {
		body = f.page(t, "/runs/"+id+"/1.1", "entry-0 ", "entry-199 ", "entries 1 to 200", `href="?from=200"`)
	}); g > limit {
		t.Fatalf("the first page grew the heap by %d bytes", g)
	} else {
		t.Logf("the first page grew the heap by %d bytes", g)
	}
	if strings.Contains(body, "entry-200 ") || strings.Contains(body, "earlier entries") {
		t.Fatal("the first page holds more than its 200 entries")
	}

	// The second page starts where the first ended.
	var p PkgPage
	f.api(t, "/api/runs/"+id+"/1.1?from=200", &p)
	if len(p.Transcript) != PageSize || p.TranscriptFrom != 200 || p.TranscriptPrev != 0 || p.TranscriptNext != 400 {
		t.Fatalf("second page: %d entries, from %d prev %d next %d", len(p.Transcript), p.TranscriptFrom, p.TranscriptPrev,
			p.TranscriptNext)
	}
	if !strings.HasPrefix(p.Transcript[0].Text, "entry-200 ") || !strings.HasPrefix(p.Transcript[199].Text, "entry-399 ") {
		t.Fatalf("second page runs %q .. %q", p.Transcript[0].Text[:12], p.Transcript[199].Text[:12])
	}

	// The last page reads the whole file and still holds one page.
	last := total - total%PageSize
	if last == total {
		last -= PageSize
	}
	var lp PkgPage
	if g := peakGrowth(func() {
		f.api(t, fmt.Sprintf("/api/runs/%s/1.1?from=%d", id, last), &lp)
	}); g > limit {
		t.Fatalf("the last page grew the heap by %d bytes", g)
	} else {
		t.Logf("the last page grew the heap by %d bytes", g)
	}
	if lp.TranscriptNext != -1 || len(lp.Transcript) != total-last ||
		!strings.HasPrefix(lp.Transcript[len(lp.Transcript)-1].Text, fmt.Sprintf("entry-%d ", total-1)) {
		t.Fatalf("last page: %d entries, next %d", len(lp.Transcript), lp.TranscriptNext)
	}
}

func TestTranscriptPageBounds(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := f.ids[0]
	// The fixture's transcript fits one page: no links to other pages.
	var p PkgPage
	f.api(t, "/api/runs/"+id+"/1.1", &p)
	if p.TranscriptFrom != 0 || p.TranscriptPrev != -1 || p.TranscriptNext != -1 || p.Purged != "" {
		t.Fatalf("%+v", p)
	}
	body := f.page(t, "/runs/"+id+"/1.1")
	if strings.Contains(body, `class="pager"`) {
		t.Fatal("a one-page transcript shows page links")
	}
	// Past the end: an empty page with a way back.
	f.page(t, "/runs/"+id+"/1.1?from=400", "no transcript from entry 401 on", `href="?from=200"`)
	for _, q := range []string{"-1", "abc"} {
		if code, _, body := f.get(t, "/runs/"+id+"/1.1?from="+q); code != 400 || !strings.Contains(body, "not an entry number") {
			t.Fatalf("from=%s: %d %s", q, code, body)
		}
		if code, _, _ := f.get(t, "/api/runs/"+id+"/1.1?from="+q); code != 400 {
			t.Fatalf("api from=%s: %d", q, code)
		}
	}
}

func TestPurgedTranscript(t *testing.T) {
	t.Parallel()
	f := setup(t)
	id := f.ids[0]
	r, err := f.st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(r.Dir(), "packages", "1.1", "stream.jsonl")); err != nil {
		t.Fatal(err)
	}
	// Without purge.done a missing transcript is just missing.
	f.page(t, "/runs/"+id+"/1.1", "no transcript")

	if err := r.Emit(core.NewEvent(core.EvPurgeDone, core.PurgeDoneData{PlanCommit: "abc1234", PlanArchive: "plan",
		Branches: []string{"wt/a1/1.1", "wt/a1/1.2"}, Files: 7, Bytes: 3 << 20, Warnings: []string{"branch wt/a1/2.1 kept"}})); err != nil {
		t.Fatal(err)
	}
	evs, err := r.Events()
	if err != nil {
		t.Fatal(err)
	}
	at := fmtTime(evs[len(evs)-1].Time)
	body := f.page(t, "/runs/"+id+"/1.1", "removed by the purge at "+at, "Read something", "Bash something")
	if strings.Contains(body, "no transcript") {
		t.Fatal("the purged transcript is shown as missing")
	}
	var p PkgPage
	f.api(t, "/api/runs/"+id+"/1.1", &p)
	if p.Purged != at || len(p.Tools) != 2 || len(p.Transcript) != 0 {
		t.Fatalf("%+v", p)
	}
	// Another package whose transcript is still there is shown as before.
	f.page(t, "/runs/"+id+"/batch-1", "merging batch one")

	// The run page shows what the purge removed.
	f.page(t, "/runs/"+id, "<h2>Purge</h2>", "wt/a1/1.1", "wt/a1/1.2", "abc1234", "branch wt/a1/2.1 kept", fmtBytes(3<<20))
	var rp RunPage
	f.api(t, "/api/runs/"+id, &rp)
	if rp.Purge == nil || rp.Purge.Files != 7 || rp.Purge.Bytes != 3<<20 || len(rp.Purge.Branches) != 2 || rp.Purge.Time != at {
		t.Fatalf("purge %+v", rp.Purge)
	}
}

func TestRunPageWithoutPurge(t *testing.T) {
	t.Parallel()
	f := setup(t)
	body := f.page(t, "/runs/"+f.ids[0])
	if strings.Contains(body, "<h2>Purge</h2>") {
		t.Fatal("a run that was not purged shows a purge")
	}
	var rp RunPage
	if m := f.api(t, "/api/runs/"+f.ids[0], &rp); rp.Purge != nil || m["purge"] != nil {
		t.Fatalf("purge %+v", rp.Purge)
	}
}
