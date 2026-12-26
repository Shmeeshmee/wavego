package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

func TestLogsFromAndPurged(t *testing.T) {
	home, ids := textSetup(t)
	st, err := store.OpenWith(home, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := st.OpenRun(ids[0])
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := range 250 {
		fmt.Fprintf(&b, `{"type":"assistant","message":{"content":[{"type":"text","text":"line-%d"}]}}`+"\n", i)
	}
	path := filepath.Join(r.Dir(), "packages", "1.1", "stream.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	out, errOut, code := textRun("logs", ids[0], "1.1", "--from", "0")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if code != 0 || len(lines) != 200 || lines[199] != "line-199" || !strings.Contains(errOut, "--from 200") {
		t.Fatalf("first page: exit %d, %d lines, %s", code, len(lines), errOut)
	}
	out, errOut, code = textRun("logs", ids[0], "1.1", "--from", "200")
	lines = strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if code != 0 || len(lines) != 50 || lines[0] != "line-200" || errOut != "" {
		t.Fatalf("second page: exit %d, %d lines, %q", code, len(lines), errOut)
	}
	// Without --from the whole transcript, as before.
	if out, _, _ := textRun("logs", ids[0], "1.1"); strings.Count(out, "\n") != 250 {
		t.Fatalf("whole: %d lines", strings.Count(out, "\n"))
	}
	for _, args := range [][]string{{"--from", "-3"}, {"--from", "0", "-f"}} {
		if _, errOut, code := textRun(append([]string{"logs", ids[0], "1.1"}, args...)...); code != core.ExitUsage {
			t.Fatalf("%v: exit %d %s", args, code, errOut)
		}
	}

	// Purged: the message with the time and the tool timeline from the events.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := r.Emit(core.NewEvent(core.EvPurgeDone, core.PurgeDoneData{Files: 3})); err != nil {
		t.Fatal(err)
	}
	evs, err := r.Events()
	if err != nil {
		t.Fatal(err)
	}
	at := evs[len(evs)-1].Time.UTC().Format("2006-01-02 15:04:05Z")
	out, errOut, code = textRun("logs", ids[0], "1.1")
	if code != 0 || !strings.Contains(out, "removed by the purge at "+at) || !strings.Contains(out, "Read") ||
		!strings.Contains(out, "Bash") {
		t.Fatalf("purged: exit %d\n%s%s", code, out, errOut)
	}
	// -f on a purged transcript: the one-line message, and it returns at once.
	out, errOut, code = textRun("logs", ids[0], "1.1", "-f")
	if code != 0 || strings.Count(out, "\n") != 1 || !strings.Contains(out, "removed by the purge at "+at) ||
		!strings.Contains(out, "wavego trace "+ids[0]+" --package 1.1") {
		t.Fatalf("-f purged: exit %d\n%s%s", code, out, errOut)
	}
}

// TestLogsOfAJoin: a join session of a graph run is named join-<k> and read from its own folder (v2.33).
func TestLogsOfAJoin(t *testing.T) {
	home, ids := textSetup(t)
	st, err := store.OpenWith(home, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	r, err := st.OpenRun(ids[0])
	if err != nil {
		t.Fatal(err)
	}
	e := core.NewEvent(core.EvJoinStarted, core.JoinStartedData{K: 1, Why: core.JoinConflict})
	e.Batch, e.Pkg = 1, core.JoinPkg(1)
	if err := r.Emit(e); err != nil {
		t.Fatal(err)
	}
	dir := core.JoinDir(r.Dir(), 1)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"assistant","message":{"content":[{"type":"text","text":"joined"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "stream.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, errOut, code := textRun("logs", ids[0], "join-1"); code != 0 || !strings.Contains(out, "joined") {
		t.Errorf("exit %d\n%s%s", code, out, errOut)
	}
	if _, errOut, code := textRun("logs", ids[0], "join-2"); code != core.ExitUsage || !strings.Contains(errOut, "join-2") {
		t.Errorf("an unknown join: exit %d %s", code, errOut)
	}
}
