package land

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/Shmeeshmee/wavego/internal/billing"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/notify"
)

// Billing down (v2.14 SPEC B1-B3): the repository's mark in $WAVEGO_HOME/billing/<project>.json, the
// notifications that tell the owner once, and whether Copilot counts as blocked.

// billingMu serialises the reads and writes of the marks: the pull requests of a land, and lands of one
// process, change them at once.
var billingMu sync.Mutex

// ghRepo is what `gh api repos/{owner}/{repo}` told a land: read once per land.
type ghRepo struct {
	read bool
	name string // owner/name, "" when the read failed
	org  bool
	link string
}

// billingRepos holds each land's read of its repository, under billingMu.
var billingRepos = map[*runner]*ghRepo{}

// billingRepo reads the repository's name and owner type, once per land; billingMu is held. A failed read
// leaves name "" and link the user's billing page.
func (r *runner) billingRepo() *ghRepo {
	g := billingRepos[r]
	if g != nil {
		return g
	}
	g = &ghRepo{read: true, link: billing.UserLink}
	billingRepos[r] = g
	out, stderr, code, err := r.d.Runner.Run(context.WithoutCancel(r.ctx), r.root, "gh", "api", "repos/{owner}/{repo}")
	var v struct {
		FullName string `json:"full_name"`
		Owner    struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"owner"`
	}
	switch {
	case err != nil || code != 0:
		r.say("reading the repository's owner for the billing link failed (%s); linking the account's billing page",
			orDefault(strings.TrimSpace(stderr), fmt.Sprint(err, " exit ", code)))
		return g
	case json.Unmarshal([]byte(out), &v) != nil || v.FullName == "":
		return g
	}
	g.name, g.org = v.FullName, strings.EqualFold(v.Owner.Type, "Organization")
	g.link = billing.Link(v.Owner.Login, g.org)
	return g
}

// billingName is the repository's name in the texts: owner/name, else the project.
func (r *runner) billingName() string {
	if g := r.billingRepo(); g.name != "" {
		return g.name
	}
	return r.project
}

// billingLoad reads the mark; a failure is a warning and reads as no mark.
func (x *pr) billingLoad() (billing.Mark, bool) {
	r := x.r
	m, ok, err := billing.Load(r.d.Cfg.Home, r.project)
	if err != nil {
		r.warn(x.id, fmt.Sprintf("#%d: %v", x.p.Number, err))
		return billing.Mark{}, false
	}
	return m, ok
}

func (x *pr) billingSave(m billing.Mark) {
	if err := billing.Save(x.r.d.Cfg.Home, x.r.project, m); err != nil {
		x.r.warn(x.id, fmt.Sprintf("#%d: %v", x.p.Number, err))
	}
}

// billingMark reads the mark, or makes it for reason and records billing.blocked; billingMu is held. The
// link is read once and kept in the mark.
func (x *pr) billingMark(reason string) billing.Mark {
	r := x.r
	m, ok := x.billingLoad()
	if !ok {
		m = billing.Mark{BlockedSince: r.d.Clock.Now(), Reason: reason}
	}
	if m.Link == "" {
		if g := r.billingRepo(); g.name != "" {
			m.Link = g.link
		}
	}
	if !ok {
		x.ev(core.EvBillingBlocked, core.BillingBlockedData{PR: x.p.Number, Reason: reason, Link: m.Link})
		r.say("#%d: GitHub billing blocks CI on this repository; marked", x.p.Number)
	}
	return m
}

// billingLink is the mark's link, else what the land read.
func (r *runner) billingLink(m billing.Mark) string {
	if m.Link != "" {
		return m.Link
	}
	return r.billingRepo().link
}

// billingNotify tells the owner, with the billing title and text as they are.
func (r *runner) billingNotify(text string) {
	m := notify.Message{Kind: "billing", RunID: r.id, Project: r.project, Plan: core.LandPrefix, Status: "billing",
		Reason: text, TitleText: billing.Title(r.project), BodyText: text}
	for _, res := range sendNotify(context.WithoutCancel(r.ctx), r.d.Cfg.Notify, r.d.Runner, m) {
		r.emitData(core.EvNotifySent, "", core.NotifySentData{Kind: res.Kind, OK: res.OK})
	}
}

// billingBlocked is told that waitCI found the checks blocked on the forge, for reason: the first land that
// finds it marks the repository and tells the owner once (SPEC B3). A land with the setting off tells them
// again, once, when they were told nothing waits on them.
func (x *pr) billingBlocked(reason string) {
	r := x.r
	billingMu.Lock()
	defer billingMu.Unlock()
	m := x.billingMark(reason)
	waiting := !r.d.Cfg.Land.KeepGoing()
	if !m.Notified || (waiting && !m.Waiting) {
		r.billingNotify(billing.StartText(r.billingName(), r.billingLink(m), waiting))
		m.Notified, m.Waiting = true, waiting
	}
	x.billingSave(m)
}

// billingRan is told that waitCI returned with a check that ran (passed or failed, not blocked): a marked
// repository is told CI runs again, with what merged on local checks meanwhile, and the mark is cleared.
func (x *pr) billingRan() {
	r := x.r
	billingMu.Lock()
	defer billingMu.Unlock()
	m, ok := x.billingLoad()
	if !ok {
		return
	}
	r.billingNotify(billing.EndText(r.billingName(), m.MergedLocal))
	if err := billing.Clear(r.d.Cfg.Home, r.project); err != nil {
		r.warn(x.id, fmt.Sprintf("#%d: %v", x.p.Number, err))
	}
	var nums []int
	for _, g := range m.MergedLocal {
		nums = append(nums, g.Number)
	}
	x.ev(core.EvBillingCleared, core.BillingClearedData{PR: x.p.Number, MergedLocal: nums})
	r.say("#%d: CI runs again on this repository; the billing mark is cleared", x.p.Number)
}

// billingMerged is told that the pull request was merged on local checks: it is added to the mark's
// merged_local.
func (x *pr) billingMerged() {
	r := x.r
	billingMu.Lock()
	defer billingMu.Unlock()
	reason := ""
	if x.local != nil {
		reason = x.local.reason
	}
	m := x.billingMark(reason)
	m.MergedLocal = append(m.MergedLocal, billing.Merged{Number: x.p.Number, URL: x.p.URL, At: r.d.Clock.Now()})
	x.billingSave(m)
}

// billingProtected is told that the forge refused the merge because the base requires checks. When CI was
// blocked by billing (the pull request ran its checks here, or the repository is marked), the owner is told
// once that pull requests wait on them.
func (x *pr) billingProtected() {
	r := x.r
	billingMu.Lock()
	defer billingMu.Unlock()
	_, marked := x.billingLoad()
	if !marked && x.local == nil {
		return
	}
	reason := ""
	if x.local != nil {
		reason = x.local.reason
	}
	m := x.billingMark(reason)
	if !m.Notified || !m.Waiting {
		r.billingNotify(billing.StartText(r.billingName(), r.billingLink(m), true))
		m.Notified, m.Waiting = true, true
	}
	x.billingSave(m)
}

// copilotBlocked reports whether Copilot counts as blocked by billing (SPEC B2), with the reason; waitCopilot
// asks it before waiting. Blocked: the repository is marked while land.keep_going_billing is on, or a review
// or comment by Copilot names a billing or limit reason.
func (x *pr) copilotBlocked() (bool, string) {
	r := x.r
	if r.d.Cfg.Land.KeepGoing() {
		billingMu.Lock()
		m, ok := x.billingLoad()
		billingMu.Unlock()
		if ok {
			return true, "GitHub billing blocks CI on this repository: " + orDefault(m.Reason, "the account cannot run checks")
		}
	}
	reviews, err := r.d.Forge.Reviews(x.p.Number)
	if err != nil {
		r.say("#%d: reading the reviews for Copilot's billing failed: %v", x.p.Number, err)
	}
	for _, v := range reviews {
		if billing.IsCopilot(v.Author) {
			if p := billing.CopilotReason(v.Body); p != "" {
				return true, "Copilot's review names " + p
			}
		}
	}
	comments, err := r.d.Forge.Comments(x.p.Number)
	if err != nil {
		r.say("#%d: reading the comments for Copilot's billing failed: %v", x.p.Number, err)
	}
	for _, c := range comments {
		if billing.IsCopilot(c.Author) {
			if p := billing.CopilotReason(c.Body); p != "" {
				return true, "Copilot's comment names " + p
			}
		}
	}
	return false, ""
}
