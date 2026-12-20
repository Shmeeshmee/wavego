package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// The units the timer is made of (v2.8 SPEC §7).
const (
	timerService = "wavego-tickets.service"
	timerUnit    = "wavego-tickets.timer"
)

// timerCall bounds one systemctl call.
const timerCall = 30 * time.Second

// What the timer reaches of the machine; tests replace every one.
var (
	// timerGOOS is the operating system: the timer needs Linux.
	timerGOOS = runtime.GOOS
	// timerUnitDir is the folder of the user's systemd units: $XDG_CONFIG_HOME/systemd/user.
	timerUnitDir = func() (string, error) {
		d, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(d, "systemd", "user"), nil
	}
	// timerSystemctl runs `systemctl --user args...` and returns its standard output; err when it did not
	// run or exited non-zero, with what it printed.
	timerSystemctl = func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), timerCall)
		defer cancel()
		var out, errOut strings.Builder
		c := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...)
		c.Stdout, c.Stderr = &out, &errOut
		if err := c.Run(); err != nil {
			if strings.TrimSpace(errOut.String()) == "" {
				return out.String(), err
			}
			return out.String(), fmt.Errorf("%v: %s", err, firstLine(errOut.String(), err))
		}
		return out.String(), nil
	}
	// timerSelf is the absolute path of the running binary, symbolic links resolved.
	timerSelf = func() (string, error) {
		self, err := os.Executable()
		if err != nil {
			return "", err
		}
		if real, err := filepath.EvalSymlinks(self); err == nil {
			return real, nil
		}
		return filepath.Abs(self)
	}
	// timerEnv reads an environment variable at install time.
	timerEnv = os.Getenv
)

// newTicketsTimerCmd is `wavego tickets timer install|remove|status`.
func newTicketsTimerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "timer",
		Short: "Install or remove the timer that polls the tickets",
		Long: "timer installs, removes or shows the systemd user timer " + timerUnit + " that runs\n" +
			"`wavego tickets poll` every hour (with up to two minutes of random delay, and once after a\n" +
			"missed hour). It needs Linux and a systemd user manager; without them it says so and writes nothing.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "install",
			Short: "Write and enable the hourly timer",
			Args:  usageArgs(0, 0),
			RunE:  func(cmd *cobra.Command, _ []string) error { return timerInstall(cmd.OutOrStdout()) },
		},
		&cobra.Command{
			Use:   "remove",
			Short: "Stop, disable and delete the timer",
			Args:  usageArgs(0, 0),
			RunE:  func(cmd *cobra.Command, _ []string) error { return timerRemove(cmd.OutOrStdout()) },
		},
		&cobra.Command{
			Use:   "status",
			Short: "Say whether the timer is enabled, when it last ran and how that ended",
			Args:  usageArgs(0, 0),
			RunE:  func(cmd *cobra.Command, _ []string) error { return timerStatusCmd(cmd.OutOrStdout()) },
		},
	)
	return cmd
}

// timerUsable says why the timer cannot be used on this machine, or "" when it can.
func timerUsable() string {
	if timerGOOS != "linux" {
		return fmt.Sprintf("the timer needs Linux and systemd, and this is %s", timerGOOS)
	}
	if _, err := timerSystemctl("show", "--property=Version"); err != nil {
		return fmt.Sprintf("no systemd user manager answers (systemctl --user: %v)", err)
	}
	return ""
}

// errNoTimer is what install, remove and status return where the timer cannot be used: nothing is written.
func errNoTimer(why string) error {
	return &core.ExitError{Code: 1, Err: fmt.Errorf("tickets timer: %s; nothing written. "+
		"Run `wavego tickets poll` from a scheduler of your own instead", why)}
}

// timerConfig is what the service unit is made from.
type timerConfig struct {
	Binary  string   // the absolute path of the wavego binary
	PATH    string   // the PATH the poll runs with
	Environ []string // NAME=value lines besides PATH
}

// newTimerConfig reads the binary, run.path and the environment at install time.
func newTimerConfig() (timerConfig, error) {
	self, err := timerSelf()
	if err != nil {
		return timerConfig{}, fmt.Errorf("tickets timer: cannot find the wavego binary: %w", err)
	}
	cfg, err := config.Load()
	if err != nil {
		return timerConfig{}, core.UsageErr(err)
	}
	tc := timerConfig{Binary: self, PATH: timerPath(cfg.Run.Path, timerEnv("PATH"))}
	for _, name := range []string{"WAVEGO_HOME", "WAVEGO_CONFIG"} {
		if v := timerEnv(name); v != "" {
			tc.Environ = append(tc.Environ, name+"="+v)
		}
	}
	return tc, nil
}

// timerPath is run.path in front of the current PATH, each folder once; with neither, systemPath.
func timerPath(runPath []string, current string) string {
	seen := map[string]bool{}
	var dirs []string
	for _, d := range append(append([]string{}, runPath...), filepath.SplitList(current)...) {
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		dirs = append(dirs, d)
	}
	if len(dirs) == 0 {
		return systemPath
	}
	return strings.Join(dirs, string(filepath.ListSeparator))
}

// unitQuote writes s as one double-quoted word of a unit file: backslash and quote escaped, % doubled
// (a specifier otherwise) and, with dollar set, $ doubled (ExecStart expands variables).
func unitQuote(s string, dollar bool) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%")
	s = r.Replace(s)
	if dollar {
		s = strings.ReplaceAll(s, "$", "$$")
	}
	return `"` + s + `"`
}

// serviceUnit is wavego-tickets.service: one poll, niced, with the PATH and environment of the install.
// KillMode=process stops only the poll when the service stops, never a run it started (v2.13 SPEC D2: a
// second line of defence behind the supervisor's unit of its own).
func serviceUnit(tc timerConfig) string {
	var b strings.Builder
	b.WriteString("# Written by `wavego tickets timer install`; `wavego tickets timer remove` deletes it.\n")
	b.WriteString("[Unit]\nDescription=wavego: poll the GitHub issues labelled for wavego\n\n")
	b.WriteString("[Service]\nType=oneshot\nNice=10\n" + killModeLine + "\n")
	fmt.Fprintf(&b, "Environment=%s\n", unitQuote("PATH="+tc.PATH, false))
	for _, kv := range tc.Environ {
		fmt.Fprintf(&b, "Environment=%s\n", unitQuote(kv, false))
	}
	fmt.Fprintf(&b, "ExecStart=%s tickets poll\n", unitQuote(tc.Binary, true))
	return b.String()
}

// killModeLine is the line of wavego-tickets.service doctor looks for.
const killModeLine = "KillMode=process"

// lacksKillMode says whether the service file at path has no KillMode=process line; a file that cannot be
// read does not count.
func lacksKillMode(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) == killModeLine {
			return false
		}
	}
	return true
}

// timerUnitText is wavego-tickets.timer: hourly, caught up after a missed hour, up to two minutes late.
func timerUnitText() string {
	return "# Written by `wavego tickets timer install`; `wavego tickets timer remove` deletes it.\n" +
		"[Unit]\nDescription=wavego: poll the tickets every hour\n\n" +
		"[Timer]\nOnCalendar=hourly\nPersistent=true\nRandomizedDelaySec=120\nUnit=" + timerService + "\n\n" +
		"[Install]\nWantedBy=timers.target\n"
}

// timerInstall writes both units, reloads the manager and enables and starts the timer.
func timerInstall(w io.Writer) error {
	if why := timerUsable(); why != "" {
		return errNoTimer(why)
	}
	tc, err := newTimerConfig()
	if err != nil {
		return err
	}
	dir, err := timerUnitDir()
	if err != nil {
		return fmt.Errorf("tickets timer: no folder for user units: %w", err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("tickets timer: %w", err)
	}
	files := []struct{ name, text string }{{timerService, serviceUnit(tc)}, {timerUnit, timerUnitText()}}
	for _, f := range files {
		if err := writeFileAtomic(filepath.Join(dir, f.name), f.text); err != nil {
			return fmt.Errorf("tickets timer: %w", err)
		}
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--now", timerUnit}} {
		if _, err := timerSystemctl(args...); err != nil {
			return fmt.Errorf("tickets timer: systemctl --user %s: %w (the units are in %s; `wavego tickets timer remove` deletes them)",
				strings.Join(args, " "), err, dir)
		}
	}
	fmt.Fprintf(w, "installed %s and %s in %s\n", timerService, timerUnit, dir)
	fmt.Fprintf(w, "every hour it runs %s tickets poll (Nice=10); `wavego tickets timer status` shows how it went\n", tc.Binary)
	return nil
}

// writeFileAtomic writes text to path through a temporary file in the same folder.
func writeFileAtomic(path, text string) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// timerFiles returns the unit folder and which of the two unit files are in it.
func timerFiles() (dir string, present []string, err error) {
	dir, err = timerUnitDir()
	if err != nil {
		return "", nil, fmt.Errorf("tickets timer: no folder for user units: %w", err)
	}
	for _, name := range []string{timerService, timerUnit} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			present = append(present, name)
		}
	}
	return dir, present, nil
}

// timerRemove stops and disables the timer, deletes both units and reloads the manager.
func timerRemove(w io.Writer) error {
	if why := timerUsable(); why != "" {
		return errNoTimer(why)
	}
	dir, present, err := timerFiles()
	if err != nil {
		return err
	}
	if len(present) == 0 {
		fmt.Fprintf(w, "the timer is not installed (no %s in %s); nothing to remove\n", timerUnit, dir)
		return nil
	}
	// A timer already disabled, or never loaded, fails to disable; the files go all the same.
	_, disableErr := timerSystemctl("disable", "--now", timerUnit)
	for _, name := range present {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("tickets timer: %w", err)
		}
	}
	if _, err := timerSystemctl("daemon-reload"); err != nil {
		return fmt.Errorf("tickets timer: systemctl --user daemon-reload: %w", err)
	}
	fmt.Fprintf(w, "removed %s from %s\n", strings.Join(present, " and "), dir)
	if disableErr != nil {
		fmt.Fprintf(w, "note: systemctl --user disable --now %s: %v\n", timerUnit, disableErr)
	}
	return nil
}

// timerState is what systemd says of the timer.
type timerState struct {
	Unusable  string // why the timer cannot be used here; "": it can
	Installed bool   // the unit files are in the unit folder
	Enabled   bool   // the timer is enabled
	Active    bool   // the timer is waiting for its next hour
	Running   bool   // a poll runs now
	Last      string // when the poll last started; "": never
	Next      string // when it runs next; "": not scheduled
	Result    string // how the last poll ended: success, exit-code, ...; "": never ran
	Status    string // its exit status when it did not succeed
	Err       error  // systemctl could not be asked
	// NoKillMode: the installed service has no KillMode=process line (written before v2.13).
	NoKillMode bool
}

// systemdTime is a timestamp property of systemctl show; "" for none (empty, n/a or 0).
func systemdTime(v string) string {
	switch v = strings.TrimSpace(v); v {
	case "", "n/a", "0":
		return ""
	}
	return v
}

// showProps runs `systemctl --user show unit --property=...` and returns the properties.
func showProps(unit string, props ...string) (map[string]string, error) {
	out, err := timerSystemctl("show", unit, "--property="+strings.Join(props, ","))
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			m[k] = v
		}
	}
	return m, nil
}

// readTimerState asks systemd about the timer and its service; it writes nothing.
func readTimerState() timerState {
	if why := timerUsable(); why != "" {
		return timerState{Unusable: why}
	}
	dir, present, err := timerFiles()
	if err != nil {
		return timerState{Err: err}
	}
	st := timerState{Installed: len(present) > 0}
	for _, name := range present {
		if name == timerService {
			st.NoKillMode = lacksKillMode(filepath.Join(dir, name))
		}
	}
	if !st.Installed {
		return st
	}
	tm, err := showProps(timerUnit, "UnitFileState", "ActiveState", "LastTriggerUSec", "NextElapseUSecRealtime")
	if err != nil {
		st.Err = err
		return st
	}
	sv, err := showProps(timerService, "ActiveState", "Result", "ExecMainStatus", "ExecMainExitTimestamp")
	if err != nil {
		st.Err = err
		return st
	}
	st.Enabled = tm["UnitFileState"] == "enabled"
	st.Active = tm["ActiveState"] == "active"
	st.Last = systemdTime(tm["LastTriggerUSec"])
	st.Next = systemdTime(tm["NextElapseUSecRealtime"])
	st.Running = sv["ActiveState"] == "activating" || sv["ActiveState"] == "active"
	if st.Last != "" || systemdTime(sv["ExecMainExitTimestamp"]) != "" {
		st.Result = sv["Result"]
		if st.Result != "success" {
			st.Status = sv["ExecMainStatus"]
		}
	}
	return st
}

// outcome says how the last poll ended, or that none ran.
func (s timerState) outcome() string {
	switch {
	case s.Running:
		return "a poll runs now"
	case s.Result == "":
		return "it has not run yet"
	case s.Result == "success":
		return "it ended well"
	case s.Status != "" && s.Status != "0":
		return fmt.Sprintf("it failed (%s, exit status %s; `journalctl --user -u %s` has its output)", s.Result, s.Status, timerService)
	}
	return fmt.Sprintf("it failed (%s; `journalctl --user -u %s` has its output)", s.Result, timerService)
}

// failed says whether the last poll did not end well.
func (s timerState) failed() bool {
	return !s.Running && s.Result != "" && s.Result != "success"
}

// summary is the timer's state on one line, for doctor.
func (s timerState) summary() string {
	switch {
	case s.Unusable != "":
		return s.Unusable + ", so no timer: poll with `wavego tickets poll`"
	case s.Err != nil:
		return fmt.Sprintf("the timer's state is unknown (%v)", s.Err)
	case !s.Installed:
		return "the timer is not installed (`wavego tickets timer install`)"
	case !s.Enabled:
		return "the timer is installed but not enabled (`wavego tickets timer install` enables it)"
	}
	last := "has not run yet"
	if s.Last != "" {
		last = "last ran " + s.Last + "; " + s.outcome()
	} else if s.Running {
		last = s.outcome()
	}
	return "the timer is enabled and " + last
}

// timerStatusCmd prints whether the timer is enabled, when it last ran and how that ended.
func timerStatusCmd(w io.Writer) error {
	st := readTimerState()
	if st.Unusable != "" {
		return errNoTimer(st.Unusable)
	}
	if st.Err != nil {
		return fmt.Errorf("tickets timer: %w", st.Err)
	}
	if !st.Installed {
		fmt.Fprintln(w, "not installed: `wavego tickets timer install` installs the hourly timer")
		return nil
	}
	enabled := "not enabled (`wavego tickets timer install` enables it)"
	if st.Enabled {
		enabled = "enabled"
		if !st.Active {
			enabled += ", but not active"
		}
	}
	fmt.Fprintf(w, "%s: %s\n", timerUnit, enabled)
	if st.Last == "" {
		fmt.Fprintln(w, "last run: never")
	} else {
		fmt.Fprintf(w, "last run: %s\n", st.Last)
	}
	fmt.Fprintf(w, "outcome:  %s\n", st.outcome())
	if st.Next != "" {
		fmt.Fprintf(w, "next run: %s\n", st.Next)
	}
	return nil
}
