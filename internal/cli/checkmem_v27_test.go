package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
)

// checkMem runs wavego check in a fresh package folder with WAVEGO_CHECK_MEM at env and the config file
// cfg, and returns the exit, stdout, the event and the log.
func checkMem(t *testing.T, env, cfg string, args ...string) (int, string, core.CheckFinishedData, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("WAVEGO_CONFIG", path)
	t.Setenv("WAVEGO_HOME", t.TempDir())
	pkg := t.TempDir()
	t.Setenv("WAVEGO_PKG_DIR", pkg)
	t.Setenv("WAVEGO_CHECK_MEM", env)
	var o, e bytes.Buffer
	code := Main("test", append([]string{"check", "--no-slot"}, args...), &o, &e)
	if e.String() != "" {
		t.Fatalf("stderr %q", e.String())
	}
	var d core.CheckFinishedData
	b, err := os.ReadFile(filepath.Join(pkg, "checks", "events.jsonl"))
	if err != nil {
		return code, o.String(), d, ""
	}
	var ev core.Event
	if err := json.Unmarshal(bytes.TrimSpace(b), &ev); err != nil || ev.Decode(&d) != nil {
		t.Fatalf("event %q: %v", b, err)
	}
	log, _ := os.ReadFile(d.Log)
	return code, o.String(), d, string(log)
}

// TestCheckMemFlagErrors: a --mem that does not read is a usage error and runs nothing; a WAVEGO_CHECK_MEM
// that does not read is a warning, and check.memory counts.
func TestCheckMemFlagErrors(t *testing.T) {
	code, out, _, log := checkMem(t, "", "", "--mem", "lots", "--", "sh", "-c", "echo ran")
	if code != core.ExitUsage || !strings.Contains(out, "FAIL wavego check: --mem \"lots\"") || log != "" {
		t.Errorf("bad flag: exit %d %q log %q", code, out, log)
	}
	code, out, d, _ := checkMem(t, "lots", "[check]\nmemory = \"off\"\n", "--", "true")
	if code != 0 || !strings.Contains(out, "WAVEGO_CHECK_MEM=\"lots\"") || !strings.Contains(out, "check.memory (off)") || d.MemCap != 0 {
		t.Errorf("bad variable: exit %d %q %+v", code, out, d)
	}
}

// TestCheckMemOrder: with a real user manager, the cap comes from --mem, then WAVEGO_CHECK_MEM, then
// check.memory, then 4G, and 0 or off runs the command outside any check scope.
func TestCheckMemOrder(t *testing.T) {
	if err := exec.Command("systemd-run", "--user", "--scope", "--quiet", "true").Run(); err != nil {
		t.Skip("no systemd user manager here (systemd-run --user --scope --quiet true fails): " + err.Error())
	}
	if cg, _ := os.ReadFile("/proc/self/cgroup"); strings.Contains(string(cg), "/wavego-check-") {
		t.Skip("already inside a wavego check scope, so every command here reads as scoped")
	}
	script := []string{"--", "sh", "-c", "cat /proc/self/cgroup"}
	for _, c := range []struct {
		name, env, cfg string
		flag           []string
		want           int64
	}{
		{"flag", "2G", "[check]\nmemory = \"3G\"\n", []string{"--mem", "1G"}, 1 << 30},
		{"variable", "2G", "[check]\nmemory = \"3G\"\n", nil, 2 << 30},
		{"config", "", "[check]\nmemory = \"3G\"\n", nil, 3 << 30},
		{"default", "", "", nil, config.DefaultCheckMemory},
		{"flag 0", "2G", "", []string{"--mem", "0"}, 0},
		{"flag off", "", "", []string{"--mem", "off"}, 0},
		{"variable off", "off", "[check]\nmemory = \"3G\"\n", nil, 0},
		{"config 0", "", "[check]\nmemory = \"0\"\n", nil, 0},
	} {
		code, out, d, log := checkMem(t, c.env, c.cfg, append(c.flag, script...)...)
		if code != 0 || d.MemCap != c.want {
			t.Errorf("%s: exit %d %q cap %d, want %d", c.name, code, out, d.MemCap, c.want)
		}
		if scoped := strings.Contains(log, "/wavego-check-"); scoped != (c.want > 0) {
			t.Errorf("%s: in a check scope %v: %q", c.name, scoped, log)
		}
	}
}

// TestDoctorCheckMemory: the doctor says whether checks get a memory cap here, and the limit.
func TestDoctorCheckMemory(t *testing.T) {
	t.Setenv("WAVEGO_CHECK_MEM", "")
	env, _ := okEnv(t)
	l := lineOf(t, doctor(env), "check mem")
	if l.Level != levelOK || !strings.Contains(l.Text, "memory cap of 4G (check.memory") {
		t.Errorf("default: %+v", l)
	}
	env.Scopes = func() (bool, string) { return false, "no user manager" }
	l = lineOf(t, doctor(env), "check mem")
	if l.Level != levelWarning || !strings.Contains(l.Text, "without their memory cap of 4G") || !strings.Contains(l.Text, "no user manager") {
		t.Errorf("no scopes: %+v", l)
	}
	env.Cfg.Check.Memory = 0
	l = lineOf(t, doctor(env), "check mem")
	if l.Level != levelOK || !strings.Contains(l.Text, "without a memory cap (check.memory = off)") {
		t.Errorf("off: %+v", l)
	}
	t.Setenv("WAVEGO_CHECK_MEM", "6G")
	env.Scopes = func() (bool, string) { return true, "" }
	l = lineOf(t, doctor(env), "check mem")
	if !strings.Contains(l.Text, "memory cap of 6G ($WAVEGO_CHECK_MEM") {
		t.Errorf("variable: %+v", l)
	}
}
