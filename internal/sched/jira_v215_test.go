package sched

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// ticketPR runs a one-package plan in plan mode with header added to its RUN.tsv and a README.md, and returns
// the pull request it opened.
func ticketPR(t *testing.T, header string) core.PRRequest {
	t.Helper()
	w := newWorld(t, "1.1")
	w.repo.remote = true
	path := filepath.Join(w.root, planDir, "RUN.tsv")
	run, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, strings.Replace(string(run), "# title: test plan\n", "# title: test plan\n"+header, 1))
	writeFile(t, filepath.Join(w.root, planDir, "README.md"), "# Keep the column order.\n")
	o := w.opts()
	o.PR = core.PRPlan
	if err := w.wait(w.start(o)); err != nil {
		t.Fatal(err)
	}
	if len(w.pub.reqs) != 1 {
		t.Fatalf("pull requests %d", len(w.pub.reqs))
	}
	return w.pub.reqs[0]
}

// TestJiraPlanPR: the pull request of a Jira ticket's plan names the key in its title and links the issue
// first in its body, with no Closes line.
func TestJiraPlanPR(t *testing.T) {
	req := ticketPR(t, "# jira: APP-12 https://example.atlassian.net/browse/APP-12\n")
	if req.Title != "test plan (APP-12)" {
		t.Errorf("title %q", req.Title)
	}
	if !strings.HasPrefix(req.Body, "Jira: [APP-12](https://example.atlassian.net/browse/APP-12)\n\nKeep the column order.\n\n## test plan") ||
		strings.Contains(req.Body, "Closes") {
		t.Errorf("body\n%s", req.Body)
	}
}

// TestGitHubPlanPRUnchanged: a GitHub issue's plan still closes its issue, and a plan with neither line opens
// the plain pull request.
func TestGitHubPlanPRUnchanged(t *testing.T) {
	req := ticketPR(t, "# issue: 7\n")
	if req.Title != "test plan (#7)" || !strings.HasPrefix(req.Body, "Closes #7\n\nKeep the column order.\n\n## test plan") ||
		strings.Contains(req.Body, "Jira") {
		t.Errorf("GitHub request %q\n%s", req.Title, req.Body)
	}
	plain := ticketPR(t, "")
	if plain.Title != "test plan" || !strings.HasPrefix(plain.Body, "## test plan") {
		t.Errorf("plain request %q\n%s", plain.Title, plain.Body)
	}
}
