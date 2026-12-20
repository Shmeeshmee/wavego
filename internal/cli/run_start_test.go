package cli

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// TestStartMessageSaysWhatAWaitingRunWaitsFor: a detached run started with --after says which run it waits
// for and the branch it starts on; a run that starts at once says it started. Both begin "run <id> started
// in the background (pid <n>)", which scripts and tests read.
func TestStartMessageSaysWhatAWaitingRunWaitsFor(t *testing.T) {
	st, err := store.OpenWith(t.TempDir(), store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	waiting, err := st.CreateRun(core.RunMeta{Repo: t.TempDir(), Prefix: "wa"})
	if err != nil {
		t.Fatal(err)
	}
	_ = waiting.Emit(core.NewEvent(core.EvRunWaiting, core.RunWaitingData{After: "pa-20261204-100000", Branch: "feat/demo"}))
	msg := startMessage(waiting, "pid 42", "/home/user/supervisor.log")
	for _, want := range []string{"run " + waiting.ID() + " started in the background (pid 42) and waits for run pa-20261204-100000 to finish", "feat/demo is checked out",
		"`wavego stop " + waiting.ID() + "`", "/home/user/supervisor.log"} {
		if !strings.Contains(msg, want) {
			t.Errorf("waiting: %q lacks %q", msg, want)
		}
	}
	started, err := st.CreateRun(core.RunMeta{Repo: t.TempDir(), Prefix: "st"})
	if err != nil {
		t.Fatal(err)
	}
	msg = startMessage(started, "pid 7", "log")
	if !strings.Contains(msg, "run "+started.ID()+" started in the background (pid 7)") || strings.Contains(msg, "waits") {
		t.Errorf("started: %q", msg)
	}
}
