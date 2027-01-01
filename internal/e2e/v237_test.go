package e2e

// The end-to-end scenarios of the v2.37 SPEC: a run started from the chat's server, whose environment names no
// user session, gets a systemd user service of its own (S2); and no command of the harness finds the real user
// manager of the machine the tests run on (S3).

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/detach"
	"github.com/Shmeeshmee/wavego/internal/mem"
)

// shortEnvV237 leaves the commands of h only HOME, PATH and the harness's own variables, as a desktop application
// that starts `wavego mcp` does: nothing names a user session.
func shortEnvV237(h *Harness) {
	h.Env = slices.DeleteFunc(h.Env, func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		for _, p := range []string{"WAVEGO_", "FAKECLAUDE_", "GIT_"} {
			if strings.HasPrefix(k, p) {
				return false
			}
		}
		return k != "HOME" && k != "PATH" && k != "WAVE_CLAUDE" && k != harnessMark
	})
}

// TestE2EV237HarnessFindsNoManager: with a systemd that would answer on PATH, a detached start and the doctor
// still look for the user's bus only in the harness's own folder, which has none, and ask systemd nothing: on a
// machine with a real user manager the tests start nothing in it (SPEC S3).
func TestE2EV237HarnessFindsNoManager(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	fake := fakeSystemdOnPath(t, h)
	why := "(no user session: XDG_RUNTIME_DIR is not set and " + filepath.Join(h.RuntimeDir, "bus") + " does not exist)"
	if out, _ := h.Run("doctor"); !strings.Contains(out, "a detached run starts in the starter's group "+why) {
		t.Errorf("the doctor's detach line does not say %q:\n%s", why, out)
	}
	mustRun(t, h, 0, "run", Plan, "--all", "--detach")
	if !strings.Contains(h.Stderr, "warning: "+detach.Warning+" "+why) {
		t.Errorf("run --detach printed %q, want the fallback warning with %q", h.Stderr, why)
	}
	waitFor(t, h, "the run to end", finishedRuns(1))
	assertFinished(t, h)
	waitSupervisorsGone(t, h)
	if calls := slices.Concat(fakeCalls(t, fake, "run"), fakeCalls(t, fake, "ctl")); len(calls) != 0 {
		t.Errorf("systemd was asked although the harness gives no user session: %q", calls)
	}
}

// TestE2EV237ChatRunInAUnit: `wavego mcp`, started with a short environment on a machine whose runtime folder has
// a bus, starts the run of a wave_start through systemd-run in the unit wavego-<id>, passes the two variables of
// the user session on, and the run finishes with no fallback warning (SPEC S2).
func TestE2EV237ChatRunInAUnit(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	fake := fakeSystemdOnPath(t, h)
	runtime := filepath.Join(h.Root, "runtime")
	bus := filepath.Join(runtime, "bus")
	h.write(bus, "") // stands in for the socket: only its being there is looked at
	shortEnvV237(h)
	h.Env = append(h.Env, mem.RuntimeDirEnv+"="+runtime)
	mustRun(t, h, 0, "allow")

	c, end := startServerV236(t, h)
	started := blocksV236(c, "wave_start", map[string]any{"repo": h.Repo, "plan": Plan})
	var s struct {
		Run string `json:"run"`
	}
	if err := json.Unmarshal([]byte(started[0]), &s); err != nil || s.Run == "" {
		t.Fatalf("wave_start answered %q (%v), want the run", started, err)
	}
	end()

	evs := waitFor(t, h, "the run to end", finishedRuns(1))
	assertFinished(t, h)
	assertNoFallback(t, evs)
	waitSupervisorsGone(t, h)
	calls := fakeCalls(t, fake, "run")
	if len(calls) != 1 {
		t.Fatalf("%d systemd-run calls, want 1: %q", len(calls), calls)
	}
	assertUnitCall(t, h, calls[0], s.Run)
	for _, want := range []string{"--setenv=XDG_RUNTIME_DIR=" + runtime, "--setenv=DBUS_SESSION_BUS_ADDRESS=unix:path=" + bus} {
		if !slices.Contains(calls[0], want) {
			t.Errorf("systemd-run argv lacks %q: %q", want, calls[0])
		}
	}
}
