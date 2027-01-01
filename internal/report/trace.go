package report

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// span is one line of the timeline and what nests under it.
type span struct {
	label    string
	note     string
	start    time.Time
	dur      time.Duration
	closed   bool
	point    bool // an instant, such as a warning
	pkg      core.PackageID
	children []*span
}

func (s *span) add(c *span) *span {
	s.children = append(s.children, c)
	return c
}

func (s *span) close(at time.Time) {
	if !s.closed {
		s.closed = true
		if at.After(s.start) {
			s.dur = at.Sub(s.start)
		}
	}
}

// tracer folds events into the span tree: run > batch > package or integration > session > tool or check.
type tracer struct {
	root    *span
	batches map[int]*span
	pkgs    map[core.PackageID]*span
	session map[core.PackageID]*span
	tools   map[string]*span // by package and tool id
	graph   bool             // a graph run: its own sessions are "join <k>" and "finish"
}

func (t *tracer) batch(n int, at time.Time) *span {
	if n < 1 {
		return t.root
	}
	if b, ok := t.batches[n]; ok {
		return b
	}
	b := t.root.add(&span{label: fmt.Sprintf("batch %d", n), start: at})
	t.batches[n] = b
	return b
}

func (t *tracer) pkg(e core.Event) *span {
	if p, ok := t.pkgs[e.Pkg]; ok {
		return p
	}
	label := string(e.Pkg)
	if n := core.IntegrationBatch(e.Pkg); n > 0 {
		label = "integration"
		if e.Batch == 0 {
			e.Batch = n
		}
		if t.graph {
			label = finishName
		}
	} else if k, ok := core.JoinOf(e.Pkg); ok && t.graph {
		label = joinName(k)
	}
	p := t.batch(e.Batch, e.Time).add(&span{label: label, start: e.Time, pkg: e.Pkg})
	t.pkgs[e.Pkg] = p
	return p
}

// inner is where a package's tool or check goes: its current session, else the package.
func (t *tracer) inner(e core.Event) *span {
	if s, ok := t.session[e.Pkg]; ok {
		return s
	}
	return t.pkg(e)
}

func (t *tracer) apply(e core.Event) {
	switch e.Type {
	case core.EvRunStarted:
		var d core.RunStartedData
		if e.Decode(&d) == nil {
			t.graph = d.Graph != nil
		}
		if t.root.start.IsZero() {
			t.root.start = e.Time
		} else {
			t.root.closed = false
			t.root.add(&span{label: "resumed", start: e.Time, point: true})
		}
	case core.EvRunDraining, core.EvRunStopping:
		var d core.ByData
		_ = e.Decode(&d)
		t.root.add(&span{label: strings.TrimPrefix(e.Type, "run."), note: "by " + d.By, start: e.Time, point: true})
	case core.EvRunFinished:
		var d core.RunFinishedData
		_ = e.Decode(&d)
		t.root.note = d.Status
		if d.Reason != "" {
			t.root.note += ": " + d.Reason
		}
		t.root.close(e.Time)
	case core.EvBatchStarted:
		t.batch(e.Batch, e.Time)
	case core.EvBatchFinished:
		var d core.BatchFinishedData
		_ = e.Decode(&d)
		b := t.batch(e.Batch, e.Time)
		b.note = map[bool]string{true: "done", false: "failed"}[d.OK]
		b.close(e.Time)
	case core.EvPkgQueued:
		p := t.pkg(e)
		var d core.PkgQueuedData
		_ = e.Decode(&d)
		p.closed, p.note = false, "queued"
	case core.EvPkgAdmitted:
		var d core.PkgAdmittedData
		_ = e.Decode(&d)
		p := t.pkg(e)
		p.note = "waited " + waitText(time.Duration(d.WaitedMS)*time.Millisecond)
	case core.EvPkgWorktree:
		t.pkg(e)
	case core.EvSessionStarted:
		var d core.SessionStartedData
		_ = e.Decode(&d)
		p := t.pkg(e)
		label := "session"
		if d.Resumed {
			label = "session (resumed)"
		}
		note := strings.TrimSpace(strings.Join([]string{d.Model, d.Effort}, " "))
		t.session[e.Pkg] = p.add(&span{label: label, note: note, start: e.Time})
	case core.EvSessionExited:
		var d core.SessionExitedData
		_ = e.Decode(&d)
		s, ok := t.session[e.Pkg]
		if !ok {
			return
		}
		s.closed, s.dur = true, time.Duration(d.DurationMS)*time.Millisecond
		var bits []string
		if d.Turns > 0 {
			bits = append(bits, fmt.Sprintf("%d turns", d.Turns))
		}
		if d.Exit != 0 || d.Signal != "" {
			bits = append(bits, strings.TrimSpace(fmt.Sprintf("exit %d %s", d.Exit, d.Signal)))
		}
		if d.Timeout != "" {
			bits = append(bits, d.Timeout+" timeout")
		}
		if d.OOM {
			bits = append(bits, "out of memory")
		}
		if d.Error != "" {
			bits = append(bits, "error: "+d.Error)
		}
		if d.Usage.Total() == 0 && d.Usage.CostUSD == 0 {
			bits = append(bits, "$0.00, no usage recorded")
		} else {
			bits = append(bits, Tokens(d.Usage.Total())+" tokens", UsageCost(d.Usage))
		}
		s.note = strings.TrimSpace(s.note + "  " + strings.Join(bits, ", "))
		delete(t.session, e.Pkg)
	case core.EvToolStarted:
		var d core.ToolStartedData
		_ = e.Decode(&d)
		parent := t.inner(e)
		if d.ParentTool != "" {
			if p, ok := t.tools[string(e.Pkg)+"/"+d.ParentTool]; ok {
				parent = p
			}
		}
		t.tools[string(e.Pkg)+"/"+d.ID] = parent.add(&span{label: d.Name, note: d.Summary, start: e.Time})
	case core.EvToolFinished:
		var d core.ToolFinishedData
		_ = e.Decode(&d)
		s, ok := t.tools[string(e.Pkg)+"/"+d.ID]
		if !ok {
			return
		}
		s.closed, s.dur = true, time.Duration(d.DurationMS)*time.Millisecond
		if !d.OK {
			s.note = strings.TrimSpace(s.note + "  (error)")
		}
	case core.EvCheckFinished:
		var d core.CheckFinishedData
		_ = e.Decode(&d)
		dur := time.Duration(d.DurationMS) * time.Millisecond
		res := "ok"
		if !d.OK {
			res = fmt.Sprintf("FAILED exit %d, %s", d.Exit, d.Log)
		}
		t.inner(e).add(&span{label: "check " + d.Name, note: res, start: e.Time.Add(-dur), dur: dur, closed: true})
	case core.EvMemPeak:
		var d core.MemPeakData
		_ = e.Decode(&d)
		p := t.pkg(e)
		p.note = strings.TrimSpace(p.note + "  peak " + peakText(d.CgroupBytes+d.DockerBytes, d.CapHit))
	case core.EvMemKill:
		var d core.MemKillData
		_ = e.Decode(&d)
		t.inner(e).add(&span{label: "killed for memory", note: session.KilledText(d), start: e.Time, closed: true})
	case core.EvPkgFinalized:
		var d core.PkgFinalizedData
		_ = e.Decode(&d)
		p := t.pkg(e)
		res := d.Verdict
		if w := failedAt(d.Stage, d.Reason); w != "" {
			res += " at " + w
		} else if d.Commit != "" {
			res += " " + short(d.Commit)
		}
		p.note = strings.TrimSpace(res + "  " + p.note)
		p.close(e.Time)
	case core.EvIntegrationStarted:
		e.Pkg = core.IntegrationPkg(e.Batch)
		t.pkg(e).closed = false
	case core.EvIntegrationFinished:
		var d core.IntegrationFinishedData
		_ = e.Decode(&d)
		e.Pkg = core.IntegrationPkg(e.Batch)
		p := t.pkg(e)
		if d.OK {
			p.note = "ok " + short(d.Head)
		} else {
			p.note = "failed at " + failedAt(d.Stage, d.Reason)
		}
		p.close(e.Time)
	case core.EvPkgMerged:
		var d core.PkgMergedData
		_ = e.Decode(&d)
		t.pkg(e).add(&span{label: "merged", note: strings.TrimSpace(short(d.Head) + " by " + strings.Replace(d.By, "-", " ", 1)), start: e.Time, point: true})
	case core.EvJoinStarted:
		var d core.JoinStartedData
		_ = e.Decode(&d)
		p := t.pkg(e)
		p.closed, p.note = false, JoinWhy(d.Why)
	case core.EvJoinFinished:
		var d core.JoinFinishedData
		_ = e.Decode(&d)
		p := t.pkg(e)
		if d.OK {
			p.note = "ok " + short(d.Head)
		} else {
			p.note = "failed: " + d.Reason
		}
		p.close(e.Time)
	case core.EvMainStrays:
		var d core.MainStraysData
		_ = e.Decode(&d)
		t.batch(e.Batch, e.Time).add(&span{label: "strays", note: strings.Join(d.Files, ", "), start: e.Time, point: true})
	case core.EvPushDone:
		var d core.PushDoneData
		_ = e.Decode(&d)
		t.batch(e.Batch, e.Time).add(&span{label: "push", note: d.Branch + " " + short(d.Head), start: e.Time, point: true})
	case core.EvPROpened:
		var d core.PROpenedData
		_ = e.Decode(&d)
		t.batch(e.Batch, e.Time).add(&span{label: "pull request", note: d.URL + " (Copilot " + d.Copilot + ")", start: e.Time, point: true})
	case core.EvWarning:
		var d core.WarningData
		_ = e.Decode(&d)
		parent := t.root
		if e.Pkg != "" {
			parent = t.pkg(e)
		} else if e.Batch > 0 {
			parent = t.batch(e.Batch, e.Time)
		}
		parent.add(&span{label: "warning", note: d.Text, start: e.Time, point: true})
	}
}

func waitText(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	return Dur(d)
}

// WriteTrace prints the run as an indented timeline. Each line starts with its offset from the run's start;
// durations follow the labels, and spans still open say "running". With pkg set only that package's branch
// is printed.
func (v *View) WriteTrace(w io.Writer, pkg core.PackageID, now time.Time) error {
	t := &tracer{root: &span{label: "run " + v.ID}, batches: map[int]*span{}, pkgs: map[core.PackageID]*span{},
		session: map[core.PackageID]*span{}, tools: map[string]*span{}}
	for _, e := range v.Events {
		t.apply(e)
	}
	if t.root.start.IsZero() {
		t.root.start = v.Started
	}
	if pkg != "" {
		if _, ok := t.pkgs[pkg]; !ok {
			return fmt.Errorf("run %s has no package %s in its events; see `wavego status %s`", v.ID, pkg, v.ID)
		}
	}
	var b strings.Builder
	var walk func(s *span, depth int)
	walk = func(s *span, depth int) {
		if pkg != "" && depth == 1 && !containsPkg(s, pkg) {
			return
		}
		if pkg != "" && depth == 2 && s.pkg != pkg {
			return
		}
		off := offset(s.start.Sub(t.root.start))
		var dur string
		switch {
		case s.point:
			dur = ""
		case s.closed:
			dur = Dur(s.dur)
			if s.dur > 0 && s.dur < time.Second {
				dur = "<1s"
			}
		case t.root.closed:
			dur = "unfinished"
		default:
			d := now.Sub(s.start)
			dur = "running"
			if d > 0 {
				dur = "running " + Dur(d)
			}
		}
		line := strings.Repeat("  ", depth) + s.label
		if dur != "" {
			line += "  " + dur
		}
		if s.note != "" {
			line += "  " + s.note
		}
		fmt.Fprintf(&b, "%8s  %s\n", off, strings.TrimRight(line, " "))
		sort.SliceStable(s.children, func(i, j int) bool { return s.children[i].start.Before(s.children[j].start) })
		for _, c := range s.children {
			walk(c, depth+1)
		}
	}
	walk(t.root, 0)
	_, err := io.WriteString(w, b.String())
	return err
}

func containsPkg(s *span, pkg core.PackageID) bool {
	for _, c := range s.children {
		if c.pkg == pkg {
			return true
		}
	}
	return false
}

// offset formats the time since the run's start: "+0:04", "+1:02:03".
func offset(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	sec := int(d.Round(time.Second).Seconds())
	if sec >= 3600 {
		return fmt.Sprintf("+%d:%02d:%02d", sec/3600, sec/60%60, sec%60)
	}
	return fmt.Sprintf("+%d:%02d", sec/60, sec%60)
}
