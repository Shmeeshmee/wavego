package questions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/detach"
	"github.com/Shmeeshmee/wavego/internal/forge"
	"github.com/Shmeeshmee/wavego/internal/jira"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

// LogFile is where the detached commands an answer starts write their output, under $WAVEGO_HOME.
const LogFile = "questions.log"

// NewEnv is the Env of a real wavego: the store given, tickets from the tickets store, issue comments through
// gh, and bin started detached for resume and poll. The command, the page and the chat tool share it.
func NewEnv(cfg config.Config, st core.Store, bin string) Env {
	return Env{
		Store: st, Cfg: cfg, Bin: bin,
		Exec:  DetachedExec(bin, filepath.Join(cfg.Home, LogFile)),
		Forge: IssueForge,
		JiraForge: func(repo string) (core.IssueForge, error) {
			return JiraForge(cfg.Tickets, repo)
		},
		Tickets: StoreTickets(cfg.Home, st),
		Flows:   FlowStore(cfg.Home),
		Now:     time.Now,
	}
}

// IssueForge is the gh forge of a repository that also comments on issues (CommentIssue).
func IssueForge(repo string) (core.Forge, error) {
	f, ok := forge.NewIssues(repo, core.ExecRunner{}).(core.Forge)
	if !ok {
		return nil, errors.New("questions: the issue forge cannot comment")
	}
	return f, nil
}

// JiraForge is the Jira forge of repo, a repository of tickets.jira_projects, with the token read
// (WAVEGO_JIRA_TOKEN, else tickets.jira_token_file); it only comments, so it gets no GitHub forge.
func JiraForge(tk config.Tickets, repo string) (core.IssueForge, error) {
	tok, err := jira.Token(nil, tk.JiraTokenFile)
	if err != nil {
		return nil, err
	}
	return jira.New(jira.Config{Site: tk.JiraSite, Email: tk.JiraEmail, Token: tok, Project: tk.JiraProject(repo),
		Done: tk.JiraDone, Trusted: tk.JiraTrusted}, nil)
}

// StoreTickets reads a repository's tickets from the tickets store of home, under the project the run store
// names for it.
func StoreTickets(home string, st core.Store) func(repo string) ([]core.Ticket, error) {
	return func(repo string) ([]core.Ticket, error) {
		project, err := projectName(st, repo)
		if err != nil {
			return nil, err
		}
		return tickets.List(home, project)
	}
}

// DetachedExec starts bin with the arguments detached (v2.13 SPEC D1): in a systemd user service of its own,
// or in a session of its own without a user manager, its output appended to logPath, and does not wait for
// it: the command outlives the page request, the chat call or the CLI that answered.
func DetachedExec(bin, logPath string) func(ctx context.Context, args ...string) error {
	return func(_ context.Context, args ...string) error {
		if bin == "" || len(args) == 0 {
			return errors.New("no wavego command to start")
		}
		if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return err
		}
		defer f.Close()
		fmt.Fprintf(f, "%s wavego %q\n", time.Now().Format(time.RFC3339), args)
		_, warning, err := startDetached(detach.Options{
			Unit: execUnit(args[0], time.Now()), Argv: append([]string{bin}, args...), LogPath: logPath, Env: os.Environ(),
		})
		if err != nil {
			return fmt.Errorf("start wavego %s: %w", args[0], err)
		}
		if warning != "" {
			fmt.Fprintf(f, "warning: %s\n", warning)
		}
		return nil
	}
}

// startDetached is detach.Start; tests replace it.
var startDetached = detach.Start

// execUnit is the name of the user service of a command DetachedExec starts: wavego-<command>-<time>, the
// command kept to letters, digits and dashes.
func execUnit(command string, now time.Time) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-':
			return r
		}
		return '-'
	}, command)
	return fmt.Sprintf("wavego-%s-%s-%09d", clean, now.Format("20060102-150405"), now.Nanosecond())
}
