package tickets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The status labels wavego puts on an issue and takes off it itself (SPEC L2).
const (
	LabelWorking  = "wavego:working"
	LabelQuestion = "wavego:question"
	LabelReview   = "wavego:review"
	LabelBlocked  = "wavego:blocked"
	LabelMerged   = "wavego:merged"
)

// EventsFile is the machine's events.jsonl under $WAVEGO_HOME, where the ticket events go (SPEC D1).
const EventsFile = "events.jsonl"

// EventsPath returns the machine's events.jsonl.
func EventsPath(home string) string { return filepath.Join(home, EventsFile) }

// AppendEvent adds one event as a line to the machine's events.jsonl; an event without a time gets now.
func AppendEvent(home string, e core.Event) error {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	b, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("tickets: event %s: %w", e.Type, err)
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		return fmt.Errorf("tickets: event %s: %w", e.Type, err)
	}
	f, err := os.OpenFile(EventsPath(home), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("tickets: event %s: %w", e.Type, err)
	}
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("tickets: event %s: %w", e.Type, err)
	}
	return nil
}

// PollDeps is what Poll needs. The embedded Deps (forge, store home, config, clock and the flow's functions)
// is what Poll hands to Advance.
type PollDeps struct {
	Deps
	// Advance moves one known ticket on; nil: tickets.Advance.
	Advance func(ctx context.Context, d Deps, t core.Ticket) (core.Ticket, error)
	// Emit records a ticket event; nil: AppendEvent to the machine's events.jsonl.
	Emit func(e core.Event) error
}

// PollOptions are the flags of wavego tickets poll.
type PollOptions struct {
	Repo   string // only this repository of tickets.repos; "": all of them
	DryRun bool   // say what would be done, change nothing: no label, no file, no event, no lock, no Advance
}

// PollAction is one thing a poll did, or in a dry run would do, to one ticket.
type PollAction struct {
	Repo   string
	Number int
	Key    string           // the Jira key; "" for a GitHub issue (v2.15)
	State  core.TicketState // the state the ticket is in after it
	Text   string
}

func (a PollAction) String() string {
	return fmt.Sprintf("%s %s: %s", filepath.Base(a.Repo), core.Ticket{Number: a.Number, Key: a.Key}.Ref(), a.Text)
}

// PollResult is what one poll did, in order.
type PollResult struct {
	Actions []PollAction
}

// Poll looks once at the labelled issues of each repository of tickets.repos (SPEC P1 to P4): it claims each
// new issue a trusted login labelled (L3: wavego:working, saved as picked, ticket.picked), records once as
// ignored one labelled by anyone else (writing nothing on GitHub), drops a known ticket whose issue was closed
// or lost its label, then calls Advance for every known ticket. Only one poll runs at a time (P2): another
// gives ErrPollRunning. A failure in one repository or ticket does not stop the others; they come back joined.
func Poll(ctx context.Context, d PollDeps, o PollOptions) (PollResult, error) {
	var res PollResult
	if d.Forge == nil {
		return res, errors.New("tickets: poll: no forge")
	}
	repos := d.Config.Repos
	if o.Repo != "" {
		r := filepath.Clean(o.Repo)
		if !slices.Contains(repos, r) {
			return res, fmt.Errorf("tickets: %s is not in tickets.repos", r)
		}
		repos = []string{r}
	}
	if !o.DryRun {
		release, err := LockPoll(d.Home)
		if err != nil {
			return res, err
		}
		defer release()
	}
	var errs []error
	for _, repo := range repos {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		p := &poller{d: d, repo: repo, project: filepath.Base(repo), dry: o.DryRun, res: &res}
		errs = append(errs, p.run(ctx)...)
	}
	return res, errors.Join(errs...)
}

// poller is one repository's part of a poll.
type poller struct {
	d             PollDeps
	repo, project string
	dry           bool
	res           *PollResult
	forge         core.IssueForge
	trusted       []string
	jira          bool // the repository takes its tickets from a Jira project (v2.15 J1)
}

func (p *poller) now() time.Time {
	if p.d.Now != nil {
		return p.d.Now()
	}
	return time.Now()
}

func (p *poller) errf(format string, args ...any) error {
	return fmt.Errorf("%s: "+format, append([]any{p.repo}, args...)...)
}

func (p *poller) act(t core.Ticket, done, would string) {
	text := done
	if p.dry {
		text = would
	}
	p.res.Actions = append(p.res.Actions, PollAction{Repo: p.repo, Number: t.Number, Key: t.Key, State: t.State, Text: text})
}

// save stores the ticket and emits typ for it; a dry run does neither.
func (p *poller) save(t core.Ticket, typ string) error {
	if p.dry {
		return nil
	}
	if err := Save(p.d.Home, p.project, t); err != nil {
		return p.errf("%w", err)
	}
	if typ == "" {
		return nil
	}
	e := core.NewEvent(typ, core.TicketEventData{Repo: t.Repo, Number: t.Number, State: t.State, Run: t.Run, PR: t.PR, Reason: t.Reason})
	e.Time = t.Updated
	emit := p.d.Emit
	if emit == nil {
		emit = func(e core.Event) error { return AppendEvent(p.d.Home, e) }
	}
	if err := emit(e); err != nil {
		return p.errf("%s: %w", t.Ref(), err)
	}
	return nil
}

func (p *poller) run(ctx context.Context) []error {
	cfg := p.d.Config
	f, err := p.d.Forge(p.repo)
	if err != nil {
		return []error{p.errf("%w", err)}
	}
	p.forge = f
	p.jira = cfg.JiraProject(p.repo) != ""
	if p.trusted, err = TrustedFor(f, cfg, p.repo); err != nil {
		return []error{p.errf("%w", err)}
	}
	issues := map[int]core.Issue{}
	carries := map[string]map[int]bool{cfg.Label: {}, cfg.MergeLabel: {}}
	for _, label := range []string{cfg.Label, cfg.MergeLabel} {
		list, err := f.LabeledIssues(label)
		if err != nil {
			return []error{p.errf("issues labelled %s: %w", label, err)}
		}
		for _, iss := range list {
			issues[iss.Number] = iss
			carries[label][iss.Number] = true
		}
	}
	all, err := List(p.d.Home, p.project)
	if err != nil {
		return []error{p.errf("%w", err)}
	}
	known := map[int]core.Ticket{}
	for _, t := range all {
		if t.Repo == "" || filepath.Clean(t.Repo) == p.repo {
			known[t.Number] = t
		}
	}
	var errs []error
	for _, n := range sortedKeys(issues) {
		t, err := p.labelled(issues[n], known, carries[cfg.Label][n], carries[cfg.MergeLabel][n])
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if t.Number > 0 {
			known[n] = t
		}
	}
	for _, n := range sortedKeys(known) {
		if _, ok := issues[n]; ok {
			continue
		}
		t, err := p.unlabelled(known[n])
		if err != nil {
			errs = append(errs, err)
			continue
		}
		known[n] = t
	}
	for _, n := range sortedKeys(known) {
		if err := p.advance(ctx, known[n]); err != nil {
			errs = append(errs, err)
		}
	}
	return errs
}

// labelled handles one open issue that carries label or merge_label. It returns the ticket as it stands after,
// or a zero ticket when there is none.
func (p *poller) labelled(iss core.Issue, known map[int]core.Ticket, hasLabel, hasMerge bool) (core.Ticket, error) {
	cfg := p.d.Config
	n := iss.Number
	t, isKnown := known[n]
	if isKnown && t.State != core.TicketIgnored && t.State != core.TicketDropped {
		return p.keepInStep(t, iss, hasMerge)
	}
	label := cfg.Label
	if !hasLabel {
		label = cfg.MergeLabel // merge_label implies label (L4)
	}
	ref := p.newTicket(iss).Ref()
	by, ok, err := checkLabel(p.forge, n, ref, label, p.trusted)
	if err != nil {
		return core.Ticket{}, p.errf("%w", err)
	}
	if !ok {
		if isKnown {
			return t, nil // ignored stays ignored, recorded once; dropped stays dropped
		}
		listed := len(cfg.Trusted) > 0
		if p.jira {
			listed = len(cfg.JiraTrusted) > 0
		}
		t = p.newTicket(iss)
		t.LabeledBy, t.State, t.Reason, t.Updated = by, core.TicketIgnored, untrustedReason(by, label, listed, p.jira), p.now()
		if err := p.save(t, core.EventTicketIgnored); err != nil {
			return core.Ticket{}, err
		}
		p.act(t, "ignored: "+t.Reason, "would ignore: "+t.Reason)
		return t, nil
	}
	merge := hasMerge
	if hasMerge && label != cfg.MergeLabel {
		if _, merge, err = checkLabel(p.forge, n, ref, cfg.MergeLabel, p.trusted); err != nil {
			return core.Ticket{}, p.errf("%w", err)
		}
	}
	if !p.dry {
		if err := p.forge.AddLabels(n, LabelWorking); err != nil {
			return core.Ticket{}, p.errf("claim %s: add %s: %w", ref, LabelWorking, err)
		}
	}
	t = p.newTicket(iss)
	t.LabeledBy, t.Merge, t.State, t.Updated = by, merge, core.TicketPicked, p.now()
	if err := p.save(t, core.EventTicketPicked); err != nil {
		return core.Ticket{}, err
	}
	what := "picked, labelled by " + by
	if merge {
		what += ", may be merged"
	}
	if isKnown {
		what += " (labelled again after it was " + string(known[n].State) + ")"
	}
	p.act(t, what, "would pick: labelled by "+by+", would add "+LabelWorking)
	return t, nil
}

// newTicket is the ticket of a new issue, before its state: the repository, the number, the title, the
// address and, for a Jira project, the key and the source.
func (p *poller) newTicket(iss core.Issue) core.Ticket {
	t := core.Ticket{Repo: p.repo, Number: iss.Number, Title: iss.Title, URL: iss.URL}
	if p.jira {
		t.Key, t.Source = iss.Key, core.TicketSourceJira
	}
	return t
}

// keepInStep updates a ticket in the flow from its issue: the title, the Jira key (an issue moved to another
// project gets a new one), and whether merge_label counts (L4).
func (p *poller) keepInStep(t core.Ticket, iss core.Issue, hasMerge bool) (core.Ticket, error) {
	merge := false
	if hasMerge {
		var err error
		if _, merge, err = checkLabel(p.forge, iss.Number, t.Ref(), p.d.Config.MergeLabel, p.trusted); err != nil {
			return t, p.errf("%w", err)
		}
	}
	key, url := t.Key, t.URL
	if p.jira && iss.Key != "" {
		key, url = iss.Key, iss.URL
	}
	if merge == t.Merge && iss.Title == t.Title && key == t.Key && url == t.URL {
		return t, nil
	}
	was := t.Merge
	t.Merge, t.Title, t.Key, t.URL, t.Updated = merge, iss.Title, key, url, p.now()
	if err := p.save(t, ""); err != nil {
		return t, err
	}
	switch {
	case merge && !was:
		p.act(t, p.d.Config.MergeLabel+" counts now: may be merged", "would note "+p.d.Config.MergeLabel)
	case !merge && was:
		p.act(t, p.d.Config.MergeLabel+" no longer counts: the pull request waits for the owner", "would note "+p.d.Config.MergeLabel+" is gone")
	}
	return t, nil
}

// unlabelled handles a known ticket whose issue is not among the open labelled ones: closed, or its label
// was removed (P4). It is dropped unless it is already done with, or being merged: the merge itself closes the
// issue through `Closes #n`, and Advance still has to move the ticket to merged. A Jira issue whose status is
// in the Done category is closed (the Jira forge reports it so, v2.15 J3).
func (p *poller) unlabelled(t core.Ticket) (core.Ticket, error) {
	switch t.State {
	case core.TicketDropped, core.TicketIgnored, core.TicketMerged, core.TicketMerging:
		return t, nil
	}
	iss, err := p.forge.Issue(t.Number)
	if err != nil {
		return t, p.errf("%s: %w", t.Ref(), err)
	}
	cfg := p.d.Config
	reason := "the issue was closed"
	if p.jira {
		reason = "the issue's status is in the Done category"
	}
	if iss.State != core.IssueClosed {
		if slices.Contains(iss.Labels, cfg.Label) || slices.Contains(iss.Labels, cfg.MergeLabel) {
			return t, nil // labelled after the list was read: the next poll sees it
		}
		reason = "the label " + cfg.Label + " was removed"
	}
	was := t.State
	t.State, t.Reason, t.Updated = core.TicketDropped, reason, p.now()
	if err := p.save(t, core.EventTicketDropped); err != nil {
		return t, err
	}
	p.act(t, fmt.Sprintf("dropped (was %s): %s", was, reason), "would drop: "+reason)
	return t, nil
}

// advance calls Advance for a known ticket and stores what changed; a dry run does not call it.
func (p *poller) advance(ctx context.Context, t core.Ticket) error {
	if p.dry {
		switch t.State {
		case core.TicketDropped, core.TicketIgnored, core.TicketMerged:
		default:
			p.act(t, "", "would move it on from "+string(t.State))
		}
		return nil
	}
	adv := p.d.Advance
	if adv == nil {
		adv = Advance
	}
	nt, err := adv(ctx, p.d.Deps, t)
	if err != nil {
		return p.errf("%s: move on from %s: %w", t.Ref(), t.State, err)
	}
	if reflect.DeepEqual(nt, t) {
		return nil
	}
	if err := Save(p.d.Home, p.project, nt); err != nil {
		return p.errf("%w", err)
	}
	if nt.State != t.State {
		p.act(nt, fmt.Sprintf("%s -> %s", t.State, nt.State), "")
	}
	return nil
}

func untrustedReason(by, label string, listed, jira bool) string {
	switch {
	case by == "":
		return "no labeled event found for " + label
	case listed && jira:
		return "labelled " + label + " by " + by + ", who is not in tickets.jira_trusted"
	case listed:
		return "labelled " + label + " by " + by + ", who is not in tickets.trusted"
	case jira:
		return "labelled " + label + " by " + by + ", not the account the Jira token belongs to"
	default:
		return "labelled " + label + " by " + by + ", not the login gh is signed in as"
	}
}

func sortedKeys[V any](m map[int]V) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}
