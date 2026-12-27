package store

import (
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// RowShared is the kind of the timeline's row for the services the packages of a run share (v2.35 SPEC H5). It has
// no package; its spans are of SpanContainersUp.
const RowShared = "shared"

const sharedLabel = "shared services"

// SharedUse is what a run's shared services did, over every start of the run.
type SharedUse struct {
	Services  []string // of the last event that named them
	Up        time.Duration
	Databases int // how many times a package's part was made
	Packages  int // for how many packages
	Failures  []SharedFailure
	Spans     []core.Span // the times they were up
}

// SharedFailure is a start of the services that failed, or, with a package, its create or drop command.
type SharedFailure struct {
	Package core.PackageID
	Why     string
}

// Any reports whether the run used shared services at all.
func (u SharedUse) Any() bool {
	return len(u.Services) > 0 || len(u.Spans) > 0 || u.Databases > 0 || len(u.Failures) > 0
}

// SharedUseOf adds up the shared events of a run. Services still up at the end of evs count until end; those a
// killed supervisor left count until the last event before the run was resumed.
func SharedUseOf(evs []core.Event, end time.Time) SharedUse {
	var u SharedUse
	var up, last time.Time
	down := func(at time.Time) {
		if !up.IsZero() && !at.Before(up) {
			u.Spans = append(u.Spans, core.Span{State: SpanContainersUp, Start: up, End: at, Label: strings.Join(u.Services, ", "), OK: true})
			u.Up += at.Sub(up)
		}
		up = time.Time{}
	}
	made := map[core.PackageID]bool{}
	for _, e := range evs {
		switch e.Type {
		case core.EvRunStarted:
			down(last)
		case core.EvRunFinished:
			down(e.Time)
		case core.EvShared:
			var d core.SharedData
			if e.Decode(&d) != nil || d.State == "" {
				break
			}
			if len(d.Services) > 0 {
				u.Services = d.Services
			}
			switch d.State {
			case core.SharedUp:
				if up.IsZero() {
					up = e.Time
				}
			case core.SharedCreated:
				u.Databases++
				made[d.Package] = true
			case core.SharedStopped:
				down(e.Time)
			case core.SharedFailed:
				u.Failures = append(u.Failures, SharedFailure{Package: d.Package, Why: d.Why})
				if d.Package == "" {
					down(e.Time)
				}
			}
		}
		last = e.Time
	}
	down(end)
	u.Packages = len(made)
	return u
}
