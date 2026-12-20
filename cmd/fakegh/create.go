package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// NewPR is new-pr.json: what `pr create` gives a new pull request besides the fields it is created with.
// ByHead is for one head branch; Default for every other. Comments and reviews without a time get the
// creation time.
type NewPR struct {
	Default PR            `json:"default"`
	ByHead  map[string]PR `json:"by_head,omitempty"`
}

// create answers `gh pr create --base B --head H --title T --body-file F` (or --body): it writes the next
// pull request, records a change "create" and prints its URL last, as gh does. As GitHub, it refuses a head
// that has an open pull request already, and, with $FAKEGH_REMOTE set, a head the remote does not have.
func (f *fake) create(args []string, u User) (int, error) {
	head, _ := flagValue(args, "--head")
	base, _ := flagValue(args, "--base")
	title, _ := flagValue(args, "--title")
	if head == "" || title == "" {
		return 1, fmt.Errorf("fakegh: pr create needs --head and --title: %q", strings.Join(args, " "))
	}
	if base == "" {
		r, err := f.repo()
		if err != nil {
			return 1, err
		}
		if base = r.DefaultBranch; base == "" {
			base = "main"
		}
	}
	body, _ := flagValue(args, "--body")
	if file, ok := flagValue(args, "--body-file"); ok {
		b, err := os.ReadFile(file)
		if err != nil {
			return 1, fmt.Errorf("fakegh: --body-file: %v", err)
		}
		body = string(b)
	}
	prs, err := f.prs()
	if err != nil {
		return 1, err
	}
	next := 1
	for _, p := range prs {
		if open(p) && p.Head == head {
			return 1, fmt.Errorf("a pull request for branch %q into branch %q already exists:\n%s", head, p.Base, f.gh(p).URL)
		}
		next = max(next, p.Number+1)
	}
	if remote := os.Getenv(RemoteEnv); remote != "" {
		if _, err := remoteGit(remote, "rev-parse", "--verify", "--quiet", "refs/heads/"+head); err != nil {
			return 1, fmt.Errorf("pull request create failed: GraphQL: Head sha can't be blank, Base sha can't be blank, "+
				"No commits between %s and %s, Head ref must be a branch (createPullRequest)", base, head)
		}
	}
	var tpl NewPR
	if err := f.readJSON("new-pr.json", &tpl); err != nil && !errors.Is(err, os.ErrNotExist) {
		return 1, err
	}
	p := tpl.Default
	if t, ok := tpl.ByHead[head]; ok {
		p = t
	}
	now := time.Now().UTC()
	p.Number, p.Title, p.Body, p.Author, p.Head, p.Base, p.State, p.PushedAt = next, title, body, u.Login, head, base, "", now
	for i := range p.Comments {
		if p.Comments[i].At.IsZero() {
			p.Comments[i].At = now
		}
	}
	for i := range p.Reviews {
		if p.Reviews[i].At.IsZero() {
			p.Reviews[i].At = now
		}
	}
	if err := f.savePR(p); err != nil {
		return 1, err
	}
	f.change(Change{Op: "create", Number: p.Number, Head: head, Base: base, Title: title, Body: body})
	_, err = fmt.Fprintln(f.stdout, f.gh(p).URL)
	return 0, err
}

// mergeInRemote merges the pull request's head into its base branch in the bare repository of
// $FAKEGH_REMOTE: one new commit on the base for squash and rebase, a merge commit for merge. A merge that
// conflicts, or a base or head the remote does not have, is refused as GitHub refuses it. The head branch
// stays in the remote.
func mergeInRemote(p PR, method string) error {
	remote := os.Getenv(RemoteEnv)
	if remote == "" {
		return fmt.Errorf("fakegh: merge_in_remote needs %s", RemoteEnv)
	}
	base, err := remoteGit(remote, "rev-parse", "--verify", "--quiet", "refs/heads/"+p.Base)
	if err != nil {
		return fmt.Errorf("Pull request #%d: the base branch %s does not exist", p.Number, p.Base)
	}
	head, err := remoteGit(remote, "rev-parse", "--verify", "--quiet", "refs/heads/"+p.Head)
	if err != nil {
		return fmt.Errorf("Pull request #%d: the head branch %s does not exist", p.Number, p.Head)
	}
	out, err := remoteGit(remote, "merge-tree", "--write-tree", base, head)
	if err != nil {
		return fmt.Errorf("Pull request #%d is not mergeable: the merge commit cannot be cleanly created.", p.Number)
	}
	tree, _, _ := strings.Cut(out, "\n")
	commitArgs := []string{"commit-tree", tree, "-p", base}
	msg := fmt.Sprintf("%s (#%d)", p.Title, p.Number)
	if method == "merge" {
		commitArgs = append(commitArgs, "-p", head)
		msg = fmt.Sprintf("Merge pull request #%d from %s\n\n%s", p.Number, p.Head, p.Title)
	}
	commit, err := remoteGit(remote, append(commitArgs, "-m", msg)...)
	if err != nil {
		return fmt.Errorf("fakegh: merge #%d: %v", p.Number, err)
	}
	if _, err := remoteGit(remote, "update-ref", "refs/heads/"+p.Base, commit, base); err != nil {
		return fmt.Errorf("fakegh: merge #%d: %v", p.Number, err)
	}
	return nil
}

// remoteGit runs git on the bare repository remote and returns its trimmed output.
func remoteGit(remote string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"--git-dir", remote}, args...)...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return strings.TrimSpace(out.String()), fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}
