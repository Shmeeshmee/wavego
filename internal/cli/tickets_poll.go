package cli

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// ticketForge gives the issue forge of a repository. The wiring sets it to the gh implementation; tests
// replace it with the in-memory fake.
var ticketForge = func(repo string) (core.IssueForge, error) {
	return nil, errors.New("tickets: the GitHub issue forge is not wired in yet")
}

// ticketDeps builds what the poll and the flow need from the config. The wiring fills the flow's functions
// (Plan, Start, RunState, Guard, Land).
var ticketDeps = func(cfg config.Config) tickets.Deps {
	return tickets.Deps{Forge: ticketForge, Home: cfg.Home, Config: cfg.Tickets, Now: time.Now}
}

// ticketsOff is what poll and list say when tickets.repos is empty.
const ticketsOff = "tickets are off: tickets.repos is empty"

// ticketRepo checks a --repo flag against tickets.repos and returns it as written there.
func ticketRepo(cfg config.Config, repo string) (string, error) {
	if repo == "" {
		return "", nil
	}
	abs, err := filepath.Abs(repo)
	if err != nil {
		return "", core.UsageErr(err)
	}
	if !slices.Contains(cfg.Tickets.Repos, abs) {
		return "", core.UsageErr(fmt.Errorf("--repo %s: not in tickets.repos", abs))
	}
	return abs, nil
}

// newTicketsPollCmd is `wavego tickets poll`: look once at the labelled issues and move every ticket on.
func newTicketsPollCmd() *cobra.Command {
	var repo string
	var dry bool
	cmd := &cobra.Command{
		Use:   "poll",
		Short: "Look once at the labelled issues and move every ticket on",
		Long: "poll looks once at the open issues of each repository of tickets.repos that carry tickets.label\n" +
			"(or tickets.merge_label): it picks the ones a trusted login labelled, ignores the others without\n" +
			"writing on them, drops the tickets whose issue was closed or lost its label, and moves every\n" +
			"ticket on. Only one poll runs at a time. --dry-run says what it would do and changes nothing.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load()
			if err != nil {
				return core.UsageErr(err)
			}
			w := cmd.OutOrStdout()
			if len(cfg.Tickets.Repos) == 0 {
				fmt.Fprintln(w, ticketsOff)
				return nil
			}
			r, err := ticketRepo(cfg, repo)
			if err != nil {
				return err
			}
			res, err := tickets.Poll(cmd.Context(), tickets.PollDeps{Deps: ticketDeps(cfg)}, tickets.PollOptions{Repo: r, DryRun: dry})
			if errors.Is(err, tickets.ErrPollRunning) {
				return err
			}
			printPoll(w, res, dry)
			return err
		},
	}
	cmd.Flags().StringVar(&repo, "repo", "", "only this repository of tickets.repos")
	cmd.Flags().BoolVar(&dry, "dry-run", false, "say what the poll would do and change nothing")
	return cmd
}

// printPoll writes one line per thing the poll did, or would do.
func printPoll(w io.Writer, res tickets.PollResult, dry bool) {
	if dry {
		fmt.Fprintln(w, "dry run: nothing is changed")
	}
	n := 0
	for _, a := range res.Actions {
		if a.Text != "" {
			fmt.Fprintln(w, a.String())
			n++
		}
	}
	if n == 0 {
		fmt.Fprintln(w, "nothing new")
	}
}

// newTicketsListCmd is `wavego tickets list`: the tickets and where each stands.
func newTicketsListCmd() *cobra.Command {
	var repo, state string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "Show the tickets and where each stands",
		Args:  usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load()
			if err != nil {
				return core.UsageErr(err)
			}
			if state != "" && !core.TicketState(state).Valid() {
				names := make([]string, len(core.TicketStates))
				for i, s := range core.TicketStates {
					names[i] = string(s)
				}
				return core.UsageErr(fmt.Errorf("--state %s: not one of %s", state, strings.Join(names, ", ")))
			}
			w := cmd.OutOrStdout()
			if len(cfg.Tickets.Repos) == 0 {
				fmt.Fprintln(w, ticketsOff)
				return nil
			}
			r, err := ticketRepo(cfg, repo)
			if err != nil {
				return err
			}
			repos := cfg.Tickets.Repos
			if r != "" {
				repos = []string{r}
			}
			var list []core.Ticket
			seen := map[string]bool{}
			for _, rp := range repos {
				project := filepath.Base(rp)
				if seen[project] {
					continue
				}
				seen[project] = true
				ts, err := tickets.List(cfg.Home, project)
				if err != nil {
					return err
				}
				for _, t := range ts {
					if (t.Repo == "" || slices.Contains(repos, filepath.Clean(t.Repo))) && (state == "" || string(t.State) == state) {
						list = append(list, t)
					}
				}
			}
			return printTickets(w, list, time.Now())
		},
	}
	cmd.Flags().StringVar(&repo, "repo", "", "only the tickets of this repository of tickets.repos")
	cmd.Flags().StringVar(&state, "state", "", "only the tickets in this state (picked, planning, ... ignored)")
	return cmd
}

// printTickets writes the tickets as a table, one row each.
func printTickets(w io.Writer, list []core.Ticket, now time.Time) error {
	if len(list) == 0 {
		fmt.Fprintln(w, "no tickets")
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "REPO\tISSUE\tSTATE\tMERGE\tLABELLED BY\tRUN\tPR\tUPDATED\tTITLE\tREASON")
	for _, t := range list {
		merge, run, pr, reason := "-", "-", "-", "-"
		if t.Merge {
			merge = "yes"
		}
		if t.Run != "" {
			run = t.Run
		}
		if t.PR > 0 {
			pr = fmt.Sprintf("#%d", t.PR)
		}
		if t.Reason != "" {
			reason = t.Reason
		}
		updated := since(now, t.Updated)
		if updated != "-" {
			updated += " ago"
		}
		fmt.Fprintf(tw, "%s\t#%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", filepath.Base(t.Repo), t.Number, t.State, merge,
			orDash(t.LabeledBy), run, pr, updated, t.Title, reason)
	}
	return tw.Flush()
}
