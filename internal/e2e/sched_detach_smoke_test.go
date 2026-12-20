package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestSmokeRunDetached starts the harness plan with --detach and waits for the background run to finish.
func TestSmokeRunDetached(t *testing.T) {
	t.Parallel()
	h := New(t)
	out, code := h.Run("run", Plan, "--all", "--detach")
	if code != 0 || !strings.Contains(out, "in the background") {
		t.Fatalf("wavego run --detach: exit %d\n%s\n%s", code, out, h.Stderr)
	}
	deadline := time.Now().Add(runWait)
	for {
		files, _ := filepath.Glob(filepath.Join(h.Home, "projects", "*", "runs", "*", "events.jsonl"))
		if len(files) == 1 {
			b, _ := os.ReadFile(files[0])
			if strings.Contains(string(b), `"type":"run.finished"`) {
				if !strings.Contains(string(b), `"status":"finished"`) {
					log, _ := os.ReadFile(filepath.Join(filepath.Dir(files[0]), "supervisor.log"))
					t.Fatalf("run did not finish:\n%s\n%s", b, log)
				}
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the detached run did not finish")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if n := h.Git("rev-list", "--count", "--merges", Base+".."+Feature); n != "3" {
		t.Errorf("%s merges, want 3", n)
	}
	waitSupervisorExit(t, h.Home, deadline)
}

// waitSupervisorExit waits for the background supervisor (the pid of run.started) to exit: it still writes
// history.jsonl after run.finished, and the temporary home cannot be removed while it does.
func waitSupervisorExit(t *testing.T, home string, deadline time.Time) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(home, "projects", "*", "runs", "*", "events.jsonl"))
	if len(files) != 1 {
		return
	}
	b, _ := os.ReadFile(files[0])
	var first struct {
		Data struct {
			PID int `json:"pid"`
		} `json:"data"`
	}
	line, _, _ := strings.Cut(string(b), "\n")
	if json.Unmarshal([]byte(line), &first) != nil || first.Data.PID <= 0 {
		return
	}
	for syscall.Kill(first.Data.PID, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("the supervisor %d did not exit", first.Data.PID)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
