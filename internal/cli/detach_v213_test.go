package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/core"
	bg "github.com/Shmeeshmee/wavego/internal/detach"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// fakeDetach replaces detach.Start for the test: it records the options and answers how and warning.
func fakeDetach(t *testing.T, how, warning string, err error) *[]bg.Options {
	t.Helper()
	var got []bg.Options
	old := startDetached
	startDetached = func(o bg.Options) (string, string, error) {
		got = append(got, o)
		if o.Started != nil && how == bg.HowSetsid {
			o.Started(4242)
		}
		return how, warning, err
	}
	t.Cleanup(func() { startDetached = old })
	return &got
}

func newTestRun(t *testing.T) core.Run {
	t.Helper()
	st, err := store.OpenWith(t.TempDir(), store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	run, err := st.CreateRun(core.RunMeta{Repo: t.TempDir(), Prefix: "dt"})
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func warnings(t *testing.T, run core.Run) []string {
	t.Helper()
	evs, err := run.Events()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		var d core.WarningData
		if e.Type == core.EvWarning && e.Decode(&d) == nil {
			out = append(out, d.Text)
		}
	}
	return out
}

// TestSupervisorInAUnit: the supervisor starts through detach.Start in the unit wavego-<run-id>, with the
// starter's environment, in the repository, its output to supervisor.log; no warning is recorded.
func TestSupervisorInAUnit(t *testing.T) {
	got := fakeDetach(t, bg.HowUnit, "", nil)
	run := newTestRun(t)
	t.Setenv("WAVEGO_DETACH_TEST", "1")
	var out, errOut bytes.Buffer
	if err := startSupervisor(&out, &errOut, run, "/opt/wavego", "/repo"); err != nil {
		t.Fatal(err)
	}
	o := (*got)[0]
	if o.Unit != "wavego-"+run.ID() || !reflect.DeepEqual(o.Argv, []string{"/opt/wavego", "--_supervise", run.ID()}) ||
		o.Dir != "/repo" || o.LogPath != filepath.Join(run.Dir(), "supervisor.log") {
		t.Fatalf("options %+v", o)
	}
	if !contains(o.Env, "WAVEGO_DETACH_TEST=1") {
		t.Error("the starter's environment is not passed")
	}
	if want := "run " + run.ID() + " started in the background (unit wavego-" + run.ID() + ")"; !strings.Contains(out.String(), want) {
		t.Errorf("%q lacks %q", out.String(), want)
	}
	if w := warnings(t, run); len(w) != 0 || errOut.Len() != 0 {
		t.Errorf("warnings %q, stderr %q", w, errOut.String())
	}
}

// TestSupervisorFallback: without a user manager the run says its pid, and the warning is recorded in the
// run and printed.
func TestSupervisorFallback(t *testing.T) {
	warning := bg.Warning + " (systemd-run is not installed)"
	fakeDetach(t, bg.HowSetsid, warning, nil)
	run := newTestRun(t)
	var out, errOut bytes.Buffer
	if err := startSupervisor(&out, &errOut, run, "/opt/wavego", "/repo"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "started in the background (pid 4242)") {
		t.Errorf("stdout %q", out.String())
	}
	if w := warnings(t, run); !reflect.DeepEqual(w, []string{warning}) {
		t.Errorf("warnings %q", w)
	}
	if !strings.Contains(errOut.String(), warning) {
		t.Errorf("stderr %q", errOut.String())
	}
}

// TestSupervisorRefused: a unit of the run still active refuses the start.
func TestSupervisorRefused(t *testing.T) {
	fakeDetach(t, "", "", errors.New("unit wavego-x is still active: a supervisor of it runs already"))
	run := newTestRun(t)
	var out, errOut bytes.Buffer
	err := startSupervisor(&out, &errOut, run, "/opt/wavego", "/repo")
	if err == nil || !strings.Contains(err.Error(), "still active") || out.Len() != 0 {
		t.Fatalf("err %v, stdout %q", err, out.String())
	}
}

// landCmd is a command whose output the test reads.
func landCmd() (*cobra.Command, *bytes.Buffer) {
	var out bytes.Buffer
	c := &cobra.Command{}
	c.SetOut(&out)
	c.SetErr(&out)
	return c, &out
}

// TestLandDetachInAUnit: land --detach starts in a unit wavego-land-<time> with the child's mark in its
// environment and prints the run id the land wrote to its log.
func TestLandDetachInAUnit(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	t.Setenv("WAVEGO_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
	var got []bg.Options
	old := startDetached
	startDetached = func(o bg.Options) (string, string, error) {
		got = append(got, o)
		_ = os.WriteFile(o.LogPath, []byte("land land-20261215-100000: 1 pull request\n"), 0o644)
		return bg.HowUnit, "", nil
	}
	t.Cleanup(func() { startDetached = old })
	c, out := landCmd()
	if err := detachLand(c, landRequest{}); err != nil {
		t.Fatal(err)
	}
	o := got[0]
	if !strings.HasPrefix(o.Unit, "wavego-land-") || strings.Contains(o.Unit, ".") || !contains(o.Env, landChildEnv+"=1") || o.Argv[1] != "land" {
		t.Fatalf("options %+v", o)
	}
	if want := "land land-20261215-100000 started in the background (unit " + o.Unit + ")"; !strings.Contains(out.String(), want) {
		t.Errorf("%q lacks %q", out.String(), want)
	}
}

// TestLandDetachEndedWithoutARun: a background land whose unit ended without naming a run prints its log; an
// error line in it makes the start fail.
func TestLandDetachEndedWithoutARun(t *testing.T) {
	for _, c := range []struct {
		log     string
		failed  bool
		warning string
	}{{"no reviewed pull requests\n", false, ""}, {"wavego: gh is not signed in\n", true, bg.Warning + " (x)"}} {
		t.Setenv("WAVEGO_HOME", t.TempDir())
		t.Setenv("WAVEGO_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
		old, oldActive := startDetached, landUnitActive
		startDetached = func(o bg.Options) (string, string, error) {
			_ = os.WriteFile(o.LogPath, []byte(c.log), 0o644)
			return bg.HowUnit, c.warning, nil
		}
		landUnitActive = func(string) bool { return false }
		cmd, out := landCmd()
		err := detachLand(cmd, landRequest{})
		startDetached, landUnitActive = old, oldActive
		if (err != nil) != c.failed || !strings.Contains(out.String(), strings.TrimSpace(c.log)) {
			t.Errorf("log %q: err %v, out %q", c.log, err, out.String())
		}
		if c.warning != "" && !strings.Contains(out.String(), "warning: "+c.warning) {
			t.Errorf("no warning in %q", out.String())
		}
	}
}

// TestDoctorDetach: doctor says whether a detached run gets a unit of its own, and why not.
func TestDoctorDetach(t *testing.T) {
	env, _ := okEnv(t)
	env.Detach = func() string { return "" }
	if l := lineOf(t, doctor(env), "detach"); l.Level != levelOK || !strings.Contains(l.Text, "systemd user service of its own") {
		t.Errorf("%+v", l)
	}
	env.Detach = func() string { return "systemd-run is not installed" }
	l := lineOf(t, doctor(env), "detach")
	if l.Level != levelWarning || !strings.Contains(l.Text, "starter's group (systemd-run is not installed)") ||
		!strings.Contains(l.Text, "the run stops with it") {
		t.Errorf("%+v", l)
	}
}

// TestDoctorTicketsKillMode: an installed service without KillMode=process is a warning that names the
// command that rewrites it; one with it is not.
func TestDoctorTicketsKillMode(t *testing.T) {
	for _, no := range []bool{true, false} {
		env, _ := okEnv(t)
		env.Cfg.Tickets.Repos = []string{"/src/app"}
		env.Timer = func() timerState {
			return timerState{Installed: true, Enabled: true, Last: "Mon", Result: "success", NoKillMode: no}
		}
		l := lineOf(t, doctor(env), "tickets")
		has := strings.Contains(l.Text, "has no KillMode=process") && strings.Contains(l.Text, "`wavego tickets timer install` rewrites it")
		if has != no || (l.Level == levelWarning) != no {
			t.Errorf("NoKillMode %v: %+v", no, l)
		}
	}
}

// TestTimerStateReadsKillMode: readTimerState tells a service written before v2.13 from one install writes.
func TestTimerStateReadsKillMode(t *testing.T) {
	installedTimer(t, "UnitFileState=enabled\n", "ActiveState=inactive\n")
	if !readTimerState().NoKillMode {
		t.Error("a service without KillMode counts as having it")
	}
	_, dir := fakeTimer(t)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	text := serviceUnit(timerConfig{Binary: "/usr/local/bin/wavego", PATH: "/usr/bin"})
	if err := os.WriteFile(filepath.Join(dir, timerService), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if readTimerState().NoKillMode {
		t.Error("the service install writes lacks KillMode")
	}
}
