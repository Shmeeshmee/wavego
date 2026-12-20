package questions

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// supervised reports whether a live supervisor runs the run: its status is waiting, running or draining, and
// the process of its last run.started still runs (as sched decides it; this package does not import sched,
// which the supervisor side of answers lives in).
func supervised(run core.Run, st core.RunState) bool {
	switch st.Status {
	case core.RunWaiting, core.RunRunning, core.RunDraining:
	default:
		return false
	}
	events, err := run.Events()
	if err != nil {
		return false
	}
	pid, at, ok := 0, time.Time{}, false
	for _, e := range events {
		if e.Type == core.EvRunStarted {
			var d core.RunStartedData
			if e.Decode(&d) == nil {
				pid, at, ok = d.PID, e.Time, true
			}
		}
	}
	return ok && alive(pid, at)
}

// alive reports whether process pid runs and started no later than at (plus a little slack), so a reused pid
// does not count; tests replace it.
var alive = func(pid int, at time.Time) bool {
	start, ok := procStarted(pid)
	return ok && !start.After(at.Add(2*time.Second))
}

// procStarted returns when process pid started, from /proc; false when it is gone or /proc is unreadable.
func procStarted(pid int) (time.Time, bool) {
	if pid <= 0 {
		return time.Time{}, false
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return time.Time{}, false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return time.Time{}, false
	}
	f := strings.Fields(s[i+1:])
	if len(f) < 20 || f[0] == "Z" { // f[0] is field 3, the state; the start time is field 22
		return time.Time{}, false
	}
	ticks, err := strconv.ParseInt(f[19], 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	st, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, false
	}
	for _, line := range strings.Split(string(st), "\n") {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return time.Time{}, false
			}
			return time.Unix(n, 0).Add(time.Duration(ticks) * time.Second / 100), true
		}
	}
	return time.Time{}, false
}
