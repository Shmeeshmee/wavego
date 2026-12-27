package report

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// The words for the services that the packages of a run share (v2.35 SPEC H5).

// SharedLease says who uses the containers of lease l when they are a run's shared services: "7 packages", or "the
// packages" when the plan is not known; ok is false for the containers of one package or check. dir is the folder
// of the lease's run, "" when it has none. Such a lease has queue.SharedPkg or no package, or shared/state.json of the run
// names it.
func SharedLease(l core.Lease, dir string) (users string, ok bool) {
	if l.Kind != core.KindContainers || l.RunID == "" || (l.Pkg != "" && l.Pkg != queue.SharedPkg && !sharedStateNames(dir, l.ID)) {
		return "", false
	}
	services := l.Services
	if names, svc := strings.CutPrefix(l.Class, core.ClassSvc); svc && len(services) == 0 {
		services = strings.Split(names, ",")
	}
	n := sharedUsers(frozenPlan(dir), services)
	if n == 0 {
		return "the packages", true
	}
	return fmt.Sprintf("%d %s", n, plural(n, "package", "packages")), true
}

// SharedLeaseText is SharedLease with its run: "shared by 7 packages of <run>"; "" for any other lease.
func SharedLeaseText(l core.Lease, dir string) string {
	users, ok := SharedLease(l, dir)
	if !ok {
		return ""
	}
	return "shared by " + users + " of " + l.RunID
}

func sharedStateNames(dir, lease string) bool {
	if dir == "" || lease == "" {
		return false
	}
	b, err := os.ReadFile(filepath.Join(dir, "shared", "state.json"))
	if err != nil {
		return false
	}
	var st struct {
		Lease string `json:"lease"`
	}
	return json.Unmarshal(b, &st) == nil && st.Lease == lease
}

// sharedUsers counts the packages of a plan that may use one of the shared services: a package that has a service
// as its own (own:db) does not share it, and one of a plan without the services setting may use them all.
func sharedUsers(p *core.Plan, shared []string) int {
	if p == nil {
		return 0
	}
	n := 0
	for _, pk := range p.Packages {
		words, set := p.ServicesFor(pk.ID)
		all, named, own := !set, map[string]bool{}, map[string]bool{}
		for _, w := range words {
			switch name, mine := core.OwnService(strings.TrimSpace(w)); {
			case mine:
				own[name] = true
			case name == core.ServicesAll:
				all = true
			default:
				named[name] = true
			}
		}
		if slices.ContainsFunc(shared, func(s string) bool { return (all || named[s]) && !own[s] }) {
			n++
		}
	}
	return n
}

// SharedText is what a run's shared services do or did: "cache, db up for 12m00s, 3 databases made"; "" for a run
// that never used any. total is how long they were up in all, said of a run that has ended; 0: not known. dur
// writes a time.
func SharedText(st core.RunState, total time.Duration, now time.Time, dur func(time.Duration) string) string {
	sh := st.Shared
	if sh.State == "" && len(sh.Services) == 0 && sh.Databases == 0 {
		return ""
	}
	s := ""
	active := st.Status == core.RunRunning || st.Status == core.RunDraining
	switch {
	case !active && total > 0:
		s = "were up for " + dur(total)
	case sh.State == core.SharedFailed:
		s = "failed to start"
	case !active:
	case sh.State == core.SharedUp:
		s = "up for " + dur(max(now.Sub(sh.Since), time.Second))
	case sh.State == core.SharedStopped:
		s = "stopped"
	default: // after a resume
		s = "not started yet"
	}
	s = strings.TrimSpace(strings.Join(sh.Services, ", ") + " " + s)
	if sh.Databases > 0 {
		if s != "" {
			s += ", "
		}
		s += databasesMade(sh.Databases)
	}
	return s
}

func databasesMade(n int) string {
	return fmt.Sprintf("%d %s made", n, plural(n, "database", "databases"))
}

// sharedUse is what the run's shared services did until now, or until the run's end.
func (v *View) sharedUse(now time.Time) store.SharedUse {
	end := now
	if !v.Active() {
		if end = v.Ended; end.IsZero() && len(v.Events) > 0 {
			end = v.Events[len(v.Events)-1].Time
		}
	}
	return store.SharedUseOf(v.Events, end)
}

// sharedLine is the status line of a run with shared services; "" for any other run.
func (v *View) sharedLine(now time.Time) string {
	if s := SharedText(v.State, v.sharedUse(now).Up, now, Dur); s != "" {
		return "shared services: " + s
	}
	return ""
}

// writeShared writes the run's shared services: how long they were up, how many databases were made and what
// failed; nothing for a run without any.
func (v *View) writeShared(b *strings.Builder, now time.Time) {
	u := v.sharedUse(now)
	if !u.Any() {
		return
	}
	b.WriteString("\n## Shared services\n\n")
	if len(u.Services) > 0 {
		fmt.Fprintf(b, "- Services: %s\n", strings.Join(u.Services, ", "))
	}
	fmt.Fprintf(b, "- Up: %s\n", zeroDur(u.Up))
	fmt.Fprintf(b, "- Databases made: %d", u.Databases)
	if u.Databases > 0 {
		fmt.Fprintf(b, ", for %d %s", u.Packages, plural(u.Packages, "package", "packages"))
	}
	b.WriteString("\n")
	for _, f := range u.Failures {
		what := "Failed to start"
		if f.Package != "" {
			what = "Failed for " + SessionName(v.State, f.Package)
		}
		fmt.Fprintf(b, "- %s: %s\n", what, dash(clipLine(f.Why, 300)))
	}
}

// SharedDoc is a run's shared services in a StatusDoc.
type SharedDoc struct {
	State     string     `json:"state,omitempty"` // up | stopped | failed; absent before their start and once the run has ended
	Since     *time.Time `json:"since,omitempty"` // when State began
	Services  []string   `json:"services,omitempty"`
	Databases int        `json:"databases"` // how many were made
	UpMS      int64      `json:"up_ms"`
}

func (v *View) sharedDoc(now time.Time) *SharedDoc {
	u := v.sharedUse(now)
	if !u.Any() {
		return nil
	}
	d := &SharedDoc{Services: u.Services, Databases: u.Databases, UpMS: u.Up.Milliseconds()}
	if sh := v.State.Shared; v.Active() && sh.State != "" {
		d.State, d.Since = sh.State, &sh.Since
	}
	return d
}
