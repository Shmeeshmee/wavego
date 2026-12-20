package questions

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/detach"
)

// TestDetachedExecThroughDetach: a command an answer starts goes through detach.Start in a unit of its own,
// its output to the questions log, where the fallback's warning is written too.
func TestDetachedExecThroughDetach(t *testing.T) {
	var got []detach.Options
	old := startDetached
	startDetached = func(o detach.Options) (string, string, error) {
		got = append(got, o)
		return detach.HowSetsid, detach.Warning + " (x)", nil
	}
	t.Cleanup(func() { startDetached = old })
	logPath := filepath.Join(t.TempDir(), "q", LogFile)
	if err := DetachedExec("/opt/wavego", logPath)(context.Background(), "resume", "r-1", "--detach"); err != nil {
		t.Fatal(err)
	}
	o := got[0]
	if !strings.HasPrefix(o.Unit, "wavego-resume-") || o.LogPath != logPath ||
		!reflect.DeepEqual(o.Argv, []string{"/opt/wavego", "resume", "r-1", "--detach"}) || len(o.Env) == 0 {
		t.Fatalf("options %+v", o)
	}
	b, _ := os.ReadFile(logPath)
	if !strings.Contains(string(b), "warning: "+detach.Warning+" (x)") {
		t.Errorf("log %q", b)
	}
}

func TestExecUnit(t *testing.T) {
	now := time.Date(2026, 12, 15, 21, 0, 0, 5, time.UTC)
	if got := execUnit("tickets poll/x", now); got != "wavego-tickets-poll-x-20261215-210000-000000005" {
		t.Errorf("execUnit = %q", got)
	}
}
