package brief

import (
	_ "embed"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

//go:embed deploy.md
var deployRules string

// MaxDeployLogBytes is how much of a failed job's log the brief of a deploy's fix session carries: the last
// 16 KB, cut on a line start (v2.18 SPEC D4).
const MaxDeployLogBytes = 16 * 1024

// PartJobs is the part of a deploy brief with the failed jobs and their logs, for Output.Biggest, besides
// PartRunner (the header and the rules).
const PartJobs = "jobs"

// DeployInput is what the brief of a deploy's fix session is made from (v2.18 SPEC D4).
type DeployInput struct {
	Repo                  string            // the repository's name
	Commit                string            // the commit that failed to deploy, in full or short
	Base                  string            // the default branch, which the fix's pull request goes into
	Workflow, Environment string            // the workflow file and its environment ("" reads as staging)
	RunID                 int64             // the failed workflow run
	RunURL                string            // its link; may be empty
	Logs                  map[string]string // failed job -> the tail of its log
	Worktree, Branch      string            // the fix's worktree and its branch, fix/deploy-<short sha>
	ReportPath, BriefPath string
	Round                 int    // 1-based
	Earlier               string // why the earlier round gave no fix; "" in round 1
}

// ShortSHA is the first 7 characters of a commit.
func ShortSHA(sha string) string {
	sha = strings.TrimSpace(sha)
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// Deploy builds the brief and prompt of a deploy's fix session: the commit, the workflow file, the failed
// jobs with the last MaxDeployLogBytes of each log, and the rules of D4. The caller writes them to disk.
func Deploy(in DeployInput) (Output, error) {
	if strings.TrimSpace(in.Commit) == "" {
		return Output{}, errors.New("brief: the deploy brief needs the commit that failed to deploy")
	}
	if strings.TrimSpace(in.Workflow) == "" || strings.TrimSpace(in.Branch) == "" || strings.TrimSpace(in.Base) == "" {
		return Output{}, fmt.Errorf("brief: the deploy brief needs the workflow file, the fix branch and the base (workflow %q, branch %q, base %q)",
			in.Workflow, in.Branch, in.Base)
	}
	for _, p := range []struct{ name, path string }{{"worktree", in.Worktree}, {"report path", in.ReportPath},
		{"brief path", in.BriefPath}} {
		if !filepath.IsAbs(p.path) {
			return Output{}, fmt.Errorf("brief: the %s %q is not an absolute path; pass an absolute one", p.name, p.path)
		}
	}
	round := in.Round
	if round < 1 {
		round = 1
	}
	env := strings.TrimSpace(in.Environment)
	if env == "" {
		env = "staging"
	}
	short := ShortSHA(in.Commit)

	var b strings.Builder
	sizes := map[string]int{}
	name := PartRunner
	part := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(s)
		sizes[name] += len(s)
	}

	// The header.
	var h strings.Builder
	repo := oneLine(in.Repo)
	if repo == "" {
		repo = "the repository"
	}
	fmt.Fprintf(&h, "# Deploy fix brief: the %s deploy of %s at %s\n\n", env, repo, short)
	fmt.Fprintf(&h, "- Commit: `%s`, on `%s`\n", strings.TrimSpace(in.Commit), in.Base)
	fmt.Fprintf(&h, "- Workflow: `%s` (environment `%s`)\n", in.Workflow, env)
	if in.RunURL != "" {
		fmt.Fprintf(&h, "- Failed run: %s\n", in.RunURL)
	} else if in.RunID > 0 {
		fmt.Fprintf(&h, "- Failed run: %d\n", in.RunID)
	}
	fmt.Fprintf(&h, "- Branch: `%s`, into `%s` by a pull request\n", in.Branch, in.Base)
	fmt.Fprintf(&h, "- Round: %d\n", round)
	fmt.Fprintf(&h, "- Worktree: `%s`\n- Report: `%s`\n- This brief: `%s`\n", in.Worktree, in.ReportPath, in.BriefPath)
	part(h.String())

	// The rules.
	part(strings.NewReplacer(
		"{short}", short,
		"{workflow}", in.Workflow,
		"{worktree}", in.Worktree,
		"{branch}", in.Branch,
		"{base}", in.Base,
		"{report}", in.ReportPath,
	).Replace(deployRules))

	// Why the earlier round gave nothing.
	if round > 1 {
		why := oneLine(in.Earlier)
		if why == "" {
			why = "it ended without a commit and without saying why"
		}
		part(fmt.Sprintf("# Round %d\n\nThe fix session of round %d gave no fix: %s. Start again from the logs below; "+
			"the worktree is as round %d left it.", round, round-1, why, round-1))
	}

	// The failed jobs and their logs.
	name = PartJobs
	var l strings.Builder
	l.WriteString("# Failed jobs\n\nEach log is the end of the job's output, at most " +
		strconv.Itoa(MaxDeployLogBytes/1024) + " KB.")
	jobs := make([]string, 0, len(in.Logs))
	for j := range in.Logs {
		jobs = append(jobs, j)
	}
	sort.Strings(jobs)
	if len(jobs) == 0 {
		l.WriteString("\n\nNo failed job's log could be read. Open the failed run above with `gh run view " +
			runRef(in) + " --log-failed` to read it.")
	}
	for _, j := range jobs {
		fmt.Fprintf(&l, "\n\n## Job `%s`\n\n", oneLine(j))
		log := strings.TrimSpace(in.Logs[j])
		if log == "" {
			l.WriteString("(the job's log is empty)")
			continue
		}
		log = tail(log, MaxDeployLogBytes)
		f := fence(log)
		l.WriteString(f + "\n" + log + "\n" + f)
	}
	part(l.String())

	text := b.String() + "\n"
	best := PartRunner
	if sizes[PartJobs] > sizes[PartRunner] {
		best = PartJobs
	}
	prompt := fmt.Sprintf("Fix the %s deploy of %s (deploy, round %d). Read the brief at %s and follow it. "+
		"Work only in %s. Write the report to %s; your final message is the whole report.",
		env, short, round, in.BriefPath, in.Worktree, in.ReportPath)
	return Output{Brief: text, Prompt: prompt, Bytes: len(text), Biggest: best}, nil
}

func runRef(in DeployInput) string {
	if in.RunID > 0 {
		return strconv.FormatInt(in.RunID, 10)
	}
	return "<run id>"
}

// The statuses of a deploy fix session's report.
const (
	DeployDone    = "done"
	DeployOutside = "outside"
	DeployStopped = "stopped"
)

// DeployReport is what wavego reads from the report of a deploy's fix session.
type DeployReport struct {
	Status  string // DeployDone, DeployOutside, DeployStopped, or "" when the report has no STATUS line
	Commit  string // "" for none
	Changed string // what was wrong and what was changed, for the pull request
	Outside string // what is wrong outside the repository
	Stop    string // the stop reason
}

// ReadDeployReport reads the report of a deploy's fix session: the lines STATUS, COMMIT, CHANGED, OUTSIDE and
// STOP REASON, each running until the next of these lines. An OUTSIDE text without a STATUS line reads as
// STATUS outside.
func ReadDeployReport(report string) DeployReport {
	keys := []string{"STATUS", "COMMIT", "CHANGED", "OUTSIDE", "CHECKS", "STOP REASON"}
	vals := map[string][]string{}
	cur := ""
	for _, line := range strings.Split(strings.ReplaceAll(report, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(line)
		if isFence(t) {
			continue
		}
		lead := strings.TrimPrefix(strings.TrimLeft(t, "-*> \t"), "**")
		matched := false
		for _, k := range keys {
			if rest, ok := strings.CutPrefix(lead, k+":"); ok {
				cur, matched = k, true
				rest = strings.TrimPrefix(strings.TrimSpace(rest), "**")
				vals[k] = []string{strings.TrimSpace(rest)}
				break
			}
		}
		if !matched && cur != "" {
			vals[cur] = append(vals[cur], t)
		}
	}
	get := func(k string) string { return strings.TrimSpace(strings.Join(vals[k], "\n")) }
	r := DeployReport{Changed: get("CHANGED"), Outside: get("OUTSIDE"), Stop: get("STOP REASON")}
	switch s := strings.ToLower(strings.Trim(strings.Fields(get("STATUS") + " x")[0], "`*")); s {
	case DeployDone, DeployOutside, DeployStopped:
		r.Status = s
	}
	if r.Status == "" && r.Outside != "" {
		r.Status = DeployOutside
	}
	if c := strings.Trim(strings.Fields(get("COMMIT") + " none")[0], "`*"); !strings.EqualFold(c, "none") {
		r.Commit = c
	}
	if r.Outside == "none" {
		r.Outside = ""
	}
	return r
}
