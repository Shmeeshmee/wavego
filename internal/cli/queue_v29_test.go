package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/mem"
	"github.com/Shmeeshmee/wavego/internal/queue"
)

// TestQueueCommandTicketPlanLabel (v2.9 SPEC Q3): a ticket's planning session shows as "ticket plan #<n>",
// running or waiting; a triage and a package session show as before.
func TestQueueCommandTicketPlanLabel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	t.Setenv("WAVEGO_CONFIG", filepath.Join(home, "none.toml"))
	mi := filepath.Join(home, "meminfo")
	os.WriteFile(mi, []byte("MemTotal: 33554432 kB\nMemAvailable: 16777216 kB\n"), 0o644)
	t.Setenv(mem.MeminfoEnv, mi)

	q, err := queue.Open(home, config.Default().Memory, mem.NewProbe())
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	a, _ := q.Enqueue(core.LeaseRequest{RunID: "issue-12", Project: "demo", Pkg: core.TicketPlanPkg(12),
		Kind: core.KindTicketPlan, Estimate: 1 << 30, RunMax: 1, Class: core.ClassBare})
	b, _ := q.Enqueue(core.LeaseRequest{RunID: "wgo1-r1", Project: "demo", Pkg: core.PackageID(core.KindTriage),
		Kind: core.KindTriage, Estimate: 1 << 30, RunMax: 1, Class: core.ClassBare})
	c, _ := q.Enqueue(core.LeaseRequest{RunID: "issue-13", Project: "demo", Pkg: core.TicketPlanPkg(13),
		Kind: core.KindTicketPlan, Estimate: 64 << 30, RunMax: 1, Class: core.ClassBare})
	for _, id := range []string{a, b} {
		if ok, r, err := q.TryAdmit(id); !ok || err != nil {
			t.Fatalf("%s: %v %s %v", id, ok, r, err)
		}
	}
	q.TryAdmit(c)

	var out, errb bytes.Buffer
	if code := Main("test", []string{"queue"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	s := out.String()
	running, waiting, _ := strings.Cut(s, "WAITING")
	for _, want := range []string{"ticket plan #12", "ticketplan", "triage"} {
		if !strings.Contains(running, want) {
			t.Errorf("running part lacks %q:\n%s", want, s)
		}
	}
	if !strings.Contains(waiting, "ticket plan #13") {
		t.Errorf("waiting part lacks the ticket plan:\n%s", s)
	}
}
