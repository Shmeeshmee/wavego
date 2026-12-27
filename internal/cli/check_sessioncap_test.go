package cli

import (
	"strings"
	"testing"
)

// The tests of this package may run inside a limited memory group; what `wavego check` prints must not depend
// on it.
func init() { sessionCap = func() int64 { return 0 } }

// TestCheckSaysTheSessionCap: in a group with a limit, a check without a cap by the flag, the variable or the
// setting prints which cap holds before its status line.
func TestCheckSaysTheSessionCap(t *testing.T) {
	old := sessionCap
	t.Cleanup(func() { sessionCap = old })
	const line = "wavego check: no memory cap of its own, so the session's cap of 8G holds and would end the session; " +
		"give the command a larger cap of its own with --mem 12G\n"
	for _, c := range []struct {
		name, env, cfg string
		flag           []string
	}{
		{"flag off", "2G", "", []string{"--mem", "off"}},
		{"flag 0", "2G", "", []string{"--mem", "0"}},
		{"variable", "off", "[check]\nmemory = \"3G\"\n", nil},
		{"setting", "", "[check]\nmemory = \"off\"\n", nil},
	} {
		for _, limit := range []int64{8 << 30, 0} {
			sessionCap = func() int64 { return limit }
			code, out, d, log := checkMem(t, c.env, c.cfg, append(c.flag, "--name", "t", "--", "sh", "-c", "echo ran")...)
			rest, said := strings.CutPrefix(out, line)
			if code != 0 || said != (limit > 0) || !strings.HasPrefix(rest, "ok  t  (") || log != "ran\n" || d.MemCap != 0 {
				t.Errorf("%s, limit %d: exit %d %q log %q cap %d", c.name, limit, code, out, log, d.MemCap)
			}
		}
	}
}

// TestCheckHelpOnOff: the help of --mem says that off does not lift a session's cap.
func TestCheckHelpOnOff(t *testing.T) {
	out, _, code := run(t, "check", "--help")
	if code != 0 || !strings.Contains(out, "off does not lift a session's cap") {
		t.Errorf("exit %d %q", code, out)
	}
}
