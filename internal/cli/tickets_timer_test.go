package cli

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var updateTimer = flag.Bool("update-timer", false, "rewrite the golden unit files of the tickets timer in testdata")

// timerGolden compares got with testdata/<name>, or rewrites it with -update-timer.
func timerGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *updateTimer {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run the test with -update-timer to write it)", err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n%s", path, got)
	}
}

// fakeSystemctl stands for `systemctl --user`: it records each call and answers from out by the joined
// arguments; noManager makes every call fail as on a machine without a user manager.
type fakeSystemctl struct {
	calls     []string
	out       map[string]string
	fail      map[string]error
	noManager bool
}

// fakeTimer replaces everything the timer reaches and returns the fake systemctl and the unit folder.
func fakeTimer(t *testing.T) (*fakeSystemctl, string) {
	t.Helper()
	f := &fakeSystemctl{out: map[string]string{}, fail: map[string]error{}}
	dir := filepath.Join(t.TempDir(), "systemd", "user")
	cfg := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfg, []byte("[run]\npath = [\"/opt/tools/bin\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WAVEGO_CONFIG", cfg)
	env := map[string]string{"PATH": "/usr/bin:/opt/tools/bin:/bin", "WAVEGO_CONFIG": cfg}
	oldGOOS, oldDir, oldCtl, oldSelf, oldEnv := timerGOOS, timerUnitDir, timerSystemctl, timerSelf, timerEnv
	timerGOOS = "linux"
	timerUnitDir = func() (string, error) { return dir, nil }
	timerSystemctl = func(args ...string) (string, error) {
		k := strings.Join(args, " ")
		f.calls = append(f.calls, k)
		if f.noManager {
			return "", errors.New("exit status 1: Failed to connect to bus: No medium found")
		}
		return f.out[k], f.fail[k]
	}
	timerSelf = func() (string, error) { return "/usr/local/bin/wavego", nil }
	timerEnv = func(name string) string { return env[name] }
	t.Cleanup(func() {
		timerGOOS, timerUnitDir, timerSystemctl, timerSelf, timerEnv = oldGOOS, oldDir, oldCtl, oldSelf, oldEnv
	})
	return f, dir
}

// TestTimerUnitsGolden: both unit files, byte for byte; a binary path with a space, a quote, % and $ is
// escaped the way systemd reads it back.
func TestTimerUnitsGolden(t *testing.T) {
	tc := timerConfig{Binary: "/usr/local/bin/wavego", PATH: "/opt/tools/bin:/usr/bin:/bin",
		Environ: []string{"WAVEGO_HOME=/var/lib/wavego", "WAVEGO_CONFIG=/etc/wavego/config.toml"}}
	timerGolden(t, "tickets-service.golden", serviceUnit(tc))
	timerGolden(t, "tickets-timer.golden", timerUnitText())
	odd := serviceUnit(timerConfig{Binary: `/opt/my tools/50%/$x"/wavego`, PATH: "/a%b"})
	for _, want := range []string{`ExecStart="/opt/my tools/50%%/$$x\"/wavego" tickets poll`, `Environment="PATH=/a%%b"`} {
		if !strings.Contains(odd, want) {
			t.Errorf("no %s in\n%s", want, odd)
		}
	}
}

func TestTimerPath(t *testing.T) {
	if got := timerPath([]string{"/opt/a", "/usr/bin"}, "/usr/bin::/bin:/opt/a"); got != "/opt/a:/usr/bin:/bin" {
		t.Errorf("timerPath = %q", got)
	}
	if got := timerPath(nil, ""); got != systemPath {
		t.Errorf("timerPath of nothing = %q", got)
	}
}

// TestTimerInstallRemove: install writes both units in the unit folder and enables the timer; remove
// disables it and deletes them; a second remove has nothing to do.
func TestTimerInstallRemove(t *testing.T) {
	f, dir := fakeTimer(t)
	out, errOut, code := run(t, "tickets", "timer", "install")
	if code != 0 || errOut != "" || !strings.Contains(out, "installed "+timerService+" and "+timerUnit) {
		t.Fatalf("install: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	svc, err := os.ReadFile(filepath.Join(dir, timerService))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Nice=10\n", `Environment="PATH=/opt/tools/bin:/usr/bin:/bin"`,
		`Environment="WAVEGO_CONFIG=`, `ExecStart="/usr/local/bin/wavego" tickets poll`} {
		if !strings.Contains(string(svc), want) {
			t.Errorf("service unit has no %s:\n%s", want, svc)
		}
	}
	if tm, err := os.ReadFile(filepath.Join(dir, timerUnit)); err != nil || string(tm) != timerUnitText() {
		t.Errorf("timer unit: %v\n%s", err, tm)
	}
	want := "show --property=Version|daemon-reload|enable --now " + timerUnit
	if got := strings.Join(f.calls, "|"); got != want {
		t.Errorf("install calls %q, want %q", got, want)
	}

	f.calls = nil
	out, errOut, code = run(t, "tickets", "timer", "remove")
	if code != 0 || errOut != "" || !strings.Contains(out, "removed "+timerService+" and "+timerUnit) {
		t.Fatalf("remove: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	want = "show --property=Version|disable --now " + timerUnit + "|daemon-reload"
	if got := strings.Join(f.calls, "|"); got != want {
		t.Errorf("remove calls %q, want %q", got, want)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("left in the unit folder: %v", entries)
	}
	out, _, code = run(t, "tickets", "timer", "remove")
	if code != 0 || !strings.Contains(out, "not installed") {
		t.Errorf("second remove: code %d, %q", code, out)
	}
}

// TestTimerNoUserManager: without Linux, or without a user manager, every subcommand says so clearly,
// exits 1 and writes nothing.
func TestTimerNoUserManager(t *testing.T) {
	f, dir := fakeTimer(t)
	f.noManager = true
	for _, sub := range []string{"install", "remove", "status"} {
		out, errOut, code := run(t, "tickets", "timer", sub)
		if code != 1 || out != "" || !strings.Contains(errOut, "no systemd user manager answers") ||
			!strings.Contains(errOut, "nothing written") {
			t.Errorf("%s: code %d, stdout %q, stderr %q", sub, code, out, errOut)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the unit folder was made: %v", err)
	}
	f.noManager = false
	timerGOOS = "darwin"
	f.calls = nil
	_, errOut, code := run(t, "tickets", "timer", "install")
	if code != 1 || !strings.Contains(errOut, "needs Linux and systemd, and this is darwin") || len(f.calls) != 0 {
		t.Errorf("darwin: code %d, stderr %q, calls %v", code, errOut, f.calls)
	}
}

// installedTimer writes the two unit files as install would, and answers systemctl show with timer and
// service properties.
func installedTimer(t *testing.T, timerProps, serviceProps string) *fakeSystemctl {
	t.Helper()
	f, dir := fakeTimer(t)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{timerService, timerUnit} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f.out["show "+timerUnit+" --property=UnitFileState,ActiveState,LastTriggerUSec,NextElapseUSecRealtime"] = timerProps
	f.out["show "+timerService+" --property=ActiveState,Result,ExecMainStatus,ExecMainExitTimestamp"] = serviceProps
	return f
}

func TestTimerStatus(t *testing.T) {
	cases := []struct {
		name, timer, service string
		want                 []string
		summary              string
		failed               bool
	}{
		{"enabled", "UnitFileState=enabled\nActiveState=active\nLastTriggerUSec=Mon 2026-12-14 21:00:41 UTC\nNextElapseUSecRealtime=Mon 2026-12-14 22:00:00 UTC\n",
			"ActiveState=inactive\nResult=success\nExecMainStatus=0\nExecMainExitTimestamp=Mon 2026-12-14 21:00:52 UTC\n",
			[]string{timerUnit + ": enabled\n", "last run: Mon 2026-12-14 21:00:41 UTC\n", "outcome:  it ended well\n", "next run: Mon 2026-12-14 22:00:00 UTC\n"},
			"the timer is enabled and last ran Mon 2026-12-14 21:00:41 UTC; it ended well", false},
		{"failed", "UnitFileState=enabled\nActiveState=active\nLastTriggerUSec=Mon 2026-12-14 21:00:41 UTC\nNextElapseUSecRealtime=\n",
			"ActiveState=failed\nResult=exit-code\nExecMainStatus=3\nExecMainExitTimestamp=Mon 2026-12-14 21:00:52 UTC\n",
			[]string{"outcome:  it failed (exit-code, exit status 3; `journalctl --user -u wavego-tickets.service`"},
			"it failed (exit-code, exit status 3", true},
		{"disabled", "UnitFileState=disabled\nActiveState=inactive\nLastTriggerUSec=Sun 2026-12-13 08:01:00 UTC\nNextElapseUSecRealtime=\n",
			"ActiveState=inactive\nResult=success\nExecMainStatus=0\nExecMainExitTimestamp=Sun 2026-12-13 08:01:09 UTC\n",
			[]string{timerUnit + ": not enabled", "last run: Sun 2026-12-13 08:01:00 UTC\n"},
			"the timer is installed but not enabled", false},
		{"never ran", "UnitFileState=enabled\nActiveState=active\nLastTriggerUSec=n/a\nNextElapseUSecRealtime=Mon 2026-12-14 22:00:00 UTC\n",
			"ActiveState=inactive\nResult=success\nExecMainStatus=0\nExecMainExitTimestamp=n/a\n",
			[]string{timerUnit + ": enabled\n", "last run: never\n", "outcome:  it has not run yet\n"},
			"the timer is enabled and has not run yet", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			installedTimer(t, c.timer, c.service)
			out, errOut, code := run(t, "tickets", "timer", "status")
			if code != 0 || errOut != "" {
				t.Fatalf("code %d, stderr %q", code, errOut)
			}
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Errorf("no %q in\n%s", w, out)
				}
			}
			st := readTimerState()
			if !strings.Contains(st.summary(), c.summary) || st.failed() != c.failed {
				t.Errorf("summary %q, failed %v", st.summary(), st.failed())
			}
		})
	}
}

func TestTimerStatusNotInstalled(t *testing.T) {
	f, _ := fakeTimer(t)
	out, _, code := run(t, "tickets", "timer", "status")
	if code != 0 || !strings.Contains(out, "not installed") {
		t.Errorf("code %d, %q", code, out)
	}
	if len(f.calls) != 1 {
		t.Errorf("calls %v, want only the manager check", f.calls)
	}
	if s := readTimerState().summary(); !strings.Contains(s, "not installed (`wavego tickets timer install`)") {
		t.Errorf("summary %q", s)
	}
}

func TestTimerBareShowsHelp(t *testing.T) {
	out, _, code := run(t, "tickets", "timer")
	if code != 0 || !strings.Contains(out, "install") || !strings.Contains(out, "status") {
		t.Errorf("code %d, %q", code, out)
	}
}
