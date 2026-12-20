package queue

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// A queue.json written before v2.1 reads as before, and looking for stop requests, or clearing none, leaves it
// as it is.
func TestOlderQueueFileReadsAsBefore(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	old := `{"leases":[` +
		`{"ID":"l1","RunID":"run-a","Project":"proj","Pkg":"1.1","Kind":"package","Estimate":6442450944,"RunMax":3,"Force":false,"Class":"","State":"running","EnqueuedAt":"2026-12-09T09:00:00Z","StartedAt":"2026-12-09T09:01:00Z","OwnerPID":100,"Reason":"","OwnerStart":1},` +
		`{"ID":"l2","RunID":"run-b","Project":"proj","Pkg":"2.1","Kind":"package","Estimate":6442450944,"RunMax":3,"Force":false,"Class":"","State":"queued","EnqueuedAt":"2026-12-09T09:02:00Z","StartedAt":"0001-01-01T00:00:00Z","OwnerPID":200,"Reason":"waiting","OwnerStart":1}` +
		`],"peaks":{"proj/package":[1073741824]}}`
	path := filepath.Join(e.home, FileName)
	if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	q := e.open(t, 100)
	leases, err := q.Snapshot()
	if err != nil || len(leases) != 2 || leases[0].ID != "l1" || leases[1].ID != "l2" {
		t.Fatalf("snapshot %+v, %v", leases, err)
	}
	adm, err := q.Admitted()
	if err != nil || len(adm) != 1 {
		t.Fatalf("admitted %+v, %v", adm, err)
	}
	if a := adm[0]; a.Lease != "l1" || a.Run != "run-a" || a.Pkg != "1.1" || a.Kind != core.KindPackage || a.Owner != 100 ||
		a.Estimate != 6<<30 || !a.Since.Equal(leases[0].StartedAt) {
		t.Fatalf("admitted %+v", a)
	}
	before, _ := os.ReadFile(path)
	if by, ok, err := q.StopRequested("l1"); by != "" || ok || err != nil {
		t.Fatalf("stop requested: %q %v %v", by, ok, err)
	}
	if err := q.ClearStop("l1"); err != nil {
		t.Fatalf("clear stop: %v", err)
	}
	if err := q.ClearStop("l2"); err != nil {
		t.Fatalf("clear stop: %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatalf("reading the stop requests changed queue.json:\n%s\n%s", before, after)
	}
	if est := q.Estimate("proj", core.KindPackage, "", 0); est <= 0 {
		t.Fatalf("estimate %d", est)
	}
}

func TestAdmittedEmpty(t *testing.T) {
	e := newEnv(t, 64*G, 64*G)
	adm, err := e.open(t, 100).Admitted()
	if err != nil || adm == nil || len(adm) != 0 {
		t.Fatalf("%v, %v", adm, err)
	}
}
