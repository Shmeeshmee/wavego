package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/term"
)

// The seams of `wavego watch`; tests replace them.
var (
	// watchLive tells whether the output is a terminal to redraw in place.
	watchLive = func(w io.Writer) bool {
		f, ok := w.(*os.File)
		return ok && term.IsTerminal(f)
	}
	// watchWidth is the width of the output in columns: the terminal's, else 80.
	watchWidth = func(w io.Writer) int {
		if f, ok := w.(*os.File); ok {
			cols, _ := term.Size(f)
			return cols
		}
		return term.DefaultCols
	}
	// watchKeys is where "q" is read from.
	watchKeys = func() io.Reader { return os.Stdin }
	// watchForecast is the forecast of a running run.
	watchForecast = func(st *store.Store, id string) (core.Forecast, error) { return st.Query().Forecast(id) }
	// watchQueue reads the machine's queue, without opening anything for writing.
	watchQueue = readWatchQueue
)

func newWatchCmd() *cobra.Command {
	var once bool
	var every time.Duration
	cmd := &cobra.Command{
		Use:   "watch [<plan>|<run-id>] [--once] [--every 2s]",
		Short: "A live view of the runs going and waiting, in the terminal",
		Long: "watch shows the runs going and waiting (or one run, by run id or plan folder): per run its status,\n" +
			"batch, cost so far and forecast; per package its state, time, current tool, tokens and memory; below,\n" +
			"why sessions wait in the queue. It redraws every 2 seconds (--every) until q or Ctrl-C. When the\n" +
			"output is not a terminal, or with --once, it prints one plain snapshot; with no run going or waiting it\n" +
			"prints one sentence and ends. It starts and changes nothing.",
		Args: usageArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if every <= 0 {
				return core.UsageErr(fmt.Errorf("--every %s: give a time of more than 0s, such as 2s", every))
			}
			st, err := textStore()
			if err != nil {
				return err
			}
			defer st.Close()
			var one core.Run
			if len(args) == 1 {
				if one, err = resolveTextRun(st, args[0]); err != nil {
					return err
				}
			}
			out := cmd.OutOrStdout()
			screen := func(color bool) string { return watchScreen(loadWatch(st, one), watchWidth(out), color) }
			// With nothing going or waiting, a terminal gets the one sentence and the command ends (SPEC §8).
			if once || !watchLive(out) || (one == nil && watchEmpty(loadWatch(st, nil))) {
				_, err := io.WriteString(out, screen(false))
				return err
			}
			color := os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
			return watchLoop(cmd.Context(), out, watchKeys(), every, func() string { return screen(color) })
		},
	}
	cmd.Flags().BoolVar(&once, "once", false, "print one plain snapshot and end")
	cmd.Flags().DurationVar(&every, "every", 2*time.Second, "how often the screen is redrawn")
	return cmd
}

// watchLoop redraws in place every interval until q or Ctrl-C (an interrupt or the context's end). The
// keyboard is put in a mode that hands over each key; it is put back on the way out.
func watchLoop(ctx context.Context, out io.Writer, keys io.Reader, every time.Duration, draw func() string) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	if f, ok := keys.(*os.File); ok {
		if restore, err := term.Raw(f); err == nil {
			defer restore()
		}
	}
	quit := make(chan struct{})
	go readQuit(keys, quit)
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		if _, err := io.WriteString(out, term.ClearScreen+draw()); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-quit:
			return nil
		case <-tick.C:
		}
	}
}

// readQuit closes quit at the first q (or Ctrl-C typed as a key); at the end of the input it stops reading
// and leaves the loop running.
func readQuit(r io.Reader, quit chan<- struct{}) {
	if r == nil {
		return
	}
	b := make([]byte, 64)
	for {
		n, err := r.Read(b)
		for _, c := range b[:n] {
			if c == 'q' || c == 'Q' || c == 3 {
				close(quit)
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// watchSnap is everything one screen of `wavego watch` shows.
type watchSnap struct {
	Now   time.Time
	Runs  []watchRun
	Notes []string // runs that could not be read
	Queue watchQueueState
}

// watchRun is one run of the screen.
type watchRun struct {
	View *report.View
	// Forecast is the run's forecast while it runs or drains; nil otherwise. ForecastErr says why it failed.
	Forecast    *core.Forecast
	ForecastErr string
}

// watchQueueState is what the machine's queue says: its pause and the sessions that wait.
type watchQueueState struct {
	Paused      bool
	Until       time.Time
	PauseReason string
	Waiting     []core.Lease // queued leases, oldest first
}

// loadWatch reads what the screen shows: one run, or every run going or waiting (as `wavego status` reads
// them), their forecasts and the queue.
func loadWatch(st *store.Store, one core.Run) watchSnap {
	s := watchSnap{Now: textNow()}
	add := func(r core.Run) {
		v, err := report.Load(r)
		if err != nil {
			s.Notes = append(s.Notes, err.Error())
			return
		}
		if one == nil && !v.Active() {
			return
		}
		landAddresses(st, v)
		wr := watchRun{View: v}
		if v.Active() && (v.State.Status == core.RunRunning || v.State.Status == core.RunDraining) {
			f, err := watchForecast(st, v.ID)
			if err != nil {
				wr.ForecastErr = err.Error()
			} else {
				wr.Forecast = &f
			}
		}
		s.Runs = append(s.Runs, wr)
	}
	if one != nil {
		add(one)
	} else if runs, err := st.Runs(core.RunFilter{}); err != nil {
		s.Notes = append(s.Notes, err.Error())
	} else {
		for _, rs := range runs {
			recent := !rs.Ended.IsZero() && s.Now.Sub(rs.Ended) < endGrace
			if !going(rs.Status) && !recent {
				continue
			}
			r, err := st.OpenRun(rs.ID)
			if err != nil {
				s.Notes = append(s.Notes, fmt.Sprintf("run %s: %v", rs.ID, err))
				continue
			}
			add(r)
		}
	}
	s.Queue = watchQueue(s.Now)
	return s
}

// readWatchQueue reads queue.json of $WAVEGO_HOME for its pause and the leases that wait. It only reads the
// file (the queue itself would open its lock for writing and could tidy the file); a queue that cannot be
// read shows nothing.
func readWatchQueue(now time.Time) watchQueueState {
	cfg, err := config.Load()
	if err != nil {
		return watchQueueState{}
	}
	b, err := os.ReadFile(filepath.Join(cfg.Home, queue.FileName))
	if err != nil {
		return watchQueueState{}
	}
	var f struct {
		Leases []core.Lease `json:"leases"`
		Pause  *struct {
			Until  time.Time `json:"until"`
			Reason string    `json:"reason"`
		} `json:"pause"`
	}
	if json.Unmarshal(b, &f) != nil {
		return watchQueueState{}
	}
	var q watchQueueState
	if f.Pause != nil && f.Pause.Until.After(now) {
		q.Paused, q.Until, q.PauseReason = true, f.Pause.Until, f.Pause.Reason
	}
	q.Waiting = queue.Waiting(f.Leases)
	return q
}

// noRunText is the whole screen when no run is going or waiting.
const noRunText = "No run is going or waiting; `wavego status --all` lists every run.\n"

// watchEmpty tells whether a snapshot has nothing to show: no run, no note, no pause and nobody waiting.
func watchEmpty(s watchSnap) bool {
	return len(s.Runs) == 0 && len(s.Notes) == 0 && !s.Queue.Paused && len(s.Queue.Waiting) == 0
}

// watchScreen builds the screen of `wavego watch` from a snapshot, for a width in columns, with or without
// colour. No line is longer than width: the package table drops columns from the right to fit, and other
// lines are cut.
func watchScreen(s watchSnap, width int, color bool) string {
	if width < 20 {
		width = 20
	}
	if watchEmpty(s) {
		return term.Cut(strings.TrimSuffix(noRunText, "\n"), width) + "\n"
	}
	var lines []string
	text := func(l, colour string) { lines = append(lines, term.Paint(term.Cut(l, width), colour, color)) }
	if len(s.Runs) == 0 {
		text("No run is going or waiting.", "")
	}
	for i, r := range s.Runs {
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, runLines(r, s.Now, width, color)...)
	}
	for _, n := range s.Notes {
		text(n, term.Red)
	}
	lines = append(lines, "")
	lines = append(lines, queueLines(s.Queue, s.Now, width, color)...)
	return strings.Join(lines, "\n") + "\n"
}

// runLines are a run's header, status, forecast and package table.
func runLines(r watchRun, now time.Time, width int, color bool) []string {
	v, s := r.View, r.View.State
	var lines []string
	text := func(l, colour string) { lines = append(lines, term.Paint(term.Cut(l, width), colour, color)) }
	head := "run " + v.ID + "  " + orDash(s.Project)
	if v.IsLand() {
		head += "  land"
	} else if s.Feature != "" {
		head += "  " + s.Feature
	}
	text(head, term.Bold)

	status := report.StatusLine(s)
	took := "took"
	if v.Active() {
		took = "running for"
	}
	cost := report.Cost(s.Usage().CostUSD)
	if s.Budget > 0 {
		cost += " of " + report.Cost(s.Budget) + " cap"
	}
	line := fmt.Sprintf("status %s  %s  cost %s  %s %s", status, batchOf(s), cost, took, report.Dur(v.Took(now)))
	if cut := term.Cut(line, width); cut == line && color {
		lines = append(lines, strings.Replace(line, status, term.Paint(status, stateColour(s.Status), true), 1))
	} else {
		lines = append(lines, cut)
	}
	if s.After != "" && s.Status == core.RunWaiting {
		text("waits for run "+s.After+", then branch "+orDash(s.AfterBranch), term.Yellow)
	}
	if f := forecastText(r, now); f != "" {
		text(f, "")
	}
	lines = append(lines, "")
	return append(lines, packageTable(v, now, width, color)...)
}

// batchOf is "batch 2 of 3": the first batch not done, of all; for a graph run "2 of 6 packages merged".
func batchOf(s core.RunState) string {
	if len(s.Batches) == 0 {
		return "no batch yet"
	}
	if m := report.MergedText(s); m != "" {
		return m
	}
	n := s.Batches[len(s.Batches)-1].N
	for _, b := range s.Batches {
		if b.Status != "done" {
			n = b.N
			break
		}
	}
	return fmt.Sprintf("batch %d of %d", n, len(s.Batches))
}

// forecastText is the run's forecast line, or "" for a run that neither runs nor waits.
func forecastText(r watchRun, now time.Time) string {
	s := r.View.State
	switch {
	case !r.View.Active():
		return ""
	case s.Status == core.RunWaiting:
		return "forecast: none while the run waits"
	}
	if reason, ok := report.QuestionsForecast(s); ok {
		return "forecast: none; " + reason
	}
	switch {
	case r.ForecastErr != "":
		return "forecast: none; " + r.ForecastErr
	case r.Forecast == nil:
		return ""
	}
	f := r.Forecast
	if f.Basis <= 0 || f.Finish.IsZero() {
		reason := f.Reason
		if reason == "" {
			reason = "no finished package of this project to go by yet"
		}
		return "forecast: none; " + reason
	}
	line := fmt.Sprintf("forecast: done about %s (%s to %s), %s in all (%s to %s), from %d past packages",
		clock(f.Finish, now), clock(f.FinishLow, now), clock(f.FinishHigh, now),
		report.Cost(f.Cost), report.Cost(f.CostLow), report.Cost(f.CostHigh), f.Basis)
	if f.Overdue {
		line += "; overdue"
	}
	return line
}

// clock is a time of day in UTC, with its date when it is not today's.
func clock(t, now time.Time) string {
	if t.IsZero() {
		return "-"
	}
	t, now = t.UTC(), now.UTC()
	if t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return t.Format("15:04Z")
	}
	return t.Format("Jan 2 15:04Z")
}

// stateColour is the colour of a run's or a package's state.
func stateColour(state string) string {
	switch state {
	case core.PkgRunning, core.RunDraining:
		return term.Cyan
	case core.PkgDone, core.PkgMerged, core.RunFinished:
		return term.Green
	case core.PkgFailed, core.PkgInterrupted, core.RunStopped, core.RunCancelled:
		return term.Red
	case core.PkgQueued, core.PkgWaiting, core.PkgHeld:
		return term.Yellow
	case core.PkgPending, core.PkgLeft:
		return term.Dim
	}
	return ""
}

// The TOOL column is at most width - toolRoom wide, never capped below toolCap: on a narrow screen the
// columns right of it are dropped first, then it shrinks, down to toolMin, before it is dropped too.
const (
	toolMin  = 12
	toolCap  = 40
	toolRoom = 60
)

// packageTable is one row per package (and per integration under way): batch, package, state, time, current
// tool, tokens and peak memory. In a graph run the tool column of a package without a session says what it waits
// on or that it waits for its merge, and how many it holds up; that of a join says why it started.
func packageTable(v *report.View, now time.Time, width int, color bool) []string {
	tools := currentTools(v.Events)
	head := []string{"BATCH", "PACKAGE", "STATE", "TIME", "TOOL", "TOKENS", "MEMORY"}
	const toolCol, stateCol = 4, 2
	var rows [][]string
	holds := report.HoldsUp(v.State)
	for _, b := range v.State.Batches {
		for _, p := range b.Packages {
			tool := "-"
			if wait := report.ContainersNote(p, now); wait != "" && p.Containers.State == core.ContainersWaiting && v.Active() {
				tool = wait // the tool under way is the check that waits
			} else if p.Status == core.PkgRunning && tools[p.ID] != "" {
				tool = tools[p.ID]
			} else if note := report.GraphNote(v.State, p, holds); note != "" {
				tool = note
			}
			rows = append(rows, []string{fmt.Sprint(b.N), string(p.ID), p.Status, report.Dur(pkgTime(p, now)), tool,
				report.Tokens(p.Session.Usage.Total()), report.Bytes(p.Session.PeakBytes)})
		}
		for _, j := range b.Joins {
			id, state := core.JoinPkg(j.K), report.JoinResult(j, v.Active())
			tool := report.JoinWhy(j.Why)
			if state == core.PkgRunning && tools[id] != "" {
				tool = tools[id]
			}
			rows = append(rows, []string{fmt.Sprint(b.N), report.SessionName(v.State, id), state, report.Dur(j.Session.Total(now)), tool,
				report.Tokens(j.Session.Usage.Total()), report.Bytes(j.Session.PeakBytes)})
		}
		if b.Status == "integrating" || b.Integration != nil {
			in, state, took := core.SessionState{}, core.PkgRunning, "-"
			if b.Integration != nil {
				in, state, took = *b.Integration, core.PkgDone, report.Dur(b.Integration.Total(now))
			}
			if b.Status == "failed" {
				state = core.PkgFailed
			}
			id := core.IntegrationPkg(b.N)
			tool := "-"
			if state == core.PkgRunning && tools[id] != "" {
				tool = tools[id]
			}
			rows = append(rows, []string{fmt.Sprint(b.N), report.SessionName(v.State, id), state, took, tool,
				report.Tokens(in.Usage.Total()), report.Bytes(in.PeakBytes)})
		}
	}
	if len(rows) == 0 {
		return []string{term.Cut("No package has been queued yet.", width)}
	}
	w := make([]int, len(head))
	for i, h := range head {
		w[i] = term.Width(h)
	}
	for _, r := range rows {
		for i, c := range r {
			w[i] = max(w[i], term.Width(c))
		}
	}
	w[toolCol] = min(w[toolCol], max(toolCap, width-toolRoom))
	n := fitColumns(w, toolCol, width)
	format := func(cells []string, header bool) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			c := term.Cut(cells[i], w[i])
			if !header && i == stateCol && c == cells[i] {
				c = term.Paint(c, stateColour(c), color)
			}
			if i < n-1 {
				c = term.Pad(c, w[i]) + "  "
			}
			b.WriteString(c)
		}
		s := strings.TrimRight(b.String(), " ")
		if header {
			s = term.Paint(s, term.Bold, color)
		}
		return s
	}
	out := []string{format(head, true)}
	for _, r := range rows {
		out = append(out, format(r, false))
	}
	return out
}

// fitColumns returns how many columns, from the left, fit in width with two spaces between them, dropping
// columns from the right; the flex column is shrunk (w changes) rather than dropped while it can keep
// toolMin characters. The first column always stays, cut to the width.
func fitColumns(w []int, flex, width int) int {
	total := func(n int) int {
		t := 2 * (n - 1)
		for _, x := range w[:n] {
			t += x
		}
		return t
	}
	n := len(w)
	for n > 1 && total(n) > width {
		if n-1 == flex {
			if room := width - (total(n) - w[flex]); room >= toolMin {
				w[flex] = room
				return n
			}
		}
		n--
	}
	if n == 1 && w[0] > width {
		w[0] = width
	}
	return n
}

// currentTools is the tool each session has under way: the last tool.started not yet finished, as
// "Name: summary".
func currentTools(evs []core.Event) map[core.PackageID]string {
	type open struct{ id, text string }
	running := map[core.PackageID][]open{}
	for _, e := range evs {
		switch e.Type {
		case core.EvToolStarted:
			var d core.ToolStartedData
			if json.Unmarshal(e.Data, &d) != nil {
				continue
			}
			t := d.Name
			if d.Summary != "" {
				t += ": " + d.Summary
			}
			running[e.Pkg] = append(running[e.Pkg], open{d.ID, strings.Join(strings.Fields(t), " ")})
		case core.EvToolFinished:
			var d core.ToolFinishedData
			if json.Unmarshal(e.Data, &d) != nil {
				continue
			}
			l := running[e.Pkg]
			for i := len(l) - 1; i >= 0; i-- {
				if l[i].id == d.ID {
					running[e.Pkg] = append(l[:i:i], l[i+1:]...)
					break
				}
			}
		case core.EvSessionStarted, core.EvSessionExited:
			delete(running, e.Pkg)
		}
	}
	out := map[core.PackageID]string{}
	for id, l := range running {
		if len(l) > 0 {
			out[id] = l[len(l)-1].text
		}
	}
	return out
}

// queueLines are the queue's pause and why its sessions wait.
func queueLines(q watchQueueState, now time.Time, width int, color bool) []string {
	var lines []string
	text := func(l, colour string) { lines = append(lines, term.Paint(term.Cut(l, width), colour, color)) }
	if q.Paused {
		var b strings.Builder
		if err := report.WritePause(&b, q.Until, q.PauseReason, now); err == nil {
			text(strings.TrimSuffix(b.String(), "\n"), term.Yellow)
		}
	}
	var sessions, stacks []core.Lease
	for _, l := range q.Waiting {
		if l.Kind == core.KindContainers {
			stacks = append(stacks, l)
		} else {
			sessions = append(sessions, l)
		}
	}
	list := func(ls []core.Lease) {
		for _, l := range ls {
			why := l.Reason
			if why == "" {
				why = "waits its turn"
			}
			pkg := cmp.Or(string(l.Pkg), "shared services")
			if l.Pkg == queue.SharedPkg {
				pkg = "shared services"
			}
			line := fmt.Sprintf("  %s %s of run %s: %s", orDash(l.Project), pkg, l.RunID, why)
			if !l.EnqueuedAt.IsZero() && now.After(l.EnqueuedAt) {
				line += " (for " + report.Dur(now.Sub(l.EnqueuedAt)) + ")"
			}
			text(line, "")
		}
	}
	switch len(stacks) {
	case 0:
	case 1:
		text("queue: 1 check waits for containers:", "")
	default:
		text(fmt.Sprintf("queue: %d checks wait for containers:", len(stacks)), "")
	}
	list(stacks)
	switch len(sessions) {
	case 0:
		text("queue: no session waits for memory.", "")
		return lines
	case 1:
		text("queue: 1 session waits:", "")
	default:
		text(fmt.Sprintf("queue: %d sessions wait:", len(sessions)), "")
	}
	list(sessions)
	return lines
}

// pkgTime is how long a package took: the time of all its sessions, else its span, else so far.
func pkgTime(p core.PkgState, now time.Time) time.Duration {
	if p.Session.Duration > 0 || p.Session.Earlier > 0 {
		return p.Session.Total(now)
	}
	if p.StartedAt.IsZero() {
		return 0
	}
	end := p.EndedAt
	if end.IsZero() {
		end = now
	}
	if end.Before(p.StartedAt) {
		return 0
	}
	return end.Sub(p.StartedAt)
}

// orDash is s, or "-" when it is empty.
func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
