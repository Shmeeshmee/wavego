package cli

import (
	"maps"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestParseMemCaps(t *testing.T) {
	got, err := parseMemCaps([]string{"2.1=16G", " 2.2 = 12G"})
	if err != nil || !maps.Equal(got, map[core.PackageID]int64{"2.1": 16 << 30, "2.2": 12 << 30}) {
		t.Errorf("%v %v", got, err)
	}
	for _, bad := range [][]string{{"16G"}, {"=16G"}, {"2.1=lots"}, {"2.1=16G", "2.1=12G"}} {
		if _, err := parseMemCaps(bad); err == nil || !strings.Contains(err.Error(), "--mem") {
			t.Errorf("%v: %v", bad, err)
		}
	}
}

// TestCheckCapFollowsFreeMemory: wavego check lowers its cap to what is free less memory.reserve, for --mem too.
func TestCheckCapFollowsFreeMemory(t *testing.T) {
	old := checkAvailable
	t.Cleanup(func() { checkAvailable = old })
	checkAvailable = func() (int64, error) { return 9 << 30, nil }
	const cfg = "[memory]\nreserve = \"4G\"\n[check]\nmemory = \"16G\"\n"
	for _, flag := range [][]string{nil, {"--mem", "12G"}} {
		code, _, _, log := checkMem(t, "", cfg, append(flag, "--", "true")...)
		if code != 0 || !strings.Contains(log, "memory cap 5G instead of") {
			t.Errorf("%v: exit %d, log %q", flag, code, log)
		}
	}
}

// TestDoctorCapKills: the doctor says whether a kill at the cap ends the process or the session.
func TestDoctorCapKills(t *testing.T) {
	env, _ := okEnv(t)
	env.Cfg.Memory.Cap = true
	for _, c := range []struct {
		version int
		level   string
		want    string
	}{
		{253, levelOK, "dies alone and the session goes on (systemd 253)"},
		{252, levelWarning, "ends the whole session; from systemd 253 on it dies alone"},
		{0, levelWarning, "cannot be read"},
	} {
		env.Systemd = func() int { return c.version }
		if l := lineOf(t, doctor(env), "cap kills"); l.Level != c.level || !strings.Contains(l.Text, c.want) {
			t.Errorf("systemd %d: %+v", c.version, l)
		}
	}
}
