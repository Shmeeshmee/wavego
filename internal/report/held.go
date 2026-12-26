package report

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// HeldText is how a run stopped by a hold reads (v2.3 SPEC §3): "on hold before 1.1 (batch 2)", naming the held
// packages of the first held batch. ok is false for a run that is not stopped with a held batch.
func HeldText(s core.RunState) (string, bool) {
	if s.Status != core.RunStopped {
		return "", false
	}
	if s.Graph != nil {
		return graphHeldText(s)
	}
	for _, b := range s.Batches {
		ids := heldIDs(b)
		if b.Status != core.BatchHeld || len(ids) == 0 {
			continue
		}
		return fmt.Sprintf("on hold before %s (batch %d)", strings.Join(ids, ", "), b.N), true
	}
	return "", false
}

// graphHeldText is HeldText of a graph run (v2.33 SPEC G2): "on hold before 2.1, 3.1". ok is false also when
// something else stopped it too: a package that did not end done or asks, or a join session that failed.
func graphHeldText(s core.RunState) (string, bool) {
	if _, failed := lastJoinFailed(s); failed {
		return "", false
	}
	var ids []string
	for _, b := range s.Batches {
		if b.Integration != nil {
			return "", false
		}
		for _, p := range b.Packages {
			switch p.Status {
			case core.PkgFailed, core.PkgLeft, core.PkgInterrupted, core.PkgQuestion:
				return "", false
			}
		}
		ids = append(ids, heldIDs(b)...)
	}
	if len(ids) == 0 {
		return "", false
	}
	return "on hold before " + strings.Join(ids, ", "), true
}

// heldIDs lists the held packages of a batch, in order.
func heldIDs(b core.BatchState) []string {
	var ids []string
	for _, p := range b.Packages {
		if p.Status == core.PkgHeld {
			ids = append(ids, string(p.ID))
		}
	}
	return ids
}

// releaseLine is the one line of "Left to do" that releases the holds of a run: from a chat and from a terminal.
func releaseLine(run string, ids []string) string {
	quoted := make([]string, len(ids))
	for i, id := range ids {
		quoted[i] = fmt.Sprintf("%q", id)
	}
	verb, it := "is", "it"
	if len(ids) > 1 {
		verb, it = "are", "them"
	}
	return fmt.Sprintf("%s %s held; release %s with `wave_resume` with `unhold: [%s]`, or `wavego resume %s --unhold %s`",
		strings.Join(ids, ", "), verb, it, strings.Join(quoted, ", "), run, strings.Join(ids, ","))
}

// WriteWaiting prints the waiting runs under their own heading (v2.3 SPEC §2): each with the run it waits for
// and the branch it then runs on.
func WriteWaiting(w io.Writer, runs []*View) error {
	fmt.Fprintf(w, "waiting runs (%d; each starts when the run it waits for has finished):\n", len(runs))
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "RUN\tPROJECT\tPLAN\tWAITS FOR\tTHEN BRANCH\tSINCE")
	for _, v := range runs {
		s := v.State
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", v.ID, s.Project, dash(s.Plan), dash(s.After), dash(s.AfterBranch), stamp(v.Started))
	}
	return tw.Flush()
}
