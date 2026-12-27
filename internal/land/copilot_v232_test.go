package land

import (
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
	"github.com/Shmeeshmee/wavego/internal/landrule"
	prpub "github.com/Shmeeshmee/wavego/internal/pr"
)

// listsForge is the fake forge whose requested reviewers are read by the real one from GitHub's two answers.
type listsForge struct {
	core.Forge
	real core.Forge
}

func (l listsForge) RequestedReviewers(number int) ([]string, error) {
	return l.real.RequestedReviewers(number)
}

// lists makes the land read the requested reviewers from the REST answer and the GraphQL answer given.
func lists(w *world, restLogins string, gql core.Response) {
	r := &core.FakeRunner{}
	r.On("gh api repos/{owner}/{repo}/pulls/7/requested_reviewers", core.Response{Stdout: `{"users":[` + restLogins + `],"teams":[]}`})
	r.On("gh api graphql", gql)
	w.forgeWrap = func(f core.Forge) core.Forge { return listsForge{Forge: f, real: forge.New(w.repo.root, r)} }
}

func pendingAnswer(nodes string) core.Response {
	return core.Response{Stdout: `{"data":{"repository":{"pullRequest":{"reviewRequests":{"nodes":[` + nodes + `]}}}}}`}
}

// openedBy records a finished plan run of the repository that opened pull request 7 with that Copilot outcome.
func openedBy(t *testing.T, w *world, copilot string) {
	t.Helper()
	run, err := w.st.CreateRun(core.RunMeta{Project: "example-app", Repo: w.repo.root, Prefix: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []core.Event{
		core.NewEvent(core.EvRunStarted, core.RunStartedData{}),
		core.NewEvent(core.EvPROpened, core.PROpenedData{Mode: core.PRPlan, URL: "https://example.test/pull/7", Copilot: copilot}),
		// A later pull request of the same run is the one its history line names.
		core.NewEvent(core.EvPROpened, core.PROpenedData{Mode: core.PRPlan, URL: "https://example.test/pull/8", Copilot: copilot}),
		core.NewEvent(core.EvRunFinished, core.RunFinishedData{Status: core.RunFinished}),
	} {
		if err := run.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
}

const (
	restCopilot = `{"login":"Copilot","type":"Bot"}`
	gqlCopilot  = `{"requestedReviewer":{"login":"copilot-pull-request-reviewer"}}`
	wouldWait   = "would wait for Copilot's review, at most 15m"
)

// TestCopilotPendingSeen: every way Copilot's pending review is known, in the land and in the dry run (v2.32
// SPEC S1).
func TestCopilotPendingSeen(t *testing.T) {
	broken := core.Response{Exit: 1, Stderr: "HTTP 502"}
	for _, c := range []struct {
		name     string
		rest     string
		gql      core.Response
		opened   string // the Copilot outcome of the run that opened it; "": no run did
		reviewed bool
		waits    bool
		warnings int
	}{
		{name: "REST empty, GraphQL pending", gql: pendingAnswer(gqlCopilot), waits: true},
		{name: "REST only", rest: restCopilot, gql: pendingAnswer(""), waits: true},
		{name: "GraphQL fails, REST names it", rest: restCopilot, gql: broken, waits: true, warnings: 1},
		{name: "GraphQL fails, REST empty", gql: broken, warnings: 1},
		{name: "requested by wavego, named nowhere", gql: pendingAnswer(""), opened: prpub.CopilotRequested, waits: true},
		{name: "wavego's request failed, named nowhere", gql: pendingAnswer(""), opened: prpub.CopilotFailed},
		{name: "requested by wavego, reviewed", gql: pendingAnswer(""), opened: prpub.CopilotRequested, reviewed: true},
		{name: "named nowhere", gql: pendingAnswer("")},
	} {
		t.Run(c.name, func(t *testing.T) {
			w, _ := copilotWorld(t, false)
			lists(w, c.rest, c.gql)
			if c.opened != "" {
				openedBy(t, w, c.opened)
			}
			if c.reviewed {
				w.forge.ReviewsOf[7] = []core.Review{{Author: "copilot-pull-request-reviewer[bot]", Bot: true, State: core.ReviewCommented}}
			}

			if _, err := w.land(Options{PRs: []int{7}, Reviewed: true, DryRun: true}); err != nil {
				t.Fatal(err)
			}
			dry := w.out.String()
			if strings.Contains(dry, wouldWait) != c.waits {
				t.Errorf("dry run, want waits %v:\n%s", c.waits, dry)
			}
			if n := strings.Count(dry, "warning: "); n != c.warnings {
				t.Errorf("dry run has %d warnings, want %d:\n%s", n, c.warnings, dry)
			}

			id, err := w.land(Options{PRs: []int{7}, Reviewed: true})
			if err != nil {
				t.Fatal(err)
			}
			if f := w.final(id, 7); f.Verdict != core.VerdictMerged ||
				strings.HasSuffix(f.Reason, "; Copilot had not reviewed after 15m; landed on CI alone") != c.waits {
				t.Errorf("%+v, want waits %v", f, c.waits)
			}
			ev := copilotEvents(w, id)
			if c.waits && (len(ev) != 1 || ev[0].Outcome != copilotTimeout || ev[0].Waited != "15m0s") || !c.waits && len(ev) != 0 {
				t.Errorf("land.copilot: %+v, want waits %v", ev, c.waits)
			}
			warnings := 0
			for _, e := range w.events(id) {
				if e.Type == core.EvWarning {
					warnings++
				}
			}
			if warnings != c.warnings {
				t.Errorf("%d warnings, want %d; output:\n%s", warnings, c.warnings, w.out.String())
			}
		})
	}
}

// TestCopilotAskedByRunReviewArrives: Copilot requested by the run and named nowhere is waited for until its
// review comes.
func TestCopilotAskedByRunReviewArrives(t *testing.T) {
	w, cf := copilotWorld(t, false)
	openedBy(t, w, prpub.CopilotRequested)
	cf.after = 3
	cf.review = core.Review{Author: "copilot-pull-request-reviewer[bot]", Bot: true, State: core.ReviewCommented}
	id, err := w.land(Options{PRs: []int{7}, Reviewed: true})
	if err != nil {
		t.Fatal(err)
	}
	if f := w.final(id, 7); f.Verdict != core.VerdictMerged || strings.Contains(f.Reason, "Copilot") {
		t.Errorf("%+v", f)
	}
	if ev := copilotEvents(w, id); len(ev) != 1 || ev[0].Outcome != copilotReviewed || ev[0].Waited != "2m0s" {
		t.Errorf("land.copilot: %+v", ev)
	}
}

// TestCopilotDryRunSkippedAsksNothing: a pull request the land skips reads no reviewers in the dry run.
func TestCopilotDryRunSkippedAsksNothing(t *testing.T) {
	w, cf := copilotWorld(t, false)
	r := copilotRunner(w)
	if got := r.dryCopilot(w.forge.PRs[7], landrule.Decision{Action: landrule.Skip}); got != "" || cf.count() != 0 {
		t.Fatalf("%q after %d reads", got, cf.count())
	}
}
