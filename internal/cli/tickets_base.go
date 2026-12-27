package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
)

// ticketBaseLog is where the start of a ticket's run says that it does not start from the remote's base, or
// what that base lacks; tests replace it.
var ticketBaseLog io.Writer = os.Stderr

// ticketFetchWait bounds the fetch of the base branch; tests replace it.
var ticketFetchWait = 60 * time.Second

// ticketFrom is the commit the run of the stored plan name is cut from (v2.36 SPEC S2): the plan's base branch
// as the remote has it now. It is a commit and not a branch name, so that git sets no upstream on the new
// branch. "" starts from the local base: with after, where the run carries on from the earlier one, and, with
// a line in the log, when the remote's base cannot be had. It never keeps a ticket from starting.
func ticketFrom(ctx context.Context, cfg config.Config, repo, name, after string) string {
	if after != "" {
		return ""
	}
	say := func(format string, args ...any) {
		fmt.Fprintf(ticketBaseLog, "wavego: %s: %s: %s\n", filepath.Base(repo), name, fmt.Sprintf(format, args...))
	}
	p, err := storedTicketPlan(cfg, repo, name)
	if err != nil {
		say("the run starts from the local base: the plan could not be read: %v", err)
		return ""
	}
	remote, commit, err := fetchTicketBase(ctx, repo, p.Base)
	if err != nil {
		say("the run starts from the local %s: %v", p.Base, err)
		return ""
	}
	// A base without a local branch has no local commits either: the count fails and nothing is said.
	n, err := ticketGit(ctx, repo, "rev-list", "--count", commit+"..refs/heads/"+p.Base)
	if err == nil && n != "0" {
		say("the local %s has %s commit(s) that %s does not have; they are not in the run", p.Base, n, remote)
	}
	return commit
}

// fetchTicketBase fetches the branch base from the repository's remote and returns the remote and the
// branch's commit there. Only the remote-tracking branch moves: no tag, no local branch, no file.
func fetchTicketBase(ctx context.Context, repo, base string) (remote, commit string, err error) {
	if remote, err = ticketRemote(ctx, repo); err != nil {
		return "", "", err
	}
	if remote == "" {
		return "", "", errors.New("the repository has no remote")
	}
	tracking := "refs/remotes/" + remote + "/" + base
	ctx, cancel := context.WithTimeout(ctx, ticketFetchWait)
	defer cancel()
	// A stopped git can leave a helper such as ssh behind that keeps its output open, and the runner waits for
	// that; so the fetch is not waited for past the limit.
	run, done := ticketRunner, make(chan error, 1)
	args := []string{"fetch", "--quiet", "--no-tags", remote, "+refs/heads/" + base + ":" + tracking}
	go func() {
		_, stderr, exit, err := run.Run(ctx, repo, "git", args...)
		if err == nil && exit != 0 {
			err = errors.New(lastLines("", stderr))
		}
		done <- err
	}()
	select {
	case err = <-done:
	case <-ctx.Done():
		err = ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("no answer within %s", ticketFetchWait)
	}
	if err != nil {
		return "", "", fmt.Errorf("git fetch %s %s: %w", remote, base, err)
	}
	commit, err = ticketGit(ctx, repo, "rev-parse", "--verify", "--quiet", tracking+"^{commit}")
	return remote, commit, err
}

// ticketRemote is the remote runs, lands and sync use: "origin" when it exists, else the first, else "".
func ticketRemote(ctx context.Context, repo string) (string, error) {
	out, err := ticketGit(ctx, repo, "remote")
	if err != nil {
		return "", err
	}
	names := strings.Fields(out)
	switch {
	case len(names) == 0:
		return "", nil
	case slices.Contains(names, "origin"):
		return "origin", nil
	}
	return names[0], nil
}

// ticketGit runs git in repo through the flow's runner and returns its trimmed stdout.
func ticketGit(ctx context.Context, repo string, args ...string) (string, error) {
	stdout, stderr, exit, err := ticketRunner.Run(ctx, repo, "git", args...)
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	if exit != 0 {
		return "", fmt.Errorf("git %s exited %d: %s", strings.Join(args, " "), exit, lastLines("", stderr))
	}
	return strings.TrimSpace(stdout), nil
}
