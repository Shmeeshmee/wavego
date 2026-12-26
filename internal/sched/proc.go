package sched

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// clockTicks is USER_HZ, the unit of /proc/<pid>/stat's start time; 100 on Linux.
const clockTicks = 100

// ProcStarted returns when process pid started, from /proc; false when it is gone or /proc is unreadable.
func ProcStarted(pid int) (time.Time, bool) {
	ticks, ok := procTicks(pid)
	if !ok {
		return time.Time{}, false
	}
	boot, ok := bootTime()
	if !ok {
		return time.Time{}, false
	}
	return boot.Add(time.Duration(ticks) * time.Second / clockTicks), true
}

// procTicks returns when process pid started in clock ticks after boot, as the queue compares owners.
func procTicks(pid int) (int64, bool) {
	if pid <= 0 {
		return 0, false
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, false
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return 0, false
	}
	f := strings.Fields(s[i+1:])
	// f[0] is field 3 (state); the start time is field 22.
	if len(f) < 20 || f[0] == "Z" {
		return 0, false
	}
	ticks, err := strconv.ParseInt(f[19], 10, 64)
	return ticks, err == nil
}

func bootTime() (time.Time, bool) {
	b, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil {
				return time.Time{}, false
			}
			return time.Unix(n, 0), true
		}
	}
	return time.Time{}, false
}

// Alive reports whether process pid runs and started no later than at (plus a little slack): a process that
// started after at has reused the pid and is not the one that wrote the event.
func Alive(pid int, at time.Time) bool {
	start, ok := ProcStarted(pid)
	if !ok {
		return false
	}
	return !start.After(at.Add(2 * time.Second))
}

// newUUID returns a random version 4 UUID, the form the claude command wants for --session-id.
func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// newSpan returns 16 hex digits.
func newSpan() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
