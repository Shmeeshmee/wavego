package cli

import (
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
			if err := printQueue(w, cfg.Memory, probe, leases, time.Now()); err != nil {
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

// printQueue writes the machine's memory, then the running leases, then the waiting ones with their reasons.
func printQueue(w io.Writer, cfg config.Memory, probe core.MemProbe, leases []core.Lease, now time.Time) error {
	maxSess := cfg.MaxSessions
	if maxSess <= 0 {
		maxSess = queue.DefaultMaxSess
	}
	var running, waiting []core.Lease
	for _, l := range leases {
		if l.State == queue.StateRunning {
			running = append(running, l)
		} else {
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
	return tw.Flush()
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
