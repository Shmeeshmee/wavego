package graph

import (
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// Simulate plays the whole graph from nothing merged: when each package starts, counted from the run's
// start, and when the last merge is over. A free lane takes the ready package with the highest score (Chain),
// of equal ones the first in the plan; 0 lanes or fewer: as many as there are packages. One merge runs at a
// time, takes the given time whatever its size, and takes every package that has ended by then; it uses no
// lane, and what waits on a package is ready when that package's merge is over.
func (g *Graph) Simulate(est map[core.PackageID]time.Duration, lanes int, merge time.Duration) (total time.Duration, start map[core.PackageID]time.Duration) {
	if lanes <= 0 {
		lanes = len(g.ids)
	}
	merge = max(merge, 0)
	score := g.Chain(est, nil)
	start = make(map[core.PackageID]time.Duration, len(g.ids))
	merged := make(map[core.PackageID]bool, len(g.ids))
	started := make(map[core.PackageID]bool, len(g.ids))
	running := map[core.PackageID]time.Duration{} // when each ends
	var waiting, merging []core.PackageID         // ended; in the merge under way
	var mergeEnd, now time.Duration

	for len(merged) < len(g.ids) {
		// What is over by now, then what can begin now.
		for id, end := range running {
			if end <= now {
				delete(running, id)
				waiting = append(waiting, id)
			}
		}
		if len(merging) > 0 && mergeEnd <= now {
			for _, id := range merging {
				merged[id] = true
			}
			merging = nil
		}
		if len(merging) == 0 && len(waiting) > 0 {
			merging, waiting = waiting, nil
			mergeEnd = now + merge
			if merge == 0 {
				continue // over at once: what waited on it competes for the lanes of this moment
			}
		}
		ready := g.Ready(merged, started)
		for len(running) < lanes && len(ready) > 0 {
			k := 0
			for i, id := range ready {
				if score[id] > score[ready[k]] {
					k = i
				}
			}
			id := ready[k]
			ready = append(ready[:k], ready[k+1:]...)
			started[id] = true
			start[id] = now
			running[id] = now + max(est[id], 0)
		}
		// On to the next end. There always is one: without cycles something is ready, running or merging.
		next := time.Duration(-1)
		if len(merging) > 0 {
			next = mergeEnd
		}
		for _, end := range running {
			if next < 0 || end < next {
				next = end
			}
		}
		now = max(now, next)
	}
	return now, start
}
