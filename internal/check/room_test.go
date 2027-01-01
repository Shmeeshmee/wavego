package check

import (
	"errors"
	"strings"
	"testing"
)

// TestCapFitsTheRoom: a check's cap is the smaller of what was asked for and what is free less the reserve, never
// lowered below MinMem, and never raised.
func TestCapFitsTheRoom(t *testing.T) {
	const g = int64(1 << 30)
	free := func(n int64) func() (int64, bool) { return Room(func() (int64, error) { return n, nil }, 4*g) }
	for _, c := range []struct {
		name      string
		mem, want int64
		room      func() (int64, bool)
	}{
		{"enough free", 16 * g, 16 * g, free(40 * g)},
		{"less free than the cap", 16 * g, 6 * g, free(10 * g)},
		{"next to nothing free", 16 * g, MinMem, free(5 * g)},
		{"below the reserve", 16 * g, MinMem, free(1 * g)},
		{"a cap below the minimum stays", g, g, free(1 * g)},
		{"no cap stays no cap", 0, 0, free(1 * g)},
		{"memory not readable", 16 * g, 16 * g, Room(func() (int64, error) { return 0, errors.New("no") }, 4*g)},
		{"not asked", 16 * g, 16 * g, nil},
	} {
		if got := fitRoom(Options{Mem: c.mem, Room: c.room}); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// TestLoweredCapIsSaid: the scope gets the lowered cap, the log says so, a pass stays one line, and a kill at it does
// not advise a larger --mem, which would change nothing.
func TestLoweredCapIsSaid(t *testing.T) {
	inDir(t)
	calls := fakeScopes(t, true, "", "")
	room := func() (int64, bool) { return 3 << 30, true }
	_, out, d, log := runCheck(t, Options{Argv: []string{"true"}, Mem: 16 << 30, Room: room})
	if len(calls.limits) != 1 || calls.limits[0] != 3<<30 || d.MemCap != 3<<30 || !strings.Contains(log, "memory cap 3G instead of 16G") {
		t.Errorf("limits %v, event %+v, log %q", calls.limits, d, log)
	}
	if !strings.HasPrefix(out, "ok  ") || strings.Count(out, "\n") != 1 {
		t.Errorf("output %q", out)
	}
	fakeScopes(t, true, "", "oom-kill")
	_, out, _, _ = runCheck(t, Options{Argv: []string{"sh", "-c", "kill -9 $$"}, Mem: 16 << 30, Room: room})
	if !strings.Contains(out, "killed by the memory cap of 3G") || !strings.Contains(out, "lowered from 16G") || strings.Contains(out, "--mem") {
		t.Errorf("output %q", out)
	}
}
