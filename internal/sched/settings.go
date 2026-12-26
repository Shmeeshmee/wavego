package sched

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
)

// Live settings (v1.5 SPEC §7): before each admission and each memory sample the supervisor looks at the
// config file's modification time; when it changed, the file is loaded and the tuning values are applied to
// what starts next. Sessions already running keep what they started with.

// fileStamp is what tells that the config file changed: its modification time and size, or its absence.
type fileStamp struct {
	exists bool
	mod    time.Time
	size   int64
}

func stampOf(path string) fileStamp {
	fi, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{exists: true, mod: fi.ModTime(), size: fi.Size()}
}

// memorySetter is the queue that takes new [memory] settings (queue.Queue.SetMemory, v1.5 INTERFACES §7).
type memorySetter interface {
	SetMemory(config.Memory)
}

// watchSettings records the config file as it is when the run's loop starts; only a later change reloads it.
func (r *runner) watchSettings() {
	r.setMu.Lock()
	defer r.setMu.Unlock()
	r.cfgPath = config.Path()
	if r.cfgPath != "" {
		r.cfgStamp = stampOf(r.cfgPath)
	}
}

// reloadSettings loads the config file again when it changed since the last look and applies what changed.
// A file that does not load is ignored with one warning; the old values stay.
func (r *runner) reloadSettings() {
	r.setMu.Lock()
	defer r.setMu.Unlock()
	if r.cfgPath == "" {
		return
	}
	st := stampOf(r.cfgPath)
	if st == r.cfgStamp {
		return
	}
	r.cfgStamp = st
	c, err := config.LoadFile(r.cfgPath)
	if err != nil {
		r.warn(0, "", fmt.Sprintf("the config file %s changed but does not load (%v); the settings this run uses stay as they were",
			r.cfgPath, err))
		return
	}
	keys := r.applySettings(c)
	if len(keys) == 0 {
		return
	}
	r.emitData(core.EvSettingsChanged, 0, "", core.SettingsChangedData{Keys: keys})
	r.say("settings changed: %s; they apply to the sessions that start from now on", strings.Join(keys, ", "))
	if contains(keys, "run.budget") {
		r.checkBudget()
	}
}

// applySettings takes the live values of c and returns the keys whose value this run now uses changed,
// sorted. A run.max given with --max, a budget given with --budget or by the plan, and timeouts given by a
// flag or by the plan are not replaced by the file.
func (r *runner) applySettings(c config.Config) []string {
	r.cfgMu.Lock()
	var keys []string
	old, now := r.d.Cfg.Memory, c.Memory
	for _, k := range []struct {
		key     string
		changed bool
	}{
		{"memory.reserve", old.Reserve != now.Reserve},
		{"memory.default_estimate", old.DefaultEstimate != now.DefaultEstimate},
		{"memory.max_sessions", old.MaxSessions != now.MaxSessions},
		{"memory.cap", old.Cap != now.Cap},
		{"memory.floor", old.Floor != now.Floor},
		{"memory.require_cap", old.RequireCap != now.RequireCap},
		{"memory.bare_estimate", old.BareEstimate != now.BareEstimate},
	} {
		if k.changed {
			keys = append(keys, k.key)
		}
	}
	memChanged := len(keys) > 0
	r.d.Cfg.Memory = now

	// The mode applies to the sessions that start from now on. containers.wait and containers.start are the
	// check's, which reads the file at each call.
	box := c.Containers
	for _, k := range []struct {
		key     string
		changed bool
	}{
		{"containers.mode", r.d.Cfg.Containers.Mode != box.Mode},
		{"containers.max", r.d.Cfg.Containers.Max != box.Max},
		{"containers.idle", r.d.Cfg.Containers.Idle != box.Idle},
	} {
		if k.changed {
			keys = append(keys, k.key)
		}
	}
	r.d.Cfg.Containers = box

	run := &r.d.Cfg.Run
	if run.Max != c.Run.Max {
		run.Max = c.Run.Max
		if !r.maxGiven {
			m := c.Run.Max
			if m <= 0 {
				m = 3
			}
			if m != r.max {
				r.max = m
				r.wakeSlots()
			}
			keys = append(keys, "run.max")
		}
	}
	if run.Timeout != c.Run.Timeout {
		run.Timeout = c.Run.Timeout
		if r.o.Timeout == 0 && r.plan.Timeout == 0 {
			keys = append(keys, "run.timeout")
		}
	}
	run.IdleTimeout, run.IdleToolLimit = c.Run.IdleTimeout, c.Run.IdleToolLimit // the v2.1 aliases, read into StallTimeout
	if run.StallTimeout != c.Run.StallTimeout {
		run.StallTimeout = c.Run.StallTimeout
		if r.o.IdleTimeout == 0 && r.plan.IdleTimeout == 0 {
			keys = append(keys, "run.stall_timeout")
		}
	}
	if run.Budget != c.Run.Budget {
		run.Budget = c.Run.Budget
		if !r.budgetGiven && r.plan.Budget <= 0 {
			r.budget = max(c.Run.Budget, 0)
			keys = append(keys, "run.budget")
		}
	}
	r.cfgMu.Unlock()

	if memChanged {
		if q, ok := r.d.Queue.(memorySetter); ok {
			q.SetMemory(now)
		}
	}
	if q, ok := queue.ContainersOf(r.d.Queue); ok {
		q.SetContainers(box.Max, box.Idle)
	}
	sort.Strings(keys)
	return keys
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// mem returns the [memory] settings this run uses now.
func (r *runner) mem() config.Memory {
	r.cfgMu.Lock()
	defer r.cfgMu.Unlock()
	return r.d.Cfg.Memory
}

// runMax returns how many sessions of this run may run at once now.
func (r *runner) runMax() int {
	r.cfgMu.Lock()
	defer r.cfgMu.Unlock()
	return r.max
}

// runBudget returns the dollars this run may spend now; 0: no cap.
func (r *runner) runBudget() float64 {
	r.cfgMu.Lock()
	defer r.cfgMu.Unlock()
	return r.budget
}

// cfgTimeouts returns the config file's timeouts as last loaded.
func (r *runner) cfgTimeouts() (timeout, idle time.Duration) {
	r.cfgMu.Lock()
	defer r.cfgMu.Unlock()
	return r.d.Cfg.Run.Timeout, r.d.Cfg.Run.StallTimeout
}

// takeSlot waits until fewer sessions of this run than its max (which a reload may change) hold a slot, and
// takes one. false: the run drains.
func (r *runner) takeSlot() bool {
	for {
		r.cfgMu.Lock()
		if r.slots < r.max {
			r.slots++
			r.cfgMu.Unlock()
			return true
		}
		wake := r.slotWake
		r.cfgMu.Unlock()
		select {
		case <-wake:
		case <-r.drainCh:
			return false
		}
	}
}

// freeSlot gives back a slot takeSlot took.
func (r *runner) freeSlot() {
	r.cfgMu.Lock()
	defer r.cfgMu.Unlock()
	r.slots--
	r.wakeSlots()
}

// wakeSlots wakes every takeSlot that waits; under cfgMu.
func (r *runner) wakeSlots() {
	if r.slotWake != nil {
		close(r.slotWake)
	}
	r.slotWake = make(chan struct{})
}
