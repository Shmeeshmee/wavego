package store

import (
	"fmt"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// Query returns the history queries. Tools and Checks read one run's events; the others read the history
// lines of the runs (folded from the events of a run that has no current line yet).
func (s *Store) Query() core.Query { return query{s} }

type query struct{ s *Store }

// runEvent is an event with the run it belongs to.
type runEvent struct {
	Run string
	core.Event
}

// runEvents returns the events of one run (pkg "" for every package) of the given types; nothing when the
// run has no folder.
func (q query) runEvents(id string, pkg core.PackageID, types ...string) ([]runEvent, error) {
	dir, project := q.s.findRun(id)
	if dir == "" {
		return nil, nil
	}
	r := &run{s: q.s, id: id, project: project, dir: dir}
	evs, err := r.Events()
	if err != nil {
		return nil, fmt.Errorf("query run %s: %w", id, err)
	}
	want := map[string]bool{}
	for _, t := range types {
		want[t] = true
	}
	var out []runEvent
	for _, e := range evs {
		if want[e.Type] && (pkg == "" || e.Pkg == pkg) {
			out = append(out, runEvent{id, e})
		}
	}
	return out, nil
}

// spans pairs tool.started with tool.finished, in start order.
func spans(evs []runEvent) []core.ToolSpan {
	type key struct {
		run string
		pkg core.PackageID
		id  string
	}
	var out []core.ToolSpan
	open := map[key]int{}
	for _, e := range evs {
		switch e.Type {
		case core.EvToolStarted:
			var d core.ToolStartedData
			if e.Decode(&d) != nil {
				continue
			}
			open[key{e.Run, e.Pkg, d.ID}] = len(out)
			out = append(out, core.ToolSpan{Run: e.Run, Pkg: e.Pkg, ID: d.ID, Name: d.Name, Summary: d.Summary,
				ParentTool: d.ParentTool, Agent: d.AgentID, Start: e.Time})
		case core.EvToolFinished:
			var d core.ToolFinishedData
			if e.Decode(&d) != nil {
				continue
			}
			k := key{e.Run, e.Pkg, d.ID}
			if i, ok := open[k]; ok {
				out[i].Finished, out[i].OK = true, d.OK
				out[i].Duration = time.Duration(d.DurationMS) * time.Millisecond
				delete(open, k)
			}
		}
	}
	return out
}

// Tools returns the tool calls of a package's session (pkg "": of every session of the run), in start order.
// A run whose folder is gone has none.
func (q query) Tools(run string, pkg core.PackageID) ([]core.ToolSpan, error) {
	evs, err := q.runEvents(run, pkg, core.EvToolStarted, core.EvToolFinished)
	if err != nil {
		return nil, err
	}
	return spans(evs), nil
}

// Checks returns the `wavego check` runs of a package (pkg "": of the whole run), in order. A run whose folder
// is gone has none.
func (q query) Checks(run string, pkg core.PackageID) ([]core.CheckRow, error) {
	evs, err := q.runEvents(run, pkg, core.EvCheckFinished)
	if err != nil {
		return nil, err
	}
	var out []core.CheckRow
	for _, e := range evs {
		var d core.CheckFinishedData
		if e.Decode(&d) != nil {
			continue
		}
		out = append(out, core.CheckRow{Run: e.Run, Pkg: e.Pkg, Time: e.Time, Name: d.Name, OK: d.OK, Exit: d.Exit,
			Duration: time.Duration(d.DurationMS) * time.Millisecond, Log: d.Log, Wait: time.Duration(d.WaitMS) * time.Millisecond,
			OOM: d.OOM})
	}
	return out, nil
}
