package land

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/billing"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/core/forgetest"
	"github.com/Shmeeshmee/wavego/internal/landrule"
	"github.com/Shmeeshmee/wavego/internal/notify"
)

const (
	orgRepoJSON  = `{"full_name":"acme/example-app","owner":{"login":"acme","type":"Organization"}}`
	userRepoJSON = `{"full_name":"someone/example-app","owner":{"login":"someone","type":"User"}}`
	orgLink      = "https://github.com/organizations/acme/settings/billing"
	userLink     = "https://github.com/settings/billing"
)

// billingNotes records the billing notifications a land sends.
type billingNotes struct {
	mu   sync.Mutex
	msgs []notify.Message
}

func catchBilling(t *testing.T) *billingNotes {
	n := &billingNotes{}
	sendNotify = func(_ context.Context, _ config.Notify, _ core.Runner, m notify.Message) []notify.Result {
		if m.Kind == "billing" {
			n.mu.Lock()
			n.msgs = append(n.msgs, m)
			n.mu.Unlock()
		}
		return nil
	}
	return n
}

func (n *billingNotes) all() []notify.Message {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]notify.Message(nil), n.msgs...)
}

// billingPR adds a pull request with its URL.
func billingPR(w *world, n int, head string) {
	p := w.pr(n, head, "main")
	p.URL = fmt.Sprintf("https://github.com/acme/example-app/pull/%d", n)
	w.forge.Lock()
	w.forge.PRs[n] = p
	w.forge.Unlock()
	w.decide(n, landrule.Decision{Action: landrule.Merge, Answer: landrule.AnswerApproved})
}

// project is the land's project, as its run says.
func project(w *world, id string) string {
	for _, e := range w.events(id) {
		if e.Type == core.EvRunStarted {
			var d core.RunStartedData
			_ = e.Decode(&d)
			return d.Project
		}
	}
	w.t.Fatal("no run.started")
	return ""
}

func countType(w *world, id, typ string) int {
	n := 0
	for _, e := range w.events(id) {
		if e.Type == typ {
			n++
		}
	}
	return n
}

// TestBillingOneNotificationForThree: three pull requests blocked by billing in one land tell the owner once,
// with the keep-going wording and the organization's link; each merge on local checks is in merged_local.
func TestBillingOneNotificationForThree(t *testing.T) {
	w := newWorld(t)
	notes := catchBilling(t)
	w.git.On("gh api repos/{owner}/{repo}", core.Response{Stdout: orgRepoJSON})
	for _, n := range []int{3, 4, 5} {
		billingPR(w, n, fmt.Sprintf("feat/b%d", n))
		blocked(w, n, "make test\n")
	}
	id, err := w.land(Options{PRs: []int{3, 4, 5}})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{3, 4, 5} {
		if f := w.final(id, n); f.Verdict != core.VerdictMerged {
			t.Fatalf("#%d %+v", n, f)
		}
	}
	msgs := notes.all()
	want := billing.StartText("acme/example-app", orgLink, false)
	if len(msgs) != 1 || msgs[0].BodyText != want || msgs[0].TitleText != "wavego · "+project(w, id)+" · billing" {
		t.Fatalf("notifications %+v", msgs)
	}
	if !strings.Contains(want, "nothing is waiting on you") {
		t.Fatal(want)
	}
	gh := 0
	for _, l := range w.git.Lines() {
		if strings.HasPrefix(l, "gh api repos/") {
			gh++
		}
	}
	if gh != 1 {
		t.Fatalf("the owner was read %d times", gh)
	}
	if c := countType(w, id, core.EvBillingBlocked); c != 1 {
		t.Fatalf("%d billing.blocked", c)
	}
	m, ok, err := billing.Load(w.cfg.Home, project(w, id))
	if !ok || err != nil || !m.Notified || m.Waiting || m.Link != orgLink || !strings.Contains(m.Reason, "spending limit") ||
		m.BlockedSince.IsZero() {
		t.Fatalf("%+v %v %v", m, ok, err)
	}
	var nums []int
	for _, g := range m.MergedLocal {
		nums = append(nums, g.Number)
		if g.URL != fmt.Sprintf("https://github.com/acme/example-app/pull/%d", g.Number) || g.At.IsZero() {
			t.Fatalf("merged_local %+v", m.MergedLocal)
		}
	}
	if len(nums) != 3 {
		t.Fatalf("merged_local %v", nums)
	}
}

// TestBillingWaitingWhenOff: with land.keep_going_billing off the owner is told the pull requests wait on
// them, with the user's billing page for a repository a user owns.
func TestBillingWaitingWhenOff(t *testing.T) {
	w := newWorld(t)
	notes := catchBilling(t)
	off := false
	w.cfg.Land.KeepGoingBilling = &off
	w.git.On("gh api repos/{owner}/{repo}", core.Response{Stdout: userRepoJSON})
	billingPR(w, 3, "feat/demo")
	blocked(w, 3, "make test\n")
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 3); f.Verdict != core.VerdictWaiting || f.Stage != core.StageCIBlocked ||
		!strings.Contains(f.Reason, "land.keep_going_billing is off") {
		t.Fatalf("%+v", f)
	}
	msgs := notes.all()
	want := "GitHub billing is blocking CI on someone/example-app. someone/example-app's pull requests are waiting on you " +
		"until CI runs again. https://github.com/settings/billing"
	if len(msgs) != 1 || msgs[0].BodyText != want {
		t.Fatalf("notifications %+v", msgs)
	}
	m, ok, _ := billing.Load(w.cfg.Home, project(w, id))
	if !ok || !m.Waiting || m.Link != userLink || len(m.MergedLocal) != 0 {
		t.Fatalf("%+v", m)
	}
}

// TestBillingWaitingAfterProtected: a merge on local checks refused for required checks tells the owner, once,
// that the pull requests wait on them.
func TestBillingWaitingAfterProtected(t *testing.T) {
	w := newWorld(t)
	notes := catchBilling(t)
	w.git.On("gh api repos/{owner}/{repo}", core.Response{Stdout: orgRepoJSON})
	billingPR(w, 3, "feat/demo")
	blocked(w, 3, "make test\n")
	w.forge.Errs["Merge 3"] = errors.New(`GraphQL: Required status check "test" is expected. (mergePullRequest)`)
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 3); f.Verdict != core.VerdictWaiting || f.Stage != core.StageProtected {
		t.Fatalf("%+v", f)
	}
	msgs := notes.all()
	if len(msgs) == 0 || msgs[len(msgs)-1].BodyText != billing.StartText("acme/example-app", orgLink, true) {
		t.Fatalf("notifications %+v", msgs)
	}
	m, ok, _ := billing.Load(w.cfg.Home, project(w, id))
	if !ok || !m.Waiting || len(m.MergedLocal) != 0 {
		t.Fatalf("%+v", m)
	}

	// A second land with the same refusal does not tell the owner again.
	n := len(msgs)
	if _, err := w.land(Options{PRs: []int{3}}); err != nil {
		t.Fatal(err)
	}
	if got := notes.all(); len(got) != n {
		t.Fatalf("told again: %+v", got[n:])
	}
}

// TestBillingClearedWhenCheckRan: a land that reads a check that ran tells the owner CI runs again, listing
// what merged on local checks, and clears the mark.
func TestBillingClearedWhenCheckRan(t *testing.T) {
	w := newWorld(t)
	notes := catchBilling(t)
	w.git.On("gh api repos/{owner}/{repo}", core.Response{Stdout: orgRepoJSON})
	billingPR(w, 3, "feat/demo") // its checks pass
	billingPR(w, 4, "feat/other")
	// The project is the land's: a first land, with no mark, tells it.
	first, err := w.land(Options{PRs: []int{4}})
	if err != nil {
		t.Fatal(err)
	}
	proj := project(w, first)
	if len(notes.all()) != 0 {
		t.Fatalf("no mark, told %+v", notes.all())
	}
	at := w.clock.Now().Add(-time.Hour)
	if err := billing.Save(w.cfg.Home, proj, billing.Mark{BlockedSince: at, Reason: "spending limit", Link: orgLink, Notified: true,
		MergedLocal: []billing.Merged{{Number: 12, URL: "https://github.com/acme/example-app/pull/12", At: at},
			{Number: 15, URL: "https://github.com/acme/example-app/pull/15", At: at}}}); err != nil {
		t.Fatal(err)
	}
	id, err := w.land(Options{PRs: []int{3}})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 3); f.Verdict != core.VerdictMerged {
		t.Fatalf("%+v", f)
	}
	want := "CI runs again on acme/example-app. Merged on local checks while billing was blocked: " +
		"#12 https://github.com/acme/example-app/pull/12, #15 https://github.com/acme/example-app/pull/15."
	msgs := notes.all()
	if len(msgs) != 1 || msgs[0].BodyText != want {
		t.Fatalf("notifications %+v", msgs)
	}
	if _, ok, _ := billing.Load(w.cfg.Home, proj); ok {
		t.Fatal("the mark is still there")
	}
	var d core.BillingClearedData
	for _, e := range w.events(id) {
		if e.Type == core.EvBillingCleared {
			_ = e.Decode(&d)
		}
	}
	if !reflect.DeepEqual(d.MergedLocal, []int{12, 15}) {
		t.Fatalf("billing.cleared %+v", d)
	}
}

// TestBillingNoMarkNoNotice: checks that pass with no mark tell the owner nothing and read no owner.
func TestBillingNoMarkNoNotice(t *testing.T) {
	w := newWorld(t)
	notes := catchBilling(t)
	billingPR(w, 3, "feat/demo")
	if _, err := w.land(Options{PRs: []int{3}}); err != nil {
		t.Fatal(err)
	}
	if len(notes.all()) != 0 {
		t.Fatalf("%+v", notes.all())
	}
	for _, l := range w.git.Lines() {
		if strings.HasPrefix(l, "gh ") {
			t.Fatalf("ran %s", l)
		}
	}
}

// TestCopilotBlocked: the mark counts while the setting is on; a review or comment by Copilot naming a
// billing or limit reason counts either way; anyone else's words do not.
func TestCopilotBlocked(t *testing.T) {
	home := t.TempDir()
	mk := func(keep bool) (*pr, *forgetest.Fake) {
		f := forgetest.New(me)
		cfg := config.Default()
		cfg.Home = home
		cfg.Land.KeepGoingBilling = &keep
		r := &runner{d: Deps{Cfg: cfg, Forge: f}, project: "example-app"}
		return &pr{r: r, p: core.PullRequest{Number: 3}, id: core.LandPkg(3)}, f
	}
	x, _ := mk(true)
	if ok, why := x.copilotBlocked(); ok {
		t.Fatalf("nothing blocks: %s", why)
	}
	if err := billing.Save(home, "example-app", billing.Mark{Reason: "spending limit"}); err != nil {
		t.Fatal(err)
	}
	if ok, why := x.copilotBlocked(); !ok || !strings.Contains(why, "spending limit") {
		t.Fatalf("marked, on: %v %s", ok, why)
	}
	x, f := mk(false)
	if ok, _ := x.copilotBlocked(); ok {
		t.Fatal("marked, off: blocked")
	}
	f.ReviewsOf[3] = []core.Review{{Author: "someone", Body: "the billing module looks fine"}}
	f.CommentsOf[3] = []core.Comment{{Author: "someone", Body: "quota?"}}
	if ok, _ := x.copilotBlocked(); ok {
		t.Fatal("a person's words count")
	}
	f.ReviewsOf[3] = append(f.ReviewsOf[3], core.Review{Author: "copilot-pull-request-reviewer[bot]", Bot: true,
		Body: "Copilot could not review: you have used your Premium Requests"})
	if ok, why := x.copilotBlocked(); !ok || !strings.Contains(why, "premium requests") {
		t.Fatalf("review: %v %s", ok, why)
	}
	f.ReviewsOf[3] = nil
	f.CommentsOf[3] = append(f.CommentsOf[3], core.Comment{Author: "Copilot", Bot: true, Body: "Usage limit reached"})
	if ok, why := x.copilotBlocked(); !ok || !strings.Contains(why, "usage limit") {
		t.Fatalf("comment: %v %s", ok, why)
	}
}
