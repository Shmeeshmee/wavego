package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// v2.35 SPEC H5: `wavego queue` names who shares the containers, up and waited for; without a shared lease it is as
// before (queue-containers.golden).
func TestQueueSharedGolden(t *testing.T) {
	home := t.TempDir()
	run := storetest.SeedShared(t, home, false)
	now := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
	all := containerLeases(now)
	if got := sharedLeases(home, all); len(got) != 0 {
		t.Errorf("shared without shared services: %v", got)
	}
	up := core.Lease{ID: "L7", State: queue.StateRunning, OwnerPID: 42, EnqueuedAt: now.Add(-12 * time.Minute), StartedAt: now.Add(-12 * time.Minute),
		LeaseRequest: core.LeaseRequest{RunID: run, Project: "example-app", Kind: core.KindContainers, Class: "svc:cache,db", Estimate: 2 << 30}}
	waits := up
	waits.ID, waits.RunID, waits.State, waits.StartedAt = "L8", "demo-r2", queue.StateQueued, time.Time{}
	leases := append(all[:3:3], up, waits)
	var out bytes.Buffer
	if err := printQueue(&out, config.Default(), doctorProbe{total: 32 << 30, avail: 12 << 30}, leases,
		core.ContainerUse{Stacks: 3, Bytes: 7 << 30, Waiting: 1}, sharedLeases(home, leases), now); err != nil {
		t.Fatal(err)
	}
	golden(t, "queue-shared.golden", strings.ReplaceAll(out.String(), run, "s1-20261123-090000")) // the id has the local time
}
