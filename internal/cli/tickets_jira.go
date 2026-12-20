package cli

// `wavego tickets jira login` and `wavego tickets jira check` (v2.15 SPEC J6): store the Jira API token, and
// check the site, the account and the projects of tickets.jira_projects.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/jira"
	"github.com/Shmeeshmee/wavego/internal/term"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// jiraCheck asks Jira for the token's account and, with Project set, that project; tests replace it.
var jiraCheck = jira.Check

// jiraCallTimeout bounds what one command waits for Jira in all.
const jiraCallTimeout = 2 * time.Minute

func newTicketsJiraCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "jira",
		Short: "Store and check the Jira token of the repositories in tickets.jira_projects",
		Long: "jira is about the repositories of tickets.jira_projects, which take their tickets from a Jira Cloud\n" +
			"project. login stores the API token (read from stdin) in tickets.jira_token_file after Jira accepts\n" +
			"it; check shows the site, the account, each project and the labels wavego uses.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newTicketsJiraLoginCmd(), newTicketsJiraCheckCmd())
	return cmd
}

func newTicketsJiraLoginCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "login",
		Short: "Read the Jira API token from stdin, check it and store it with mode 0600",
		Long: "login reads the Jira API token from stdin (not echoed on a terminal), asks Jira who it belongs to\n" +
			"with tickets.jira_site and tickets.jira_email, and only then writes it to tickets.jira_token_file\n" +
			"with mode 0600. A token Jira refuses is not written.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load()
			if err != nil {
				return core.UsageErr(err)
			}
			return jiraLogin(cmd.Context(), cfg.Tickets, cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
}

// jiraLogin reads the token from in, checks it with /myself and writes the token file.
func jiraLogin(ctx context.Context, tk config.Tickets, in io.Reader, out, errw io.Writer) error {
	if tk.JiraSite == "" || tk.JiraEmail == "" {
		return core.UsageErr(errors.New("set tickets.jira_site and tickets.jira_email in the config first"))
	}
	file := tk.JiraTokenFile
	if file == "" {
		return core.UsageErr(errors.New("no tickets.jira_token_file and no config folder to put the token in; set tickets.jira_token_file"))
	}
	tok, err := readToken(in, errw)
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, jiraCallTimeout)
	defer cancel()
	res, err := jiraCheck(ctx, jira.Config{Site: tk.JiraSite, Email: tk.JiraEmail, Token: tok})
	if err != nil {
		return fmt.Errorf("the token was refused for %s at %s, so nothing is written: %s", tk.JiraEmail, tk.JiraSite, hideToken(err, tok))
	}
	if err := writeTokenFile(file, tok); err != nil {
		return err
	}
	fmt.Fprintf(out, "signed in to %s as %s (account id %s); the token is in %s (mode 0600)\n",
		tk.JiraSite, orDash(res.Name), res.AccountID, file)
	if os.Getenv(jira.TokenEnv) != "" {
		fmt.Fprintf(out, "note: %s is set in this shell and wins over the file; unset it to use the file\n", jira.TokenEnv)
	}
	return nil
}

// readToken reads one line from in: on a terminal after a prompt and without echo.
func readToken(in io.Reader, errw io.Writer) (string, error) {
	if f, ok := in.(*os.File); ok && term.IsTerminal(f) {
		fmt.Fprint(errw, "Jira API token: ")
		restore, err := term.Raw(f)
		if err != nil {
			return "", fmt.Errorf("turn off the terminal's echo: %w", err)
		}
		defer func() { restore(); fmt.Fprintln(errw) }()
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read the token: %w", err)
	}
	tok := strings.TrimSpace(line)
	if tok == "" {
		return "", core.UsageErr(errors.New("no token on stdin; paste the API token from your Atlassian account's security page"))
	}
	return tok, nil
}

// writeTokenFile writes tok to file with mode 0600, through a temporary file in the same folder, so a file
// that was readable by others is replaced, not rewritten in place.
func writeTokenFile(file, tok string) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("make the token's folder: %w", err)
	}
	f, err := os.CreateTemp(dir, ".jira-token-*")
	if err != nil {
		return fmt.Errorf("write the token file: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return fmt.Errorf("write the token file: %w", err)
	}
	if _, err := f.WriteString(tok + "\n"); err != nil {
		f.Close()
		return fmt.Errorf("write the token file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("write the token file: %w", err)
	}
	if err := os.Rename(tmp, file); err != nil {
		return fmt.Errorf("write the token file: %w", err)
	}
	return nil
}

// hideToken is err's text with the token taken out, should a lower layer ever have put it there.
func hideToken(err error, tok string) string {
	s := err.Error()
	if tok != "" {
		s = strings.ReplaceAll(s, tok, "[token]")
	}
	return s
}

func newTicketsJiraCheckCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "check [repo]",
		Short: "Check the Jira site, the account and each project of tickets.jira_projects",
		Long: "check asks Jira who the token belongs to and whether each project of tickets.jira_projects (or only\n" +
			"repo's) exists, and shows the labels wavego puts on its issues. It exits non-zero when one fails.",
		Args: usageArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return core.UsageErr(err)
			}
			repo := ""
			if len(args) == 1 {
				if repo, err = filepath.Abs(args[0]); err != nil {
					return core.UsageErr(err)
				}
			}
			return jiraCheckCmd(cmd.Context(), cfg.Tickets, repo, jira.Token, cmd.OutOrStdout())
		},
	}
}

// jiraCheckCmd writes what `tickets jira check` found; an error when the account or a project fails.
func jiraCheckCmd(ctx context.Context, tk config.Tickets, repo string, token func(func(string) string, string) (string, error), w io.Writer) error {
	if len(tk.JiraProjects) == 0 {
		fmt.Fprintln(w, "no repository uses Jira: tickets.jira_projects is empty")
		return nil
	}
	repos := make([]string, 0, len(tk.JiraProjects))
	for r := range tk.JiraProjects {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	if repo != "" {
		if tk.JiraProject(repo) == "" {
			return core.UsageErr(fmt.Errorf("%s is not in tickets.jira_projects", repo))
		}
		repos = []string{filepath.Clean(repo)}
	}
	fmt.Fprintf(w, "site: %s\n", orDash(tk.JiraSite))
	tok, err := token(nil, tk.JiraTokenFile)
	if err != nil {
		fmt.Fprintf(w, "account: %s, no token: %v\n", tk.JiraEmail, err)
		return errors.New("jira check failed: no token")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, jiraCallTimeout)
	defer cancel()
	base := jira.Config{Site: tk.JiraSite, Email: tk.JiraEmail, Token: tok}
	me, err := jiraCheck(ctx, base)
	if err != nil {
		fmt.Fprintf(w, "account: %s, refused: %s\n  check tickets.jira_site and tickets.jira_email, or run `wavego tickets jira login` with a new token\n",
			tk.JiraEmail, hideToken(err, tok))
		return errors.New("jira check failed: the site or the token")
	}
	fmt.Fprintf(w, "account: %s (account id %s), %s\n", orDash(me.Name), me.AccountID, tk.JiraEmail)
	failed := 0
	for _, r := range repos {
		key := tk.JiraProjects[r]
		c := base
		c.Project = key
		res, err := jiraCheck(ctx, c)
		if err != nil {
			failed++
			fmt.Fprintf(w, "project %s (%s): not found: %s\n  fix the key in tickets.jira_projects, or give the account access to the project\n",
				key, r, hideToken(err, tok))
			continue
		}
		fmt.Fprintf(w, "project %s (%s): exists, %q\n", key, r, res.ProjectName)
	}
	fmt.Fprintf(w, "labels: %s (tickets.label), %s (tickets.merge_label), %s; Jira makes each on first use\n",
		tk.Label, tk.MergeLabel, strings.Join([]string{tickets.LabelWorking, tickets.LabelQuestion, tickets.LabelReview,
			tickets.LabelBlocked, tickets.LabelMerged}, ", "))
	if len(tk.JiraTrusted) == 0 {
		fmt.Fprintf(w, "trusted: the label counts from the token's account (%s) only (no tickets.jira_trusted)\n", me.AccountID)
	} else {
		fmt.Fprintf(w, "trusted: the label counts from %s (tickets.jira_trusted)\n", strings.Join(tk.JiraTrusted, ", "))
	}
	switch tk.JiraDone {
	case config.JiraDoneOff:
		fmt.Fprintln(w, "on merge: the ticket stays as it is (tickets.jira_done = off)")
	case "":
		fmt.Fprintln(w, "on merge: the ticket takes its first transition to a Done status")
	default:
		fmt.Fprintf(w, "on merge: the ticket takes the transition %q\n", tk.JiraDone)
	}
	if failed > 0 {
		return fmt.Errorf("jira check failed: %d of %d projects", failed, len(repos))
	}
	return nil
}
