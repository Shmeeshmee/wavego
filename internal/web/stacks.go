package web

import (
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/report"
)

// The containers of this machine on the Queue page, and the words for a package that waits for some (v2.34 SPEC C6).

// ContainersNow is what the containers of every run on this machine use now.
type ContainersNow struct {
	Line    string     `json:"line"`  // "Containers: 3 stacks, 7.8 GB, 2 waiting"
	Bytes   int64      `json:"bytes"` // the memory of the stacks, measured where it was
	Up      []StackRow `json:"up"`
	Waiting []StackRow `json:"waiting"` // in the order they are served
}

// StackRow is one stack of containers that is up, or a request that waits for one.
type StackRow struct {
	ID       string `json:"id"`
	Run      string `json:"run,omitempty"`
	Project  string `json:"project"`
	Pkg      string `json:"pkg,omitempty"`
	Services string `json:"services"` // "db, cache", or "all services"
	Estimate int64  `json:"estimate"`
	PID      int    `json:"pid"`
	For      string `json:"for"`             // up for, or waiting for
	Doing    string `json:"doing,omitempty"` // "testing", "idle for 40s", "idle for 40s, held until 14:20"
	Why      string `json:"why,omitempty"`   // why it waits
	// SharedBy is who uses the containers when they are a run's shared services, "7 packages" (v2.35 SPEC H5).
	SharedBy string `json:"shared_by,omitempty"`
	Linked   bool   `json:"-"` // the package, or for shared services the run, has a page
}

// Who names a stack without a page: its package and project, or the project alone for a check outside a run.
func (r StackRow) Who() string {
	switch {
	case r.Pkg == "":
		return r.Project
	case r.Project == "":
		return r.Pkg
	}
	return r.Pkg + " of " + r.Project
}

// bytes is the memory of the stacks; 0 for a machine without containers.
func (c *ContainersNow) bytes() int64 {
	if c == nil {
		return 0
	}
	return c.Bytes
}

// containersNow is what the container leases say; nil when there is none.
func (s *Server) containersNow(leases []core.Lease, now time.Time) *ContainersNow {
	if len(leases) == 0 {
		return nil
	}
	c := &ContainersNow{Up: []StackRow{}, Waiting: []StackRow{}}
	for _, l := range leases {
		row := StackRow{ID: l.ID, Run: l.RunID, Project: l.Project, Pkg: string(l.Pkg), Services: stackServices(l),
			Estimate: l.Estimate, PID: l.OwnerPID}
		if l.RunID != "" {
			dir := ""
			if r, err := s.st.OpenRun(l.RunID); err == nil {
				dir = r.Dir()
			}
			row.SharedBy, _ = report.SharedLease(l, dir)
			row.Linked = dir != "" && (l.Pkg != "" || row.SharedBy != "")
		}
		if l.State != queue.StateRunning {
			row.For, row.Why = since(now, l.EnqueuedAt), l.Reason
			if row.Why == "" {
				row.Why = "not tried yet"
			}
			c.Waiting = append(c.Waiting, row)
			continue
		}
		row.For = since(now, l.StartedAt)
		if row.SharedBy == "" { // no one check has shared services
			row.Doing = "testing"
		}
		if !l.Idle.IsZero() {
			row.Doing = "idle for " + tookText(since(now, l.Idle))
			if l.HoldUntil.After(now) {
				row.Doing += ", held until " + l.HoldUntil.In(s.loc).Format("15:04")
			}
		}
		c.Bytes += l.Estimate
		c.Up = append(c.Up, row)
	}
	if q, ok := queue.ContainersOf(s.q); ok && len(c.Up) > 0 {
		if use, err := q.Containers(); err == nil && use.Stacks == len(c.Up) { // else it changed since the snapshot
			c.Bytes = use.Bytes
		}
	}
	c.Line = "Containers: none up"
	if len(c.Up) > 0 {
		c.Line = "Containers: " + countWords(len(c.Up), "stack", "stacks") + ", " + gb(c.Bytes)
	}
	if n := len(c.Waiting); n > 0 {
		c.Line += ", " + fmtInt(int64(n)) + " waiting"
	}
	return c
}

// stackServices names what a container lease is for.
func stackServices(l core.Lease) string {
	if len(l.Services) > 0 {
		return strings.Join(l.Services, ", ")
	}
	if names, ok := strings.CutPrefix(l.Class, "svc:"); ok {
		return strings.ReplaceAll(names, ",", ", ")
	}
	return "all services"
}

// waitsForContainers says that a check of a running package waits for containers: "waits for containers (db, cache)";
// "" when none does. A wait from before its session began ended with the session before.
func waitsForContainers(p core.PkgState) string {
	c := p.Containers
	if p.Status != core.PkgRunning || c.State != core.ContainersWaiting || c.Since.Before(p.Session.Started) {
		return ""
	}
	return "waits for containers" + inBrackets(strings.Join(c.Services, ", "))
}

// inBrackets is s as an aside: " (db, cache)"; "" for none.
func inBrackets(s string) string {
	if s == "" {
		return ""
	}
	return " (" + s + ")"
}
