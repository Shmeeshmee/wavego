package cli

import (
	"errors"
	"strings"
	"testing"
)

// TestDoctorTicketsOff: without tickets.repos the line says tickets are off and the timer is not asked.
func TestDoctorTicketsOff(t *testing.T) {
	env, _ := okEnv(t)
	asked := false
	env.Timer = func() timerState { asked = true; return timerState{} }
	l := lineOf(t, doctor(env), "tickets")
	if l.Level != levelOK || l.Text != "no tickets.repos: tickets are off" || asked {
		t.Errorf("%+v, timer asked %v", l, asked)
	}
}

// TestDoctorTicketsOn: the repositories, the timer's state and the trusted logins; a failed last poll or a
// disabled timer is a warning.
func TestDoctorTicketsOn(t *testing.T) {
	cases := []struct {
		name  string
		st    timerState
		trust []string
		level string
		want  []string
	}{
		{"enabled", timerState{Installed: true, Enabled: true, Last: "Mon 2026-12-14 21:00:41 UTC", Result: "success"},
			[]string{"octo", "cat"}, levelOK,
			[]string{`issues labelled "wavego" in /src/app, /src/lib`, "the timer is enabled and last ran Mon 2026-12-14 21:00:41 UTC; it ended well",
				"the label counts from octo, cat (tickets.trusted)"}},
		{"not installed", timerState{}, nil, levelOK,
			[]string{"the timer is not installed (`wavego tickets timer install`)", "the login gh is signed in as"}},
		{"failed", timerState{Installed: true, Enabled: true, Last: "Mon", Result: "exit-code", Status: "1"}, nil, levelWarning,
			[]string{"it failed (exit-code, exit status 1"}},
		{"disabled", timerState{Installed: true}, nil, levelWarning, []string{"installed but not enabled"}},
		{"no manager", timerState{Unusable: "no systemd user manager answers (x)"}, nil, levelOK,
			[]string{"no systemd user manager answers (x), so no timer: poll with `wavego tickets poll`"}},
		{"unknown", timerState{Err: errors.New("boom")}, nil, levelWarning, []string{"the timer's state is unknown (boom)"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env, _ := okEnv(t)
			env.Cfg.Tickets.Repos = []string{"/src/app", "/src/lib"}
			env.Cfg.Tickets.Trusted = c.trust
			st := c.st
			env.Timer = func() timerState { return st }
			l := lineOf(t, doctor(env), "tickets")
			if l.Level != c.level {
				t.Errorf("level %s, want %s: %s", l.Level, c.level, l.Text)
			}
			for _, w := range c.want {
				if !strings.Contains(l.Text, w) {
					t.Errorf("no %q in %q", w, l.Text)
				}
			}
		})
	}
}
