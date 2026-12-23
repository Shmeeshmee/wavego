package questions

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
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
// gh, bin run in the run's repository and waited for to resume, and started detached to poll. The command, the page and the chat tool share it.
func NewEnv(cfg config.Config, st core.Store, bin string) Env {
	logPath := filepath.Join(cfg.Home, LogFile)
	resume, detached := ResumeExec(bin, logPath, ResumeWait), DetachedExec(bin, logPath)
	return Env{
		Store: st, Cfg: cfg, Bin: bin,
		Exec: func(ctx context.Context, args ...string) error {
			if repo := RunRepo(ctx); repo != "" {
				return resume(ctx, repo, args...)
			}
			return detached(ctx, args...)
		},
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

// ResumeWait is how long an answer waits for the `wavego resume --detach` it runs, as a page action does.
const ResumeWait = 30 * time.Second

// ErrNoAnswerYet is what Env.Exec returns for a resume that did not end within ResumeWait; it goes on.
var ErrNoAnswerYet = errors.New("the resume was started and has not answered yet; look at the run in a minute")

type runRepoKey struct{}

func withRunRepo(ctx context.Context, repo string) context.Context {
	return context.WithValue(ctx, runRepoKey{}, repo)
}

// RunRepo is the repository Env.Exec must run its command in, waiting up to ResumeWait and returning the
// refusal: set when an answer resumes a run (v2.31 SPEC S2), "" for a command that is only started.
func RunRepo(ctx context.Context) string {
	repo, _ := ctx.Value(runRepoKey{}).(string)
	return repo
}

// ResumeExec runs bin with the arguments in dir and waits for it, at most wait: nil when it succeeded, an
// error with what it printed when it failed, ErrNoAnswerYet when it still runs. It is never killed, and a
// cancelled ctx does not end the wait, since the outcome decides whether the question closes. The command has
// a session of its own and writes to files, so it also outlives this process; its output goes to logPath.
func ResumeExec(bin, logPath string, wait time.Duration) func(ctx context.Context, dir string, args ...string) error {
	return func(_ context.Context, dir string, args ...string) error {
		if bin == "" || len(args) == 0 {
			return errors.New("no wavego command to start")
		}
		if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
			return err
		}
		log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return err
		}
		errs, err := os.CreateTemp(filepath.Dir(logPath), "questions-*.err")
		if err != nil {
			log.Close()
			return err
		}
		fmt.Fprintf(log, "%s wavego %q in %s\n", time.Now().Format(time.RFC3339), args, dir)
		c := exec.Command(bin, args...)
		c.Dir, c.Stdout, c.Stderr = dir, log, errs
		c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		// finish moves what the command wrote on stderr to the log and returns it.
		finish := func() string {
			b, _ := os.ReadFile(errs.Name())
			_, _ = log.Write(b)
			log.Close()
			errs.Close()
			_ = os.Remove(errs.Name())
			return strings.TrimSpace(string(b))
		}
		if err := c.Start(); err != nil {
			fmt.Fprintln(log, err)
			finish()
			return fmt.Errorf("start wavego %s: %w", args[0], err)
		}
		ended := make(chan error, 1)
		go func() {
			err := c.Wait()
			msg := finish()
			if err != nil {
				if msg == "" {
					msg = "it printed no reason; see " + logPath
				}
				err = fmt.Errorf("wavego %s failed (%w): %s", args[0], err, msg)
			}
			ended <- err
		}()
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case err := <-ended:
			return err
		case <-t.C:
			return ErrNoAnswerYet
		}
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
