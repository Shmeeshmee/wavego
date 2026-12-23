package config

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// Use is what a repository's sessions are for, as models.by_repo names it (v2.30 SPEC S2).
type Use string

// The uses of models.by_repo. UsePackage covers triage too; UseAll stands for the uses a repository does not
// list on their own.
const (
	UsePackage     Use = "package"
	UseIntegration Use = "integration"
	UseFix         Use = "fix"  // sessions of lands and deploys
	UseTest        Use = "test" // test runs
	UsePlan        Use = "plan" // planning a ticket
	UseAll         Use = "all"
)

// Uses are the uses in the order the messages name them.
var Uses = []Use{UsePackage, UseIntegration, UseFix, UseTest, UsePlan, UseAll}

// Where a choice came from: the words of INTERFACES §3.
const (
	fromProject = "project"
	fromMachine = "machine"
	fromClaude  = "claude"
)

// ModelEntry is the model and the effort of one use in one repository; an empty one is not set there.
type ModelEntry struct{ Model, Effort string }

// Models is models.by_repo: which model and effort a repository uses, per use.
type Models struct {
	ByRepo map[string]map[Use]ModelEntry // cleaned repository path -> use
}

// Choice is the model and the effort of a session below its plan, and where each came from: "project",
// "machine", or "claude" when nothing is set and the claude command decides.
type Choice struct{ Model, ModelFrom, Effort, EffortFrom string }

const modelEntryLike = "write it like /home/user/src/app:all=opus/high"

// ParseModels reads the entries of models.by_repo, blank ones left out. There is one error per wrong entry,
// which names it; the good entries stand. Paths are cleaned.
func ParseModels(entries []string) (Models, []error) {
	m := Models{ByRepo: map[string]map[Use]ModelEntry{}}
	var errs []error
	for _, e := range entries {
		if e = strings.TrimSpace(e); e == "" {
			continue
		}
		repo, use, entry, err := parseModelEntry(e)
		if err != nil {
			errs = append(errs, fmt.Errorf("models.by_repo: %w", err))
			continue
		}
		if _, dup := m.ByRepo[repo][use]; dup {
			errs = append(errs, fmt.Errorf("models.by_repo: %q lists %s for %s a second time; give each use one entry", e, use, repo))
			continue
		}
		if m.ByRepo[repo] == nil {
			m.ByRepo[repo] = map[Use]ModelEntry{}
		}
		m.ByRepo[repo][use] = entry
	}
	return m, errs
}

// parseModelEntry reads `<absolute repository path>:<use>=<model>[/<effort>]`, or `=/<effort>` for the effort
// alone. A path with a colon or an equals sign is refused, since the entry could be read in two ways. What
// follows the last slash of the value is always the effort.
func parseModelEntry(e string) (repo string, use Use, entry ModelEntry, err error) {
	fail := func(format string, a ...any) (string, Use, ModelEntry, error) {
		return "", "", ModelEntry{}, fmt.Errorf("%q: "+format, append([]any{e}, a...)...)
	}
	left, value, ok := strings.Cut(e, "=")
	if !ok {
		return fail("there is no equals sign; %s", modelEntryLike)
	}
	path, name, ok := strings.Cut(left, ":")
	path, use = strings.TrimSpace(path), Use(strings.TrimSpace(name))
	switch {
	case strings.Contains(value, "=") && (!ok || !slices.Contains(Uses, use)):
		return fail("a repository path with an equals sign cannot be listed, because the equals sign ends the use")
	case strings.Contains(name, ":"):
		return fail("a repository path with a colon cannot be listed, because the colon ends the path")
	case !ok:
		return fail("the use is missing after the path; %s", modelEntryLike)
	case !filepath.IsAbs(path):
		return fail("the repository is not an absolute path; %s", modelEntryLike)
	case !slices.Contains(Uses, use):
		return fail("%q is not a use; use one of %s", string(use), useNames())
	}
	model, effort, slash := value, "", false
	if i := strings.LastIndex(value, "/"); i >= 0 {
		model, effort, slash = value[:i], value[i+1:], true
	}
	model, effort = strings.TrimSpace(model), strings.TrimSpace(effort)
	switch {
	case model == "" && effort == "":
		return fail("it names no model and no effort; %s", modelEntryLike)
	case strings.ContainsAny(model, "= \t\r\n"):
		return fail("%q is not a model name: it holds a space or an equals sign", model)
	case slash && effort == "":
		return fail("the effort is missing after the slash; use one of %s", strings.Join(Efforts, ", "))
	}
	if slash {
		if err := CheckEffort(effort); err != nil {
			return fail("%w", err)
		}
	}
	return filepath.Clean(path), use, ModelEntry{Model: model, Effort: effort}, nil
}

func useNames() string {
	names := make([]string, len(Uses))
	for i, u := range Uses {
		names[i] = string(u)
	}
	return strings.Join(names, ", ")
}

// List writes the settings back as the entries ParseModels reads, sorted.
func (m Models) List() []string {
	out := []string{}
	for repo, uses := range m.ByRepo {
		for use, e := range uses {
			s := repo + ":" + string(use) + "=" + e.Model
			if e.Effort != "" {
				s += "/" + e.Effort
			}
			out = append(out, s)
		}
	}
	slices.Sort(out)
	return out
}

// ChoiceFor returns the model and the effort of a session in repo, its main checkout's path, where the plan
// names none (v2.30 SPEC S2). Each is looked up on its own: the repository's entry for the use, its entry for
// "all", for planning a ticket the machine's tickets.plan_model and tickets.plan_effort, the machine's
// run.model and run.effort, else nothing.
func (c Config) ChoiceFor(repo string, use Use) Choice {
	var uses map[Use]ModelEntry
	if repo != "" {
		uses = c.Models.ByRepo[filepath.Clean(repo)]
	}
	own, all := uses[use], uses[UseAll]
	var ticket ModelEntry
	if use == UsePlan {
		ticket = ModelEntry{Model: c.Tickets.PlanModel, Effort: c.Tickets.PlanEffort}
	}
	var ch Choice
	ch.Model, ch.ModelFrom = firstSet(own.Model, all.Model, ticket.Model, c.Run.Model)
	ch.Effort, ch.EffortFrom = firstSet(own.Effort, all.Effort, ticket.Effort, c.Run.Effort)
	return ch
}

// firstSet returns the first value that is set and where it came from.
func firstSet(own, all, ticket, run string) (value, from string) {
	switch {
	case own != "":
		return own, fromProject
	case all != "":
		return all, fromProject
	case ticket != "":
		return ticket, fromMachine
	case run != "":
		return run, fromMachine
	}
	return "", fromClaude
}
