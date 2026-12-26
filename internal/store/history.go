package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/title"
)

// HistoryLine is one line of history.jsonl: the summary of an ended run, with what the graphs and the weekly
// page need of each of its packages. It outlives the run's folder.
type HistoryLine struct {
	core.RunSummary
	Packages []HistoryPkg
	// What v1.6 keeps of a run (lines written before have none): the lanes of run.started (max), the most
	// sessions that ran at once, who drained or stopped it ("signal", "stop", "budget"; "" when nobody did) and
	// its forecast as it was at its start (Basis 0: none).
	Max, MaxAtOnce int
	StopBy         string
	Forecast       core.Forecast
	// Graph is what each package of a graph run waits on (v2.33); nil: a run with batches. Its join sessions are
	// among the packages as core.JoinPkg(k), and like integrations they count as no package.
	Graph map[string][]string
}

// historyJSON is the shape of a line on disk. HistoryLine.Packages hides RunSummary.Packages (the count) from
// encoding/json, so the summary is nested.
type historyJSON struct {
	Run       core.RunSummary `json:"run"`
	Packages  []HistoryPkg    `json:"packages,omitempty"`
	Max       int             `json:"max,omitempty"`
	MaxAtOnce int             `json:"at_once,omitempty"`
	StopBy    string          `json:"stop_by,omitempty"`
	Forecast  core.Forecast   `json:"forecast,omitzero"`

	Graph map[string][]string `json:"graph,omitempty"`
}

// MarshalJSON writes the line as {"run": <summary>, "packages": [...]}.
func (l HistoryLine) MarshalJSON() ([]byte, error) {
	return json.Marshal(historyJSON{Run: l.RunSummary, Packages: l.Packages, Max: l.Max, MaxAtOnce: l.MaxAtOnce,
		StopBy: l.StopBy, Forecast: l.Forecast, Graph: l.Graph})
}

// UnmarshalJSON reads a line written by MarshalJSON.
func (l *HistoryLine) UnmarshalJSON(b []byte) error {
	var h historyJSON
	if err := json.Unmarshal(b, &h); err != nil {
		return err
	}
	l.RunSummary, l.Packages = h.Run, h.Packages
	l.Max, l.MaxAtOnce, l.StopBy, l.Forecast = h.Max, h.MaxAtOnce, h.StopBy, h.Forecast
	l.Graph = h.Graph
	l.markJoins()
	return nil
}

// markJoins notes which packages of a graph run are join sessions. A package named "join-<k>" in a plan with
// batches is a package.
func (l *HistoryLine) markJoins() {
	if l.Graph == nil {
		return
	}
	for i := range l.Packages {
		_, l.Packages[i].join = core.JoinOf(l.Packages[i].ID)
	}
}

// HistoryPkg is one package's part of a history line. An integration session is a package named
// core.IntegrationPkg(n), and a join session of a graph run one named core.JoinPkg(k).
type HistoryPkg struct {
	ID                            core.PackageID
	Batch                         int
	Model, Effort, Verdict, Stage string
	Usage                         core.Usage
	Duration, QueueWait           time.Duration
	Waits                         int // how many times the package left the memory queue (pkg.admitted)
	Resumes                       int // how many of its sessions resumed an earlier one
	Pressure                      int // how many of its sessions the memory pressure guard stopped
	Estimate, Peak                int64
	Tools                         map[string]core.DurRow // by tool name
	Checks                        []core.CheckRow        // Log left empty
	// Merged is set on a land run's pull request ("pr-<number>") once land.merged was seen; the history of the
	// plan run that opened that pull request is marked merged from it (markLandMerges).
	Merged bool `json:",omitempty"`
	// When the package was first queued, its first session started and it ended (pkg.finalized, or
	// integration.finished for an integration); what it was queued as (pkg.queued). Lines written before v1.5
	// have none of them: such a package counts at its run's end (SPEC §9).
	QueuedAt, Started, Ended time.Time `json:",omitzero"`
	Class                    string    `json:",omitempty"`
	Services                 []string  `json:",omitempty"`
	// Sessions is how many sessions the package took; ReworkCost what those that did not end it cost (every
	// session followed by another one, and the last one of a package that failed: v1.6 SPEC §6); the forecast
	// is the median cost and duration the run's forecast gave the package at the run's start (v1.6 SPEC §5).
	// Lines written before v1.6 have none.
	Sessions         int           `json:",omitempty"`
	ReworkCost       float64       `json:",omitempty"`
	ForecastCost     float64       `json:",omitempty"`
	ForecastDuration time.Duration `json:",omitempty"`
	// What the causes of the insights need beyond INTERFACES §3 (v1.6): the sessions that ended on a rate
	// limit and the pause after them until the next session, and what the sessions stopped by the memory
	// pressure guard cost and lasted.
	RateLimits   int           `json:",omitempty"`
	Paused       time.Duration `json:",omitempty"`
	PressureCost float64       `json:",omitempty"`
	PressureTime time.Duration `json:",omitempty"`
	// What v1.7 keeps (lines written before have none): the package's type from the plan in run.json ("" for
	// none and for an integration session), the turns of all its sessions (session.exited), and the size of
	// its brief without and with the inlined reads (the last pkg.queued that gave them).
	Type                          string `json:",omitempty"`
	Turns                         int    `json:",omitempty"`
	BriefBytes, BriefInlinedBytes int    `json:",omitempty"`
	// What v2.20 keeps (lines written before have none): the package's turn budget (pkg.queued), whether a
	// session of it was asked to wrap up (pkg.wrapup), and which of its brief's inlined reads its sessions
	// referred to and which they never used (repository-relative paths; outlined reads are not counted).
	TurnBudget    int      `json:",omitempty"`
	WrappedUp     bool     `json:",omitempty"`
	InlinedUsed   []string `json:",omitempty"`
	InlinedUnused []string `json:",omitempty"`
	// What v2.34 keeps (lines written before have none): how long the package's checks waited for containers, how
	// long its containers were up, idle or not, and the most memory they used (ContainerTimes).
	ContainersWaited time.Duration `json:",omitempty"`
	ContainersUp     time.Duration `json:",omitempty"`
	ContainersPeak   int64         `json:",omitempty"`

	join bool // a graph run's join session (markJoins); not on disk: the line's Graph tells
}

// session reports whether p is a session wavego started itself, an integration or a join, and no package of the
// plan.
func (p *HistoryPkg) session() bool { return p.join || isIntegration(p.ID) }

const (
	historyFile = "history.jsonl"
	lockFile    = "history.lock"
)

func (s *Store) historyPath() string { return filepath.Join(s.home, historyFile) }

// lock takes the store's lock (history.lock), which serializes every write of history.jsonl and
// projects.json between processes.
func (s *Store) lock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(s.home, lockFile), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w; check the permissions of %s", lockFile, err, s.home)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, fmt.Errorf("lock %s: %w", lockFile, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// history is history.jsonl read: the latest line of each run, in the order the runs first appear.
type history struct {
	byID  map[string]HistoryLine
	order []string
}

// readHistory reads history.jsonl line by line. A line that does not decode (a torn last line after a crash)
// is skipped with a warning; a later line of the same run replaces an earlier one.
//
// The lines read are kept until the file changes (its size, time or inode), so the Overview's several
// questions decode it once. Nobody may change what a history holds: callers copy a line before they change it.
func (s *Store) readHistory() (history, error) {
	h := history{byID: map[string]HistoryLine{}}
	f, err := os.Open(s.historyPath())
	if errors.Is(err, os.ErrNotExist) {
		return h, nil
	}
	if err != nil {
		return h, fmt.Errorf("read %s: %w", historyFile, err)
	}
	defer f.Close()
	key, keyed := fileKeyOf(f)
	if keyed && s.cache != nil {
		if c, ok := s.cache.get(key); ok {
			return c, nil
		}
	}
	h, err = s.decodeHistory(f)
	if err == nil && keyed && s.cache != nil {
		s.cache.put(key, h)
	}
	return h, err
}

// fileKey tells whether history.jsonl changed since it was read: it is appended to or replaced, never
// rewritten in place.
type fileKey struct {
	size, mtime int64
	ino         uint64
}

func fileKeyOf(f *os.File) (fileKey, bool) {
	st, err := f.Stat()
	if err != nil {
		return fileKey{}, false
	}
	k := fileKey{size: st.Size(), mtime: st.ModTime().UnixNano()}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		k.ino = sys.Ino
	}
	return k, true
}

// historyCache keeps the last history read, under the key of the file it was read from.
type historyCache struct {
	mu  sync.Mutex
	key fileKey
	h   *history
}

func (c *historyCache) get(k fileKey) (history, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.h == nil || c.key != k {
		return history{}, false
	}
	return *c.h, true
}

func (c *historyCache) put(k fileKey, h history) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.key, c.h = k, &h
}

// decodeHistory reads history.jsonl from f.
func (s *Store) decodeHistory(f *os.File) (history, error) {
	h := history{byID: map[string]HistoryLine{}}
	br := bufio.NewReader(f)
	for n := 1; ; n++ {
		line, rerr := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var l HistoryLine
			if err := json.Unmarshal(line, &l); err != nil || l.ID == "" {
				what := "a bad line"
				if rerr == io.EOF {
					what = "a truncated last line"
				}
				if err == nil {
					err = errors.New("no run id")
				}
				s.opt.Logger.Warn("skipping "+what+" of "+historyFile, "line", n, "err", err)
			} else {
				if _, ok := h.byID[l.ID]; !ok {
					h.order = append(h.order, l.ID)
				}
				h.byID[l.ID] = l
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return h, fmt.Errorf("read %s: %w", historyFile, rerr)
		}
	}
	return h, nil
}

// appendHistory appends lines to history.jsonl under the lock. A torn last line left by a crash is isolated
// by a newline first.
func (s *Store) appendHistory(lines ...HistoryLine) error {
	if len(lines) == 0 {
		return nil
	}
	var buf []byte
	for _, l := range lines {
		b, err := json.Marshal(l)
		if err != nil {
			return fmt.Errorf("encode the history line of %s: %w", l.ID, err)
		}
		buf = append(append(buf, b...), '\n')
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	f, err := os.OpenFile(s.historyPath(), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open %s: %w", historyFile, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, st.Size()-1); err != nil {
			return fmt.Errorf("read %s: %w", historyFile, err)
		}
		if last[0] != '\n' {
			buf = append([]byte{'\n'}, buf...)
		}
	}
	if _, err := f.Write(buf); err != nil {
		return fmt.Errorf("append to %s: %w; is the disk full?", historyFile, err)
	}
	if !s.opt.NoSync {
		if err := f.Sync(); err != nil {
			return fmt.Errorf("sync %s: %w", historyFile, err)
		}
	}
	return nil
}

// recordRun appends the history line of the run in dir, built from its events.
func (s *Store) recordRun(dir string) error {
	l, err := s.lineOfFolder(dir)
	if err != nil {
		return err
	}
	return s.appendHistory(l)
}

// lineOfFolder builds a run's history line from its folder: run.json, events.jsonl and the read mark.
func (s *Store) lineOfFolder(dir string) (HistoryLine, error) {
	rf, err := readRunFile(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return HistoryLine{}, err
	}
	if rf.ID == "" {
		rf.ID = filepath.Base(dir)
	}
	if rf.Project == "" {
		rf.Project = filepath.Base(filepath.Dir(filepath.Dir(dir)))
	}
	r := &run{s: s, id: rf.ID, project: rf.Project, dir: dir}
	events, _, _, err := r.read()
	if err != nil {
		return HistoryLine{}, err
	}
	l := buildLine(rf, events, exists(filepath.Join(dir, readMarker)))
	if h, err := s.readHistory(); err == nil {
		atStart(&l, h)
	}
	return l, nil
}

// ContainerTimes is what a package's containers took over the whole run (v2.34 SPEC C6).
type ContainerTimes struct {
	Services []string      // every service an event named, sorted; nil: the whole compose file
	Waited   time.Duration // the waits that ended with a lease
	Up       time.Duration // from up to stopped, idle time included
	Peak     int64         // the most memory a stopped stack had used; 0: not measured
}

// ContainerTimesOf adds up the containers events of each package that has any. A stack still up at the end of evs
// counts until end; one a killed supervisor left counts until the last event before the run was resumed.
func ContainerTimesOf(evs []core.Event, end time.Time) map[core.PackageID]ContainerTimes {
	out := map[core.PackageID]ContainerTimes{}
	up := map[core.PackageID]time.Time{}
	down := func(id core.PackageID, at time.Time) {
		if since, ok := up[id]; ok {
			t := out[id]
			t.Up += max(at.Sub(since), 0)
			out[id] = t
			delete(up, id)
		}
	}
	allDown := func(at time.Time) {
		for id := range up {
			down(id, at)
		}
	}
	var last time.Time
	for _, e := range evs {
		switch e.Type {
		case core.EvRunStarted:
			allDown(last)
		case core.EvRunFinished:
			allDown(e.Time)
		case core.EvPkgFinalized:
			down(e.Pkg, e.Time) // its containers go with it
		case core.EvContainers:
			var d core.ContainersData
			if e.Pkg == "" || e.Decode(&d) != nil || d.State == "" {
				break
			}
			t := out[e.Pkg]
			t.Waited += time.Duration(d.WaitedMS) * time.Millisecond
			t.Peak = max(t.Peak, d.Bytes)
			for _, s := range d.Services {
				if i, ok := slices.BinarySearch(t.Services, s); !ok {
					t.Services = slices.Insert(t.Services, i, s)
				}
			}
			out[e.Pkg] = t
			switch d.State {
			case core.ContainersUp, core.ContainersIdle:
				if _, ok := up[e.Pkg]; !ok {
					up[e.Pkg] = e.Time
				}
			case core.ContainersStopped, core.ContainersFailed:
				down(e.Pkg, e.Time)
			}
		}
		last = e.Time
	}
	allDown(end)
	return out
}

// buildLine folds a run's events into its history line.
func buildLine(rf runFile, evs []core.Event, read bool) HistoryLine {
	st := core.Fold(evs)
	var ended time.Time
	for _, e := range evs {
		switch e.Type {
		case core.EvRunFinished, core.EvRunCancelled:
			ended = e.Time
		case core.EvRunStarted:
			ended = time.Time{}
		}
	}
	if !finished(st.Status) {
		ended = time.Time{}
	}
	sum := core.RunSummary{ID: rf.ID, Project: rf.Project, Repo: rf.Repo, Plan: rf.PlanDir, Prefix: rf.Prefix,
		Feature: rf.Feature, Status: st.Status, Reason: st.Reason, Started: rf.Created, Ended: ended, Read: read,
		Usage: st.Usage(), After: st.After, Outcome: st.Outcome, Budget: st.Budget}
	for _, f := range []struct {
		dst *string
		v   string
	}{{&sum.Project, st.Project}, {&sum.Repo, st.Repo},
		{&sum.Plan, st.Plan}, {&sum.Prefix, st.Prefix}, {&sum.Feature, st.Feature}} {
		if *f.dst == "" {
			*f.dst = f.v
		}
	}
	if sum.Started.IsZero() && len(evs) > 0 {
		sum.Started = evs[0].Time
	}
	sum.Kind = core.RunKind(sum.Prefix)
	l := HistoryLine{RunSummary: sum}
	idx := map[core.PackageID]int{}
	get := func(id core.PackageID, batch int) *HistoryPkg {
		i, ok := idx[id]
		if !ok {
			i = len(l.Packages)
			idx[id] = i
			l.Packages = append(l.Packages, HistoryPkg{ID: id, Batch: batch})
		}
		p := &l.Packages[i]
		if p.Batch == 0 {
			p.Batch = batch
		}
		return p
	}
	for _, b := range st.Batches {
		for _, p := range b.Packages {
			hp := get(p.ID, b.N)
			hp.Verdict, hp.Stage = p.Status, p.Stage
			hp.Merged = p.Land != nil && p.Land.Merged
			l.RunSummary.Packages++
			switch p.Status {
			case core.PkgDone, core.PkgMerged: // a land's pull request is done when it is merged
				l.Done++
			case core.PkgFailed:
				l.Failed++
			}
		}
	}
	type tk struct {
		pkg core.PackageID
		id  string
	}
	open := map[tk]string{}
	costs := map[core.PackageID][]float64{} // the cost of each session that exited, in order
	for _, e := range evs {
		if e.Pkg == "" {
			switch e.Type {
			case core.EvRunStarted:
				var d core.RunStartedData
				if e.Decode(&d) == nil {
					l.Max, l.StopBy = d.Max, ""
				}
			case core.EvRunDraining, core.EvRunStopping:
				var d core.ByData
				if e.Decode(&d) == nil && d.By != "" {
					l.StopBy = d.By
				}
			}
			continue
		}
		switch e.Type {
		case core.EvPkgQueued:
			var d core.PkgQueuedData
			if e.Decode(&d) == nil {
				p := get(e.Pkg, e.Batch)
				if p.QueuedAt.IsZero() {
					p.QueuedAt = e.Time
				}
				if d.Class != "" {
					p.Class = d.Class
				}
				if d.Services != nil {
					p.Services = d.Services
				}
				if d.BriefBytes != 0 || d.BriefInlinedBytes != 0 {
					p.BriefBytes, p.BriefInlinedBytes = d.BriefBytes, d.BriefInlinedBytes
				}
				if d.TurnBudget != 0 {
					p.TurnBudget = d.TurnBudget
				}
			}
		case core.EvPkgWorktree:
			var d core.PkgWorktreeData
			if e.Decode(&d) == nil && d.Brief != nil {
				p := get(e.Pkg, e.Batch)
				p.BriefBytes, p.BriefInlinedBytes = d.Brief.Bytes, d.Brief.InlinedBytes
			}
		case core.EvPkgWrapUp:
			get(e.Pkg, e.Batch).WrappedUp = true
		case core.EvPkgFinalized:
			p := get(e.Pkg, e.Batch)
			p.Ended = e.Time
			var d core.PkgFinalizedData
			if e.Decode(&d) == nil && (d.InlinedUsed != nil || d.InlinedUnused != nil) {
				p.InlinedUsed, p.InlinedUnused = d.InlinedUsed, d.InlinedUnused
			}
		case core.EvPkgAdmitted:
			var d core.PkgAdmittedData
			if e.Decode(&d) == nil {
				p := get(e.Pkg, e.Batch)
				p.QueueWait += time.Duration(d.WaitedMS) * time.Millisecond
				p.Waits++
			}
		case core.EvSessionStarted:
			var d core.SessionStartedData
			if e.Decode(&d) == nil {
				p := get(e.Pkg, e.Batch)
				if p.Started.IsZero() {
					p.Started = e.Time
				}
				p.Sessions++
				if d.Resumed {
					p.Resumes++
				}
				if d.Model != "" {
					p.Model = d.Model
				}
				if d.Effort != "" {
					p.Effort = d.Effort
				}
			}
		case core.EvSessionExited:
			var d core.SessionExitedData
			if e.Decode(&d) == nil {
				p := get(e.Pkg, e.Batch)
				p.Usage = p.Usage.Add(d.Usage)
				p.Duration += time.Duration(d.DurationMS) * time.Millisecond
				p.Turns += d.Turns
				costs[e.Pkg] = append(costs[e.Pkg], d.Usage.CostUSD)
				if d.Pressure {
					p.Pressure++
					p.PressureCost += d.Usage.CostUSD
					p.PressureTime += time.Duration(d.DurationMS) * time.Millisecond
				}
				if d.RateLimited {
					p.RateLimits++
				}
			}
		case core.EvToolStarted:
			var d core.ToolStartedData
			if e.Decode(&d) == nil {
				open[tk{e.Pkg, d.ID}] = d.Name
			}
		case core.EvToolFinished:
			var d core.ToolFinishedData
			if e.Decode(&d) != nil {
				continue
			}
			k := tk{e.Pkg, d.ID}
			name, ok := open[k]
			if !ok {
				continue
			}
			delete(open, k)
			p := get(e.Pkg, e.Batch)
			if p.Tools == nil {
				p.Tools = map[string]core.DurRow{}
			}
			p.Tools[name] = addRow(p.Tools[name], name, 1, time.Duration(d.DurationMS)*time.Millisecond, time.Duration(d.DurationMS)*time.Millisecond)
		case core.EvCheckFinished:
			var d core.CheckFinishedData
			if e.Decode(&d) == nil {
				p := get(e.Pkg, e.Batch)
				p.Checks = append(p.Checks, core.CheckRow{Run: rf.ID, Pkg: e.Pkg, Time: e.Time, Name: d.Name, OK: d.OK,
					Exit: d.Exit, Duration: time.Duration(d.DurationMS) * time.Millisecond, Wait: time.Duration(d.WaitMS) * time.Millisecond})
			}
		case core.EvMemPeak:
			var d core.MemPeakData
			if e.Decode(&d) == nil {
				p := get(e.Pkg, e.Batch)
				if d.Estimate != 0 {
					p.Estimate = d.Estimate
				}
				if v := d.CgroupBytes + d.DockerBytes; v > p.Peak {
					p.Peak = v
				}
			}
		case core.EvJoinFinished:
			var d core.JoinFinishedData
			if e.Decode(&d) == nil {
				p := get(e.Pkg, e.Batch)
				p.Verdict, p.Ended = core.PkgFailed, e.Time
				if d.OK {
					p.Verdict = core.PkgDone
				}
			}
		case core.EvIntegrationFinished:
			var d core.IntegrationFinishedData
			if e.Decode(&d) == nil {
				p := get(e.Pkg, e.Batch)
				p.Verdict, p.Stage = core.PkgFailed, d.Stage
				p.Ended = e.Time
				if d.OK {
					p.Verdict = core.PkgDone
				}
			}
		}
	}
	if st.Graph != nil {
		l.Graph = make(map[string][]string, len(st.Graph))
		for id, after := range st.Graph {
			on := make([]string, len(after)) // never null on disk
			for i, a := range after {
				on[i] = string(a)
			}
			l.Graph[string(id)] = on
		}
		l.markJoins()
	}
	for i := range l.Packages {
		p := &l.Packages[i]
		p.ReworkCost = reworkOf(costs[p.ID], p.Verdict)
		p.Type = plan.TypeOf(rf.Plan, p.ID)
	}
	l.Title = lineTitle(l, rf, evs)
	end := ended
	if end.IsZero() && len(evs) > 0 {
		end = evs[len(evs)-1].Time
	}
	for id, c := range ContainerTimesOf(evs, end) {
		if i, ok := idx[id]; ok {
			p := &l.Packages[i]
			p.ContainersWaited, p.ContainersUp, p.ContainersPeak = c.Waited, c.Up, c.Peak
		}
	}
	rows, _ := shapeOf(evs, st, end)
	_, l.MaxAtOnce = atOnce(rows)
	for _, r := range rows {
		var paused time.Duration
		for _, sp := range r.Spans {
			if sp.State == core.SpanPaused {
				paused += sp.End.Sub(sp.Start)
			}
		}
		if i, ok := idx[r.Pkg]; ok {
			l.Packages[i].Paused = paused
		}
	}
	return l
}

// lineTitle is the title of the run of line l (v2.28 INTERFACES §3): a land's and a test's from their packages,
// a plan run's from the plan frozen in its run.json. An empty rf and no events, for a line whose folder is
// gone, give what the line alone can tell.
func lineTitle(l HistoryLine, rf runFile, evs []core.Event) string {
	switch core.RunKind(l.Prefix) {
	case core.RunKindLand:
		var prs []int
		for _, p := range l.Packages {
			if n := core.LandNumber(p.ID); n > 0 {
				prs = append(prs, n)
			}
		}
		return title.Land(prs)
	case core.RunKindTest:
		var d core.TestStartedData
		for _, e := range evs {
			if e.Type == core.EvTestStarted {
				_ = e.Decode(&d) // one that does not decode leaves the packages below
			}
		}
		if len(d.Areas) == 0 {
			for _, p := range l.Packages {
				if core.IntegrationBatch(p.ID) == 0 {
					d.Areas = append(d.Areas, string(p.ID))
				}
			}
		}
		return title.Test(d.Areas, d.Where)
	}
	if core.RunKind(l.Prefix) == core.RunKindDeploy { // it has no plan; its package names the commit
		for _, p := range l.Packages {
			return "Deploy of " + strings.TrimPrefix(string(p.ID), core.DeployPrefix+"-")
		}
	}
	name, planTitle := l.Plan, ""
	if rf.PlanName != "" {
		name = rf.PlanName
	}
	if rf.Plan != nil {
		planTitle = rf.Plan.Title
	}
	return title.Plan(l.Project, name, planTitle)
}

// reworkOf is what the sessions that did not end a package cost: every one followed by another, and the last
// one when the package failed (v1.6 SPEC §6).
func reworkOf(costs []float64, verdict string) float64 {
	var c float64
	for i, v := range costs {
		if i < len(costs)-1 || verdict == core.PkgFailed {
			c += v
		}
	}
	return c
}

// reworkSessions is how many of a package's sessions did not end it, by the rule of reworkOf.
func reworkSessions(p *HistoryPkg) int {
	n := p.Sessions - 1
	if p.Verdict == core.PkgFailed {
		n++
	}
	return max(n, 0)
}

// keepMerged carries what gc learned about the run's pull request (Outcome.PRMerged, which no event holds)
// from an earlier line of the run to a line folded again from its folder.
func keepMerged(l *HistoryLine, old HistoryLine, ok bool) {
	if ok && old.Outcome.PRMerged && old.Outcome.PRURL != "" && old.Outcome.PRURL == l.Outcome.PRURL {
		l.Outcome.PRMerged = true
	}
}

// landMerges is the pull requests each land run merged, by repository: from the land runs' history lines.
func landMerges(lines []*HistoryLine) map[string]map[int]bool {
	out := map[string]map[int]bool{}
	for _, l := range lines {
		if core.RunKind(l.Prefix) != core.RunKindLand || l.Repo == "" {
			continue
		}
		for _, p := range l.Packages {
			n := core.LandNumber(p.ID)
			if n == 0 || (!p.Merged && p.Verdict != core.PkgMerged) {
				continue
			}
			if out[l.Repo] == nil {
				out[l.Repo] = map[int]bool{}
			}
			out[l.Repo][n] = true
		}
	}
	return out
}

// prNumber is the number of a pull request from its address (".../pull/12"), else 0.
func prNumber(url string) int {
	i := strings.LastIndex(url, "/pull/")
	if i < 0 {
		return 0
	}
	return core.LandNumber(core.PackageID("pr-" + strings.TrimRight(url[i+len("/pull/"):], "/")))
}

// markLandMerges sets Outcome.PRMerged on every plan run whose pull request a land run of the same repository
// merged (INTERFACES §7). It returns the lines it changed. A land's land.merged is the record, so the mark
// survives a reindex for as long as the land run's folder or history line does.
func markLandMerges(lines []*HistoryLine) []*HistoryLine {
	merged := landMerges(lines)
	if len(merged) == 0 {
		return nil
	}
	var changed []*HistoryLine
	for _, l := range lines {
		if l.Outcome.PRMerged || l.Outcome.PRURL == "" || core.RunKind(l.Prefix) == core.RunKindLand {
			continue
		}
		if n := prNumber(l.Outcome.PRURL); n > 0 && merged[l.Repo][n] {
			l.Outcome.PRMerged = true
			changed = append(changed, l)
		}
	}
	return changed
}

// recordLandMerge writes again, merged, the history line of every plan run of repo whose pull request is
// number (a land run emitted land.merged for it). Nothing is written when no such run is known.
func (s *Store) recordLandMerge(repo string, number int) error {
	if repo == "" || number < 1 {
		return nil
	}
	h, err := s.readHistory()
	if err != nil {
		return err
	}
	all, err := s.entries() // already marked from the land's events; history.jsonl may not be yet
	if err != nil {
		return err
	}
	var lines []HistoryLine
	for _, e := range all {
		l := e.HistoryLine
		if l.Repo != repo || core.RunKind(l.Prefix) == core.RunKindLand || prNumber(l.Outcome.PRURL) != number {
			continue
		}
		if old, ok := h.byID[l.ID]; ok && old.Outcome.PRMerged {
			continue
		}
		l.Outcome.PRMerged = true
		lines = append(lines, l)
	}
	return s.appendHistory(lines...)
}

// addRow adds count calls of total time and the longest max to a duration row.
func addRow(r core.DurRow, key string, count int, total, max time.Duration) core.DurRow {
	r.Key = key
	r.Count += count
	r.Total += total
	if max > r.Max {
		r.Max = max
	}
	return r
}

// current reports whether a run's history line still describes its folder: the last event of events.jsonl is
// the run.finished (or run.cancelled) the line was written for. Anything appended since (a resume) makes the folder the truth.
func current(dir string, l HistoryLine) bool {
	if l.Ended.IsZero() {
		return false
	}
	e, ok := lastEvent(filepath.Join(dir, "events.jsonl"))
	return ok && (e.Type == core.EvRunFinished || e.Type == core.EvRunCancelled) && e.Time.Equal(l.Ended)
}

// lastEvent decodes the last line of an event file, reading only its tail.
func lastEvent(path string) (core.Event, bool) {
	f, err := os.Open(path)
	if err != nil {
		return core.Event{}, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return core.Event{}, false
	}
	n := int64(64 << 10)
	if st.Size() < n {
		n = st.Size()
	}
	b := make([]byte, n)
	if _, err := f.ReadAt(b, st.Size()-n); err != nil && err != io.EOF {
		return core.Event{}, false
	}
	b = bytes.TrimRight(b, "\n")
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		b = b[i+1:]
	} else if n < st.Size() {
		return core.Event{}, false
	}
	var e core.Event
	if json.Unmarshal(b, &e) != nil {
		return core.Event{}, false
	}
	return e, true
}

// folder is a run folder found under projects/.
type folder struct{ id, project, dir string }

func (s *Store) folders() []folder {
	m, _ := filepath.Glob(filepath.Join(s.home, "projects", "*", "runs", "*"))
	sort.Strings(m)
	var out []folder
	for _, d := range m {
		if !isDir(d) {
			continue
		}
		out = append(out, folder{id: filepath.Base(d), project: filepath.Base(filepath.Dir(filepath.Dir(d))), dir: d})
	}
	return out
}

// entry is a run as the queries see it: its history line and its folder ("" once gc removed it).
type entry struct {
	HistoryLine
	dir string
}

// entries returns every run: those with a folder (from their current history line, or folded from their
// events) and those whose folder is gone (from their history line).
func (s *Store) entries() ([]entry, error) {
	h, err := s.readHistory()
	if err != nil {
		return nil, err
	}
	var out []entry
	seen := map[string]bool{}
	for _, f := range s.folders() {
		seen[f.id] = true
		if l, ok := h.byID[f.id]; ok && current(f.dir, l) {
			l.Read = l.Read || exists(filepath.Join(f.dir, readMarker))
			out = append(out, entry{l, f.dir})
			continue
		}
		l, err := s.lineOfFolder(f.dir)
		if err != nil {
			s.opt.Logger.Warn("skipping a run folder that cannot be read", "dir", f.dir, "err", err)
			if hl, ok := h.byID[f.id]; ok {
				out = append(out, entry{hl, f.dir})
			}
			continue
		}
		old, ok := h.byID[l.ID]
		keepMerged(&l, old, ok)
		out = append(out, entry{l, f.dir})
	}
	for _, id := range h.order {
		if !seen[id] {
			out = append(out, entry{h.byID[id], ""})
		}
	}
	ptrs := make([]*HistoryLine, len(out))
	for i := range out {
		if out[i].Kind == "" { // a line written before v1.4
			out[i].Kind = core.RunKind(out[i].Prefix)
		}
		if out[i].Title == "" { // a line written before v2.28
			var rf runFile
			if out[i].dir != "" {
				rf, _ = readRunFile(out[i].dir) // unreadable: the line alone gives a title
			}
			out[i].Title = lineTitle(out[i].HistoryLine, rf, nil)
		}
		ptrs[i] = &out[i].HistoryLine
	}
	markLandMerges(ptrs)
	return out, nil
}

// selected returns the runs of the filter, newest first. A run is in the times of the filter (Since and Until,
// From and To) by its start. Package terms (model, effort, pkg, class) leave out the packages they do not
// select, in the entries returned.
func (s *Store) selected(f core.RunFilter) ([]entry, error) {
	all, err := s.entries()
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	m := newMatcher(f)
	var out []entry
	for _, e := range all {
		if !startIn(e.Started, f) {
			continue
		}
		if e, ok := m.apply(e); ok {
			out = append(out, e)
		}
	}
	newestFirst(out)
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	return out, nil
}

// startIn reports whether a run's start is within the times of the filter.
func startIn(t time.Time, f core.RunFilter) bool {
	return (f.Since.IsZero() || !t.Before(f.Since)) && (f.Until.IsZero() || t.Before(f.Until)) &&
		(f.From.IsZero() || !t.Before(f.From)) && (f.To.IsZero() || t.Before(f.To))
}

// newestFirst sorts runs by start, newest first, then by id.
func newestFirst(es []entry) {
	sort.SliceStable(es, func(i, j int) bool {
		if !es[i].Started.Equal(es[j].Started) {
			return es[i].Started.After(es[j].Started)
		}
		return es[i].ID > es[j].ID
	})
}

// Runs lists the run history, newest first. The runs whose folders gc removed stay, from history.jsonl.
func (s *Store) Runs(f core.RunFilter) ([]core.RunSummary, error) {
	es, err := s.selected(f)
	if err != nil {
		return nil, err
	}
	out := make([]core.RunSummary, len(es))
	for i, e := range es {
		out[i] = e.RunSummary
	}
	return out, nil
}

// readMarker is the file in a run folder that keeps MarkRead's time.
const readMarker = "read"

// MarkRead records that the run's report was read: the read file in its folder, or, once the folder is gone,
// a new history line. With Options.Transcripts "read", marking an ended run read removes its session files at
// once (Options.PurgeTranscripts); a run still going keeps them until GC sees it ended.
func (s *Store) MarkRead(id string) error {
	if dir, _ := s.findRun(id); dir != "" {
		p := filepath.Join(dir, readMarker)
		if exists(p) {
			return nil
		}
		now := s.opt.Clock.Now().UTC()
		if err := writeFileSync(p, []byte(now.Format(time.RFC3339Nano)+"\n")); err != nil {
			return fmt.Errorf("mark run %s read: %w", id, err)
		}
		s.purgeTranscripts(id)
		return nil
	}
	h, err := s.readHistory()
	if err != nil {
		return fmt.Errorf("mark run %s read: %w", id, err)
	}
	l, ok := h.byID[id]
	if !ok || strings.ContainsAny(id, `/\`) {
		return fmt.Errorf("mark run read: run %s is unknown; see `wavego status --all`", id)
	}
	if l.Read {
		return nil
	}
	l.Read = true
	if err := s.appendHistory(l); err != nil {
		return fmt.Errorf("mark run %s read: %w", id, err)
	}
	return nil
}

// Reindex rebuilds history.jsonl and projects.json from the run folders: every run with a folder gets a line
// folded from its events; the lines of runs whose folders are gone stay. It returns the number of folders.
func (s *Store) Reindex() (int, error) {
	unlock, err := s.lock()
	if err != nil {
		return 0, err
	}
	defer unlock()
	h, err := s.readHistory()
	if err != nil {
		return 0, err
	}
	projects := s.readProjects()
	var lines []HistoryLine
	seen := map[string]bool{}
	n := 0
	for _, f := range s.folders() {
		l, err := s.lineOfFolder(f.dir)
		if err != nil {
			s.opt.Logger.Warn("skipping a run folder that cannot be read", "dir", f.dir, "err", err)
			continue
		}
		old, ok := h.byID[l.ID]
		keepMerged(&l, old, ok)
		seen[l.ID] = true
		lines = append(lines, l)
		n++
	}
	for _, id := range h.order {
		if !seen[id] {
			lines = append(lines, h.byID[id])
		}
	}
	sort.SliceStable(lines, func(i, j int) bool {
		if !lines[i].Started.Equal(lines[j].Started) {
			return lines[i].Started.Before(lines[j].Started)
		}
		return lines[i].ID < lines[j].ID
	})
	ptrs := make([]*HistoryLine, len(lines))
	for i := range lines {
		if lines[i].Kind == "" {
			lines[i].Kind = core.RunKind(lines[i].Prefix)
		}
		ptrs[i] = &lines[i]
	}
	markLandMerges(ptrs)
	var buf []byte
	for _, l := range lines {
		b, err := json.Marshal(l)
		if err != nil {
			return n, fmt.Errorf("reindex %s: %w", l.ID, err)
		}
		buf = append(append(buf, b...), '\n')
		if l.Project != "" && l.Repo != "" {
			if _, taken := projects[l.Project]; !taken {
				if _, known := nameOf(projects, l.Repo); !known {
					projects[l.Project] = l.Repo
				}
			}
		}
	}
	if err := s.replaceFile(s.historyPath(), buf); err != nil {
		return n, fmt.Errorf("reindex: write %s: %w", historyFile, err)
	}
	if err := s.writeProjects(projects); err != nil {
		return n, fmt.Errorf("reindex: write projects.json: %w", err)
	}
	return n, nil
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }
