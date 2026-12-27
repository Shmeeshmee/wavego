package report

import (
	"fmt"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// ServicesText names the compose services of a stack: "cache, db", or "all" for the whole compose file.
func ServicesText(services []string) string {
	if len(services) == 0 {
		return core.ServicesAll
	}
	return strings.Join(services, ", ")
}

// ContainersNote is what a running package says of its containers (v2.34 SPEC C6): that it waits for them, or that
// they are up, idle or failed; "" when it has none now. The caller asks only for a run that is active.
func ContainersNote(p core.PkgState, now time.Time) string {
	c := p.Containers
	if p.Status != core.PkgRunning {
		return ""
	}
	names := "(" + ServicesText(c.Services) + ")"
	since := ""
	if d := now.Sub(c.Since); d > 0 && !c.Since.IsZero() {
		since = " for " + Dur(d)
	}
	switch c.State {
	case core.ContainersWaiting:
		return "waits for containers " + names + since
	case core.ContainersUp:
		return "containers up " + names
	case core.ContainersIdle:
		return "containers idle " + names + since
	case core.ContainersFailed:
		return "containers failed " + names
	}
	return ""
}

// containerTimes are the times of the containers of each package that had any, a wait under way included.
func (v *View) containerTimes(now time.Time) map[core.PackageID]store.ContainerTimes {
	end := now
	if !v.Active() {
		if end = v.Ended; end.IsZero() && len(v.Events) > 0 {
			end = v.Events[len(v.Events)-1].Time
		}
	}
	times := store.ContainerTimesOf(v.Events, end)
	for _, b := range v.State.Batches {
		for _, p := range b.Packages {
			if t, ok := times[p.ID]; ok && v.waitsForContainers(p) {
				t.Waited += max(now.Sub(p.Containers.Since), 0)
				times[p.ID] = t
			}
		}
	}
	return times
}

func (v *View) waitsForContainers(p core.PkgState) bool {
	return v.Active() && p.Status == core.PkgRunning && p.Containers.State == core.ContainersWaiting
}

// zeroDur is Dur with "0s" for no time at all.
func zeroDur(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	return Dur(d)
}

// containersLine is the status line of a run whose packages used containers: "containers: 2 stacks up, 1 package
// waits; waited 6m30s in all". "" for any other run.
func (v *View) containersLine(now time.Time) string {
	times := v.containerTimes(now)
	if len(times) == 0 {
		return ""
	}
	var waited time.Duration
	for _, t := range times {
		waited += t.Waited
	}
	line := "containers: "
	if v.Active() {
		up, waits := 0, 0
		for _, b := range v.State.Batches {
			for _, p := range b.Packages {
				switch {
				case v.waitsForContainers(p):
					waits++
				case p.Status == core.PkgRunning && (p.Containers.State == core.ContainersUp || p.Containers.State == core.ContainersIdle):
					up++
				}
			}
		}
		line += fmt.Sprintf("%d %s up, %d %s; ", up, plural(up, "stack", "stacks"), waits, plural(waits, "package waits", "packages wait"))
	}
	return line + "waited " + zeroDur(waited) + " in all"
}

// writeContainers writes the containers of the run's packages: how long each waited for them and had them up, and
// the run's total; nothing when no package had any.
func (v *View) writeContainers(b *strings.Builder, now time.Time) {
	times := v.containerTimes(now)
	if len(times) == 0 {
		return
	}
	b.WriteString("\n## Containers\n\n")
	b.WriteString("| Package | Services | Waited | Up | Peak memory |\n|---|---|---|---|---|\n")
	var all store.ContainerTimes
	line := func(id core.PackageID) {
		t, ok := times[id]
		if !ok {
			return
		}
		all.Waited, all.Up = all.Waited+t.Waited, all.Up+t.Up
		row(b, SessionName(v.State, id), ServicesText(t.Services), zeroDur(t.Waited), zeroDur(t.Up), Bytes(t.Peak))
	}
	for _, bt := range v.State.Batches {
		for _, p := range bt.Packages {
			line(p.ID)
		}
		for _, j := range bt.Joins {
			line(core.JoinPkg(j.K))
		}
		line(core.IntegrationPkg(bt.N))
	}
	row(b, "**all**", "", zeroDur(all.Waited), zeroDur(all.Up), "")
}

// ContainersDoc is the containers of a package in a PkgDoc.
type ContainersDoc struct {
	State    string     `json:"state,omitempty"` // waiting | up | idle | stopped | failed; absent once the run has ended
	Since    *time.Time `json:"since,omitempty"` // when State began
	Services []string   `json:"services,omitempty"`
	WaitedMS int64      `json:"waited_ms"`
	UpMS     int64      `json:"up_ms"`
	Peak     int64      `json:"peak_bytes,omitempty"`
}

// containersDoc is p's ContainersDoc from the run's times; nil when it had no containers.
func (v *View) containersDoc(p core.PkgState, times map[core.PackageID]store.ContainerTimes) *ContainersDoc {
	t, ok := times[p.ID]
	if !ok {
		return nil
	}
	d := &ContainersDoc{Services: t.Services, WaitedMS: t.Waited.Milliseconds(), UpMS: t.Up.Milliseconds(), Peak: t.Peak}
	if v.Active() && p.Containers.State != "" {
		since := p.Containers.Since
		d.State, d.Since = p.Containers.State, &since
	}
	return d
}
