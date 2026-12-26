package cli

import (
	"cmp"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/mem"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
)

func newQueueCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "queue",
		Short: "Show what runs, what waits, and why",
		Args:  usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return core.UsageErr(err)
			}
			probe := mem.NewProbe()
			q, err := queue.Open(cfg.Home, cfg.Memory, probe)
			if err != nil {
				return err
			}
			defer q.Close()
			leases, err := q.Snapshot()
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if until, reason, ok := q.Paused(); ok {
				printPause(w, until, reason, time.Now())
			}
			use := containerUse(q, leases)
			if err := printQueue(w, cfg, probe, leases, use, sharedLeases(cfg.Home, leases), time.Now()); err != nil {
				return err
			}
			rows, err := q.Estimates()
			if err != nil {
				return err
			}
			return printEstimates(w, rows)
		},
	}
	return cmd
}

// printPause writes the line that says no session starts on this machine before until.
func printPause(w io.Writer, until time.Time, reason string, now time.Time) {
	fmt.Fprintf(w, "paused until %s (in %s): %s; no session starts before then\n",
		until.Local().Format(time.RFC3339), max(until.Sub(now), 0).Round(time.Second), reason)
}

// containerUse is what the containers of this machine use; from the leases and their estimates when the queue cannot say.
func containerUse(q core.Queue, leases []core.Lease) core.ContainerUse {
	if cq, ok := queue.ContainersOf(q); ok {
		if use, err := cq.Containers(); err == nil {
			return use
		}
	}
	var use core.ContainerUse
	for _, l := range leases {
		switch {
		case l.Kind != core.KindContainers:
		case l.State == queue.StateRunning:
			use.Stacks++
			use.Bytes += l.Estimate
		default:
			use.Waiting++
		}
	}
	return use
}

// sharedLeases says of each container lease that holds a run's shared services who uses them, by its id: "shared by 7
// packages of <run>" (v2.35 SPEC H5).
func sharedLeases(home string, leases []core.Lease) map[string]string {
	out := map[string]string{}
	var st core.Store
	for _, l := range leases {
		if l.Kind != core.KindContainers || l.RunID == "" {
			continue
		}
		if st == nil {
			var err error
			if st, err = store.Open(home); err != nil {
				return out
			}
			defer st.Close()
		}
		dir := ""
		if r, err := st.OpenRun(l.RunID); err == nil {
			dir = r.Dir()
		}
		if text := report.SharedLeaseText(l, dir); text != "" {
			out[l.ID] = text
		}
	}
	return out
}

// printQueue writes the machine's memory and its containers, then the running sessions, the waiting ones with their
// reasons, and the stacks, up and waited for (v2.34 SPEC C6). Without a stack nothing is said of containers. shared
// is what sharedLeases gives: the package column of those leases.
func printQueue(w io.Writer, all config.Config, probe core.MemProbe, leases []core.Lease, use core.ContainerUse, shared map[string]string, now time.Time) error {
	cfg := all.Memory
	stackPkg := func(l core.Lease) string { return cmp.Or(shared[l.ID], leasePkg(l)) }
	maxSess := cfg.MaxSessions
	if maxSess <= 0 {
		maxSess = queue.DefaultMaxSess
	}
	var running, waiting, stacks, stacksWaiting []core.Lease
	for _, l := range leases {
		switch run := l.State == queue.StateRunning; {
		case run && l.Kind == core.KindContainers:
			stacks = append(stacks, l)
		case l.Kind == core.KindContainers:
			stacksWaiting = append(stacksWaiting, l)
		case run:
			running = append(running, l)
		default:
			waiting = append(waiting, l)
		}
	}
	avail, aerr := probe.Available()
	total, terr := probe.Total()
	if aerr == nil && terr == nil {
		fmt.Fprintf(w, "memory: %s available of %s, %s reserve; sessions: %d running of %d at most\n",
			config.FormatSize(avail), config.FormatSize(total), config.FormatSize(cfg.Reserve), len(running), maxSess)
	} else {
		fmt.Fprintf(w, "memory: unknown (%v); sessions: %d running of %d at most\n", firstErr(aerr, terr), len(running), maxSess)
	}
	if len(stacks)+len(stacksWaiting) > 0 {
		size, most := "0", ""
		if use.Bytes > 0 {
			size = config.FormatSize(use.Bytes)
		}
		if n := all.Containers.Max; n > 0 {
			most = fmt.Sprintf(" of %d at most", n)
		}
		fmt.Fprintf(w, "containers: %s%s, %s, %d waiting\n", stackCount(use.Stacks), most, size, use.Waiting)
	}
	if len(leases) == 0 {
		fmt.Fprintln(w, "nothing runs or waits")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if len(running) > 0 {
		fmt.Fprintf(tw, "\nRUNNING (%d)\n", len(running))
		fmt.Fprintln(tw, "LEASE\tRUN\tPROJECT\tPACKAGE\tKIND\tSERVICES\tCLASS\tESTIMATE\tPID\tFOR")
		for _, l := range running {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\n", l.ID, l.RunID, l.Project, leasePkg(l), l.Kind,
				classServices(l.Class), className(l.Class), config.FormatSize(l.Estimate), l.OwnerPID, since(now, l.StartedAt))
		}
	}
	if len(waiting) > 0 {
		fmt.Fprintf(tw, "\nWAITING (%d, first come first served)\n", len(waiting))
		fmt.Fprintln(tw, "LEASE\tRUN\tPROJECT\tPACKAGE\tKIND\tSERVICES\tCLASS\tESTIMATE\tPID\tWAITED\tWHY")
		for _, l := range waiting {
			why := l.Reason
			if why == "" {
				why = "not tried yet"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\t%s\t%s\n", l.ID, l.RunID, l.Project, leasePkg(l), l.Kind,
				classServices(l.Class), className(l.Class), config.FormatSize(l.Estimate), l.OwnerPID, since(now, l.EnqueuedAt), why)
		}
	}
	if len(stacks) > 0 {
		fmt.Fprintf(tw, "\nCONTAINERS (%d)\n", len(stacks))
		fmt.Fprintln(tw, "LEASE\tRUN\tPROJECT\tPACKAGE\tSERVICES\tESTIMATE\tUP\tSTATE")
		for _, l := range stacks {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", l.ID, l.RunID, l.Project, stackPkg(l),
				classServices(l.Class), config.FormatSize(l.Estimate), since(now, l.StartedAt), stackState(l, shared[l.ID] != "", now))
		}
	}
	if len(stacksWaiting) > 0 {
		fmt.Fprintf(tw, "\nWAITING FOR CONTAINERS (%d, before the sessions)\n", len(stacksWaiting))
		fmt.Fprintln(tw, "PLACE\tLEASE\tRUN\tPROJECT\tPACKAGE\tSERVICES\tESTIMATE\tWAITED\tWHY")
		for i, l := range stacksWaiting {
			why := l.Reason
			if why == "" {
				why = "not tried yet"
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", i+1, l.ID, l.RunID, l.Project, stackPkg(l),
				classServices(l.Class), config.FormatSize(l.Estimate), since(now, l.EnqueuedAt), why)
		}
	}
	return tw.Flush()
}

func stackCount(n int) string {
	if n == 1 {
		return "1 stack"
	}
	return fmt.Sprintf("%d stacks", n)
}

// stackState is what a stack that is up does: "testing" while a check uses it, else since when it is idle and until
// when it is held. Shared services are "up": no one check has them.
func stackState(l core.Lease, shared bool, now time.Time) string {
	if l.Idle.IsZero() {
		if shared {
			return "up"
		}
		return "testing"
	}
	s := "idle for " + since(now, l.Idle)
	if l.HoldUntil.After(now) {
		s += ", held for " + since(l.HoldUntil, now) + " more"
	}
	return s
}

// printEstimates writes the estimate the next session of each project and kind would get, where it comes
// from, and the peaks it learned from, newest last.
func printEstimates(w io.Writer, rows []core.EstimateRow) error {
	if len(rows) == 0 {
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintf(tw, "\nESTIMATES (the next session of each; a plan's # mem: comes first)\n")
	fmt.Fprintln(tw, "PROJECT\tKIND\tSERVICES\tCLASS\tESTIMATE\tSOURCE\tLAST PEAKS")
	for _, r := range rows {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.Project, r.Kind, classServices(r.Class), className(r.Class),
			config.FormatSize(r.Estimate), estimateSource(r), peaksText(r.Peaks))
	}
	return tw.Flush()
}

// leasePkg is the package column of a lease: "ticket plan #<n>" for a ticket's planning session (v2.9 SPEC Q3).
func leasePkg(l core.Lease) string {
	if l.Kind == core.KindTicketPlan {
		return core.TicketPlanLabel(l.Pkg)
	}
	if l.Kind == core.KindProgress {
		return core.ProgressLabel
	}
	return string(l.Pkg)
}

// className reads a lease's or row's class, "" as "stack" (v1.4 SPEC §6).
func className(class string) string {
	if class == "" {
		return core.ClassStack
	}
	return class
}

// classServices is what a class allows: "none" for bare, "all" for stack, else the names of svc:<names>.
func classServices(class string) string {
	switch c := className(class); {
	case c == core.ClassBare:
		return core.ServicesNone
	case strings.HasPrefix(c, core.ClassSvc):
		return strings.TrimPrefix(c, core.ClassSvc)
	}
	return core.ServicesAll
}

// estimateSource says where an estimate comes from: "learned from N sessions" or "default".
func estimateSource(r core.EstimateRow) string {
	if r.Source != core.EstimateLearned && className(r.Class) == core.ClassBare {
		return "default (memory.bare_estimate)"
	}
	if r.Source == core.EstimateLearned {
		if r.Kind == core.KindContainers {
			return "learned from " + stackCount(len(r.Peaks))
		}
		if len(r.Peaks) == 1 {
			return "learned from 1 session"
		}
		return fmt.Sprintf("learned from %d sessions", len(r.Peaks))
	}
	return r.Source
}

func peaksText(peaks []int64) string {
	if len(peaks) == 0 {
		return "-"
	}
	out := make([]string, len(peaks))
	for i, p := range peaks {
		out[i] = config.FormatSize(p)
	}
	return strings.Join(out, " ")
}

func since(now, t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return max(now.Sub(t), 0).Round(time.Second).String()
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}
