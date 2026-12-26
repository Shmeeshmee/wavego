package ticketplan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// fakeQueue admits or refuses at once and records what it was asked.
type fakeQueue struct {
	core.Queue
	admit   bool
	reason  string
	failErr error

	mu        sync.Mutex
	estimated []string // "project kind class"
	reqs      []core.LeaseRequest
	tries     int
	used      []int64
	released  map[string]int64
	releases  int
}

func (q *fakeQueue) Estimate(project, kind, class string, _ int64) int64 {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.estimated = append(q.estimated, project+" "+kind+" "+class)
	return 1 << 30
}

func (q *fakeQueue) Enqueue(r core.LeaseRequest) (string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.reqs = append(q.reqs, r)
	return "L1", nil
}

func (q *fakeQueue) TryAdmit(string) (bool, string, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.tries++
	return q.admit, q.reason, q.failErr
}

func (q *fakeQueue) Used(_ string, cur int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.used = append(q.used, cur)
	return nil
}

func (q *fakeQueue) Release(id string, peak int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.released == nil {
		q.released = map[string]int64{}
	}
	q.released[id] = peak
	q.releases++
	return nil
}

func (q *fakeQueue) Close() error { return nil }

// fakeProbe measures this process at base before the session and at base+session after.
type fakeProbe struct {
	core.MemProbe
	mu            sync.Mutex
	calls         int
	base, session int64
}

func (p *fakeProbe) Tree(pid int) (int64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pid != os.Getpid() {
		return 0, errors.New("not this process")
	}
	p.calls++
	if p.calls == 1 {
		return p.base, nil
	}
	return p.base + p.session, nil
}

// TestPlanTakesQueuePlace (v2.9 SPEC Q1): the planning session is enqueued with kind ticketplan, class bare,
// one at a time, with the project's learned estimate, and is released once with its measured peak.
func TestPlanTakesQueuePlace(t *testing.T) {
	home := isolate(t)
	repo := newRepo(t)
	f := &fake{files: map[string]string{TicketFile: readyJSON, "RUN.tsv": goodRun, "IMPLEMENTATION_PLAN.md": goodImpl, "SPEC.md": "# Spec\n"}}
	q := &fakeQueue{admit: true}
	probe := &fakeProbe{base: 40 << 20, session: 300 << 20}
	r, err := Plan(context.Background(), Options{Repo: repo, Issue: issue(7), Home: home, Claude: "claude-fake",
		Exec: f.exec(t), Queue: q, Mem: probe, Project: "demo"})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if f.argv == nil {
		t.Fatal("no session ran")
	}
	if len(q.estimated) != 1 || q.estimated[0] != "demo ticketplan bare" {
		t.Errorf("estimates asked: %v", q.estimated)
	}
	want := core.LeaseRequest{RunID: "issue-7", Project: "demo", Pkg: "issue-7", Kind: core.KindTicketPlan,
		Estimate: 1 << 30, RunMax: 1, Class: core.ClassBare}
	if len(q.reqs) != 1 || !reflect.DeepEqual(q.reqs[0], want) {
		t.Errorf("requests %+v, want %+v", q.reqs, want)
	}
	if q.tries != 1 {
		t.Errorf("TryAdmit asked %d times, want once", q.tries)
	}
	if q.releases != 1 || q.released["L1"] != 300<<20 {
		t.Errorf("released %d times: %v, want once with the 300M peak", q.releases, q.released)
	}
	if r.PeakBytes != 300<<20 || !r.Ready {
		t.Errorf("result %+v", r)
	}
	if len(q.used) == 0 || q.used[0] != 300<<20 {
		t.Errorf("used %v", q.used)
	}
}

// TestPlanNoPlace (v2.9 SPEC Q2): a queue that cannot admit the session at once gives ErrNoPlace with its
// reason; the request is taken back, no session runs and no work folder or worktree is made.
func TestPlanNoPlace(t *testing.T) {
	home := isolate(t)
	repo := newRepo(t)
	f := &fake{}
	q := &fakeQueue{reason: "memory: needs 6G, 2G free"}
	start := time.Now()
	_, err := Plan(context.Background(), Options{Repo: repo, Issue: issue(7), Home: home, Claude: "claude-fake",
		Exec: f.exec(t), Queue: q, Mem: &fakeProbe{}, Project: "demo"})
	if !errors.Is(err, ErrNoPlace) || !strings.Contains(err.Error(), "needs 6G") {
		t.Fatalf("err %v, want ErrNoPlace with the reason", err)
	}
	var np interface{ NoPlace() bool }
	if !errors.As(err, &np) || !np.NoPlace() {
		t.Errorf("%v has no NoPlace", err)
	}
	if time.Since(start) > 5*time.Second || q.tries != 1 {
		t.Errorf("asked %d times in %s: it should ask once, without waiting", q.tries, time.Since(start))
	}
	if f.argv != nil {
		t.Error("a session ran")
	}
	if q.releases != 1 || q.released["L1"] != 0 {
		t.Errorf("released %v (%d times), want the request taken back", q.released, q.releases)
	}
	if _, err := os.Stat(filepath.Join(home, "projects", "demo", "ticketplan")); !os.IsNotExist(err) {
		t.Errorf("a work folder was made: %v", err)
	}
}

// TestPlanQueueFails: a queue error is an error of its own, not ErrNoPlace, and the request is taken back.
func TestPlanQueueFails(t *testing.T) {
	home := isolate(t)
	repo := newRepo(t)
	q := &fakeQueue{failErr: errors.New("disk full")}
	_, err := Plan(context.Background(), Options{Repo: repo, Issue: issue(7), Home: home, Claude: "claude-fake",
		Exec: (&fake{}).exec(t), Queue: q, Mem: &fakeProbe{}, Project: "demo"})
	if err == nil || errors.Is(err, ErrNoPlace) || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err %v", err)
	}
	if q.releases != 1 {
		t.Errorf("released %d times", q.releases)
	}
}

func TestTicketPlanLabel(t *testing.T) {
	for pkg, want := range map[core.PackageID]string{core.TicketPlanPkg(12): "ticket plan #12", "1.1": "1.1",
		"issue-x": "issue-x", "issue-012": "issue-012", "triage": "triage"} {
		if got := core.TicketPlanLabel(pkg); got != want {
			t.Errorf("TicketPlanLabel(%q) = %q, want %q", pkg, got, want)
		}
	}
}
