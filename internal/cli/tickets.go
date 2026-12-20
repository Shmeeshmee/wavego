package cli

import (
	"github.com/spf13/cobra"
)

// newTicketsCmd is `wavego tickets`: the GitHub issues labelled for wavego (v2.8). Its subcommands are made in
// tickets_poll.go (poll, list), tickets_timer.go (timer) and tickets_jira.go (jira).
func newTicketsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tickets",
		Short: "Work on the GitHub (or Jira) issues labelled for wavego",
		Long: "tickets turns the issues of the repositories in tickets.repos that a trusted login labelled\n" +
			"(tickets.label, default wavego) into plans, runs and pull requests. poll looks once, list shows\n" +
			"the tickets, timer installs or removes the timer that polls. A repository of tickets.jira_projects takes\n" +
			"its tickets from that Jira project instead; jira login stores the Jira token, jira check checks it.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newTicketsPollCmd(), newTicketsListCmd(), newTicketsTimerCmd(), newTicketsJiraCmd())
	return cmd
}
