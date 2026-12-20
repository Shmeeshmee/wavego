package sched

import (
	"fmt"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// RateLimitNote is the prompt that resumes a session that stopped at a rate limit (v1.2 SPEC §3).
const RateLimitNote = "The session stopped at a rate limit. Continue where you left off."

// The back-off of a rate limit whose reset time is unknown, when the config has none.
const (
	defaultBackoff    = 15 * time.Minute
	defaultBackoffMax = time.Hour
)

// limits is what a runner knows of rate limits: how often each package hit one, the end of the pause it
// set, and the next back-off.
type limits struct {
	hits    map[core.PackageID]int
	until   time.Time
	backoff time.Duration
}

// rateLimited counts a rate limit of pkg in batch n and returns how often it hit one in this run: the
// supervisor's own count, or the run's events' when those say more (a resumed run).
func (r *runner) rateLimited(n int, pkg core.PackageID) int {
	r.mu.Lock()
	if r.lim.hits == nil {
		r.lim.hits = map[core.PackageID]int{}
	}
	r.lim.hits[pkg]++
	k := r.lim.hits[pkg]
	r.mu.Unlock()
	if core.IntegrationBatch(pkg) == 0 {
		st := r.state()
		if p := pkgIn(&st, n, pkg); p != nil && p.RateLimited > k {
			k = p.RateLimited
		}
	}
	return k
}

// pause pauses the machine's queue after a session of pkg stopped at a rate limit: until resetsAt, or for
// the back-off when it is unknown. The back-off doubles on each repeat up to its maximum; limits that arrive
// while a pause is on join it. It returns the end of the pause.
func (r *runner) pause(n int, pkg core.PackageID, resetsAt time.Time) time.Time {
	now := r.d.Clock.Now()
	r.mu.Lock()
	until, reason := resetsAt, ""
	if until.IsZero() {
		if now.Before(r.lim.until) {
			until = r.lim.until
		} else {
			b := r.nextBackoff()
			until = now.Add(b)
			reason = fmt.Sprintf("rate limit hit by %s; its reset time is unknown, paused for %s", pkg, b)
		}
	} else {
		reason = fmt.Sprintf("rate limit hit by %s; it resets at %s", pkg, until.UTC().Format(time.RFC3339))
	}
	extend := until.After(r.lim.until)
	if extend {
		r.lim.until = until
	}
	end := r.lim.until
	r.mu.Unlock()
	if !extend {
		return end
	}
	if reason == "" {
		reason = fmt.Sprintf("rate limit hit by %s", pkg)
	}
	if err := r.d.Queue.Pause(until, reason); err != nil {
		r.warn(n, pkg, fmt.Sprintf("pausing the queue failed: %v; this run waits for the limit by itself", err))
	}
	r.emitData(core.EvQueuePaused, n, pkg, core.QueuePausedData{Until: until.UTC().Format(time.RFC3339), Reason: reason})
	r.say("queue paused until %s: %s", until.Local().Format("15:04:05"), reason)
	r.notify(notifyRateLimit, core.RunRunning, reason)
	return end
}

// nextBackoff returns the back-off of this pause and doubles the next one, up to the maximum. r.mu is held.
func (r *runner) nextBackoff() time.Duration {
	first, most := r.d.Cfg.Limits.Backoff, r.d.Cfg.Limits.BackoffMax
	if first <= 0 {
		first = defaultBackoff
	}
	if most <= 0 {
		most = defaultBackoffMax
	}
	if most < first {
		most = first
	}
	b := r.lim.backoff
	if b <= 0 {
		b = first
	}
	b = min(b, most)
	r.lim.backoff = min(2*b, most)
	return b
}

// waitPause waits until neither this run's pause nor the machine's queue pause is on. false: the run
// drains, and the caller starts nothing.
func (r *runner) waitPause() bool {
	for {
		r.mu.Lock()
		until := r.lim.until
		r.mu.Unlock()
		if q, _, ok := r.d.Queue.Paused(); ok && q.After(until) {
			until = q
		}
		wait := until.Sub(r.d.Clock.Now())
		if wait <= 0 {
			return !r.isDraining()
		}
		select {
		case <-r.drainCh:
			return false
		case <-r.d.Clock.After(wait):
		}
	}
}

// resumeSpec is spec turned into the resume of session sid after a rate limit or a pressure stop: the same
// session, the same timeouts (paused time is not counted), and the short note as its prompt.
func resumeSpec(spec core.SessionSpec, sid, note string) core.SessionSpec {
	spec.ResumeID, spec.SessionID, spec.Prompt = sid, "", note
	return spec
}

// sessionIDOf returns the id of the session that ended: the result's, else the spec's.
func sessionIDOf(res core.SessionResult, spec core.SessionSpec) string {
	switch {
	case res.SessionID != "":
		return res.SessionID
	case spec.ResumeID != "":
		return spec.ResumeID
	}
	return spec.SessionID
}

// limitedEnd reports whether a session ended on a rate limit (and not because wavego stopped it).
func limitedEnd(end sessionEnd) bool {
	return end.res.RateLimited && !end.stopped && end.startErr == ""
}
