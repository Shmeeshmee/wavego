package cli

// The wiring of the ticket flow (v2.8 SPEC §4): the poll's forge is gh, or Jira for a repository of
// tickets.jira_projects (v2.15), and the flow plans with ticketplan,
// starts the stored plan as wave_start does (`wavego run store:<plan> --all --detach --prepare [--after]`),
// reads a run from the store and its report, guards and lands with ticketmerge.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
	"github.com/Shmeeshmee/wavego/internal/mcp"
	"github.com/Shmeeshmee/wavego/internal/notify"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/report"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/ticketmerge"
	"github.com/Shmeeshmee/wavego/internal/ticketplan"
	"github.com/Shmeeshmee/wavego/internal/tickets"
)

func init() {
	ticketForge = func(repo string) (core.IssueForge, error) {
		return forge.NewIssues(repo, core.ExecRunner{}), nil
	}
	ticketDeps = func(cfg config.Config) tickets.Deps {
		d := ticketFlow(cfg)
		d.Forge, d.Home, d.Config, d.Now = ticketSource(cfg.Tickets), cfg.Home, cfg.Tickets, time.Now
		d.Notify = func(q core.Question) error { return notify.Question(cfg, q, questionsPage(cfg)) }
		return d
	}
}

// ticketSource is the forge factory of the poll and the flow (v2.15 J1): a repository of
// tickets.jira_projects gets its Jira project's forge, with its GitHub forge (ticketForge) for DiffStat; every
// other repository gets its GitHub forge, as before.
func ticketSource(cfg config.Tickets) func(repo string) (core.IssueForge, error) {
	return func(repo string) (core.IssueForge, error) {
		return mcp.TicketForge(cfg, repo, func(r string) (core.IssueForge, error) { return ticketForge(r) })
	}
}

// questionsPage is the page's address for a question notification's link; "" when no address is set.
func questionsPage(cfg config.Config) string {
	if cfg.Serve.Addr == "" {
		return ""
	}
	return "http://" + cfg.Serve.Addr
}

// ticketFlow gives the flow's functions (Plan, Start, RunState, Guard, Land) for the config; tests replace it.
var ticketFlow = func(cfg config.Config) tickets.Deps {
	return tickets.Deps{
		Plan: func(ctx context.Context, repo string, iss core.Issue) (tickets.PlanResult, error) {
			return planTicket(ctx, cfg, repo, iss)
		},
		Start: func(ctx context.Context, repo, name, after string) (string, error) {
			return startTicket(ctx, cfg, repo, name, after)
		},
		RunState: func(repo, run string) (tickets.RunInfo, error) { return ticketRunInfo(cfg, run) },
		Resume:   func(ctx context.Context, repo, run string) error { return resumeTicket(ctx, repo, run) },
		Guard:    ticketmerge.Guard,
		Land:     func(ctx context.Context, repo string, pr int) (string, error) { return landTicket(ctx, cfg, repo, pr) },
	}
}

// ticketRunner runs the wavego binary for the flow; tests replace it.
var ticketRunner core.Runner = core.ExecRunner{}

// ticketRunID finds a run id in what `wavego run --detach` printed, as wave_start does.
var ticketRunID = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9._-]*-\d{8}-\d{6}`)

// ticketPlanOptions says how the planning session of an issue runs: with the repository's model and effort for
// planning, else tickets.plan_model and tickets.plan_effort, else the run's (v2.30 SPEC S2).
func ticketPlanOptions(cfg config.Config, repo string, iss core.Issue) ticketplan.Options {
	ch := cfg.ChoiceFor(repo, config.UsePlan)
	return ticketplan.Options{Repo: repo, Issue: iss, Model: ch.Model, Effort: ch.Effort, Home: cfg.Home}
}

// planTicket runs the planning session of an issue and lists the packages of the plan it stored.
func planTicket(ctx context.Context, cfg config.Config, repo string, iss core.Issue) (tickets.PlanResult, error) {
	r, err := ticketplan.Plan(ctx, ticketPlanOptions(cfg, repo, iss))
	if err != nil {
		return tickets.PlanResult{}, err
	}
	res := tickets.PlanResult{Ready: r.Ready, Summary: r.Summary, Questions: r.Questions, Files: r.Files, Size: r.Size,
		PlanName: r.PlanName, Problems: r.Problems, CostUSD: r.CostUSD}
	if r.Ready && r.PlanName != "" {
		if p, err := storedTicketPlan(cfg, repo, r.PlanName); err == nil {
			for _, pk := range p.Packages {
				res.Packages = append(res.Packages, strings.TrimSpace(string(pk.ID)+" "+pk.Title))
			}
		}
	}
	return res, nil
}

// storedTicketPlan loads the stored plan name of repo's project.
func storedTicketPlan(cfg config.Config, repo, name string) (*core.Plan, error) {
	st, err := store.OpenWith(cfg.Home, store.Options{})
	if err != nil {
		return nil, err
	}
	defer st.Close()
	project, err := st.ProjectName(repo)
	if err != nil {
		return nil, err
	}
	src, _, err := planstore.Open(cfg.Home).Get(project, name)
	if err != nil {
		return nil, err
	}
	return plan.Load(src)
}

// startArgs is the command line that starts a ticket's stored plan: every batch, detached, its branch made
// first, after the run after when it is not "" (wave_start with prepare and after), or cut from the commit from
// when that is not "" (ticketFrom; never both).
func startArgs(name, after, from string) []string {
	args := []string{"run", mcp.StorePrefix + name, "--all"}
	if after != "" {
		args = append(args, "--after", after)
	}
	if from != "" {
		args = append(args, "--from", from)
	}
	return append(args, "--detach", "--prepare")
}

// startTicket starts the stored plan name in repo and returns its run id: the one wavego printed, else the
// repository's active (or, with after, waiting) run of the plan's prefix.
func startTicket(ctx context.Context, cfg config.Config, repo, name, after string) (string, error) {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		exe = "wavego"
	}
	from := ticketFrom(ctx, cfg, repo, name, after)
	stdout, stderr, exit, err := ticketRunner.Run(ctx, repo, exe, startArgs(name, after, from)...)
	if err != nil {
		return "", fmt.Errorf("start %s: %w", name, err)
	}
	if exit != 0 {
		return "", fmt.Errorf("wavego run %s failed (exit %d): %s", mcp.StorePrefix+name, exit, lastLines(stdout, stderr))
	}
	if id := ticketRunID.FindString(stdout); id != "" {
		return id, nil
	}
	if id := ticketRunID.FindString(stderr); id != "" {
		return id, nil
	}
	p, err := storedTicketPlan(cfg, repo, name)
	if err != nil {
		return "", fmt.Errorf("wavego run %s printed no run id, and the plan could not be read: %w", mcp.StorePrefix+name, err)
	}
	if id := findRun(cfg, repo, p.Prefix, after != ""); id != "" {
		return id, nil
	}
	return "", fmt.Errorf("wavego run %s started but printed no run id: %s", mcp.StorePrefix+name, lastLines(stdout, stderr))
}

// resumeArgs is the command line that resumes a ticket's run a signal interrupted (v2.13 D4).
func resumeArgs(run string) []string { return []string{"resume", run, "--detach"} }

// resumeTicket resumes run in repo in the background; a failed or refused resume is an error with what it
// printed.
func resumeTicket(ctx context.Context, repo, run string) error {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		exe = "wavego"
	}
	stdout, stderr, exit, err := ticketRunner.Run(ctx, repo, exe, resumeArgs(run)...)
	if err != nil {
		return fmt.Errorf("resume %s: %w", run, err)
	}
	if exit != 0 {
		return fmt.Errorf("wavego resume %s failed (exit %d): %s", run, exit, lastLines(stdout, stderr))
	}
	return nil
}

// findRun is the repository's active run of prefix, or with waiting its newest waiting one; "" when none.
func findRun(cfg config.Config, repo, prefix string, waiting bool) string {
	st, err := store.OpenWith(cfg.Home, store.Options{})
	if err != nil {
		return ""
	}
	defer st.Close()
	if waiting {
		if runs, err := st.Runs(core.RunFilter{Repo: repo, Prefix: prefix, Status: core.RunWaiting, Limit: 1}); err == nil && len(runs) > 0 {
			return runs[0].ID
		}
		return ""
	}
	if r, ok, err := st.Active(repo, prefix); err == nil && ok {
		return r.ID()
	}
	return ""
}

// landTicket starts the detached land of pull request pr with the owner's say-so; when the land named no run,
// it is the repository's active land.
func landTicket(ctx context.Context, cfg config.Config, repo string, pr int) (string, error) {
	run, err := ticketmerge.Land(ctx, repo, pr)
	if err != nil || run != "" {
		return run, err
	}
	return findRun(cfg, repo, core.LandPrefix, false), nil
}

// ticketRunInfo reads how a run stands from the store and its report.
func ticketRunInfo(cfg config.Config, id string) (tickets.RunInfo, error) {
	if id == "" {
		return tickets.RunInfo{}, errors.New("the ticket has no run")
	}
	st, err := store.OpenWith(cfg.Home, store.Options{})
	if err != nil {
		return tickets.RunInfo{}, err
	}
	defer st.Close()
	r, err := st.OpenRun(id)
	if err != nil {
		return tickets.RunInfo{}, err
	}
	v, err := report.Load(r)
	if err != nil {
		return tickets.RunInfo{}, err
	}
	return runInfoOf(v), nil
}

// runInfoOf is what the flow needs of a run's view.
func runInfoOf(v *report.View) tickets.RunInfo {
	s := v.State
	info := tickets.RunInfo{Status: s.Status, CostUSD: s.Usage().CostUSD, Reason: s.Reason, StopBy: s.StopBy}
	if v.PR != nil {
		info.PR = prNumber(v.PR.URL)
		info.PRURL = v.PR.URL
	}
	if s.Kind == core.RunKindLand || core.RunKind(s.Prefix) == core.RunKindLand {
		info.Merged = s.LandCounts().Merged > 0
		if !info.Merged {
			for _, b := range s.Batches {
				for _, p := range b.Packages {
					if r := strings.TrimSpace(p.Reason); r != "" {
						info.Reason = r
					}
				}
			}
		}
	}
	if s.Triage != nil && !s.Triage.Done {
		info.TriageRunning = true
	}
	if tr, ok := v.Triage(); ok {
		info.Cause, info.Next = tr.Cause, tr.Next
	}
	for _, b := range s.Batches {
		for _, p := range b.Packages {
			info.Notes = append(info.Notes, reportNotes(filepath.Join(v.Dir, "packages", string(p.ID), "report.md"))...)
		}
	}
	return info
}

// prNumber is the number at the end of a pull request's URL; 0 when there is none.
func prNumber(url string) int {
	n, err := strconv.Atoi(path.Base(strings.TrimRight(url, "/")))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// notePrefixes start the lines of a package report the review comment carries (SPEC F4).
var notePrefixes = []string{"how to try", "what to look at"}

// reportNotes returns the "how to try" and "what to look at" lines of a report, each without its label.
func reportNotes(file string) []string {
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(sc.Text()), "-*# "))
		lower := strings.ToLower(line)
		for _, p := range notePrefixes {
			if !strings.HasPrefix(lower, p) {
				continue
			}
			rest := strings.TrimSpace(strings.TrimLeft(line[len(p):], "*:? "))
			if rest != "" {
				out = append(out, rest)
			}
			break
		}
	}
	return out
}

// lastLines is the end of what a failed command printed, on one line.
func lastLines(stdout, stderr string) string {
	m := strings.TrimSpace(stderr)
	if m == "" {
		m = strings.TrimSpace(stdout)
	}
	if m == "" {
		return "no output"
	}
	lines := strings.Split(m, "\n")
	if len(lines) > 5 {
		lines = lines[len(lines)-5:]
	}
	return strings.Join(lines, "; ")
}
