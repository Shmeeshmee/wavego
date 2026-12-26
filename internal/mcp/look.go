package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"slices"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/filterq"
	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/shot"
)

// ToolLook answers a picture of one of wavego's pages (v2.28 SPEC S7).
const ToolLook = "wave_look"

// LookIn is the input of wave_look.
type LookIn struct {
	Page  string `json:"page"`
	ID    string `json:"id,omitempty"`
	Repo  string `json:"repo,omitempty"`
	Range string `json:"range,omitempty"`
}

var lookDef = toolDef{ToolLook, "A picture of one page of wavego as the owner sees it: the Overview with its charts, a " +
	"flow, a run, a run's timeline or a test run. Use it when the owner asks how something looks or wants a visual; " +
	"for plain numbers use wave_status. Read only. It needs Google Chrome or Chromium on this machine and takes a " +
	"few seconds.",
	json.RawMessage(`{"type":"object","properties":{` +
		`"page":{"type":"string","enum":["overview","flow","run","timeline","test"],"description":"overview, flow, run, timeline (of a run) or test (a test run)"},` +
		`"id":{"type":"string","description":"the flow id, or the run id for run, timeline and test; not for overview"},` +
		`"repo":{"type":"string","description":"overview: only this repository, an absolute path listed in mcp.allow_repos; default every allowed one"},` +
		`"range":{"type":"string","enum":["24h","7d","30d","90d","all"],"description":"overview: how far back; default 7d"}` +
		`},"required":["page"],"additionalProperties":false}`)}

// lookRanges are the ranges of the Overview in words.
var lookRanges = map[string]string{"24h": "the last 24 hours", "7d": "the last 7 days", "30d": "the last 30 days",
	"90d": "the last 90 days", "all": "all time"}

// look takes the picture. What it shows is checked against the allow list first; neither the address of the
// page server nor its token is ever part of the answer.
func (s *server) look(ctx context.Context, in LookIn) ([]content, error) {
	page, what, err := s.lookPage(in)
	if err != nil {
		return nil, fmt.Errorf("wave_look: %w", err)
	}
	if s.d.Page == nil {
		return nil, errors.New("wave_look: pictures are not available in this server")
	}
	shoot := s.d.Shoot
	if shoot == nil {
		browser, err := shot.Find(exec.LookPath)
		if err != nil {
			return nil, fmt.Errorf("wave_look: %w", err)
		}
		shoot = shot.Taker{Browser: browser}.Take
	}
	base, stop, err := s.d.Page(ctx)
	if err != nil {
		return nil, fmt.Errorf("wave_look: the page could not be served: %w", err)
	}
	defer stop()
	img, err := shoot(ctx, base, page)
	if err != nil {
		return nil, fmt.Errorf("wave_look: no picture of %s: %w", what, err)
	}
	return []content{{Image: img}, {Text: "A picture of " + what + "."}}, nil
}

// lookPage is the page to take the picture of, and what it shows in words.
func (s *server) lookPage(in LookIn) (shot.Page, string, error) {
	none := shot.Page{}
	id := strings.TrimSpace(in.ID)
	if in.Page == "overview" {
		if id != "" {
			return none, "", errors.New("the overview takes no id; page run, flow, timeline or test does")
		}
		return s.lookOverview(in)
	}
	if !slices.Contains([]string{"flow", "run", "timeline", "test"}, in.Page) {
		return none, "", fmt.Errorf("page %q: give overview, flow, run, timeline or test", in.Page)
	}
	if in.Range != "" {
		return none, "", errors.New("range is for the overview only")
	}
	if id == "" {
		return none, "", fmt.Errorf("page %s needs id; wave_status and wave_flow list give the ids", in.Page)
	}
	if in.Page == "flow" {
		_, st, _, err := s.flowOf("status", FlowIn{Flow: id, Repo: in.Repo})
		if err != nil {
			return none, "", err
		}
		// Only the flow's own card: the page lists the flows of every repository.
		q := url.Values{"flow": {st.ID}}
		if st.Status == flow.FlowFinished {
			q.Set("tab", "finished")
		}
		return shot.Page{Path: "/flows?" + q.Encode(), Height: 1600, Selector: "flow-" + st.ID},
			fmt.Sprintf("the flow %s (%s), %s", named(st.Project, s.flowTitle(st)), st.ID, st.Status), nil
	}
	_, st, err := s.openRun(id)
	if err != nil {
		return none, "", err
	}
	if in.Repo != "" {
		if repo, err := s.allowed(in.Repo); err != nil {
			return none, "", err
		} else if repo != normRepo(st.Repo) {
			return none, "", fmt.Errorf("run %s is a run of %s, not of %s", id, st.Repo, in.Repo)
		}
	}
	what := fmt.Sprintf("the run %s (%s), %s", named(st.Project, s.titleOfRun(st.ID, st.Repo)), st.ID, st.Status)
	path := "/runs/" + url.PathEscape(st.ID)
	switch in.Page {
	case "timeline":
		return shot.Page{Path: path, Height: 1600, Selector: "timeline"}, "the timeline of " + what, nil
	case "test":
		if st.Kind != core.RunKindTest && core.RunKind(st.Prefix) != core.RunKindTest {
			return none, "", fmt.Errorf("run %s is not a test run; use page run", id)
		}
		return shot.Page{Path: "/tests/" + url.PathEscape(st.ID), Height: 1600}, what, nil
	}
	return shot.Page{Path: path, Height: 1600}, what, nil
}

// lookOverview is the Overview filtered to the projects of the allowed repositories, or to the one of in.Repo.
// Its filter panel names every project, so it is left out.
func (s *server) lookOverview(in LookIn) (shot.Page, string, error) {
	rng := in.Range
	if rng == "" {
		rng = "7d"
	}
	words, ok := lookRanges[rng]
	if !ok {
		return shot.Page{}, "", fmt.Errorf("range %q: give 24h, 7d, 30d, 90d or all", in.Range)
	}
	var projects []string
	if in.Repo != "" {
		repo, err := s.allowed(in.Repo)
		if err != nil {
			return shot.Page{}, "", err
		}
		p, err := s.project(repo)
		if err != nil {
			return shot.Page{}, "", err
		}
		projects = []string{p}
	} else {
		runs, err := s.d.Store.Runs(core.RunFilter{})
		if err != nil {
			return shot.Page{}, "", err
		}
		for _, r := range runs {
			if s.ok(normRepo(r.Repo)) && r.Project != "" && !slices.Contains(projects, r.Project) {
				projects = append(projects, r.Project)
			}
		}
		slices.Sort(projects)
	}
	if len(projects) == 0 {
		return shot.Page{}, "", errors.New("the allowed repositories have no run yet, so the overview is empty")
	}
	q := url.Values{"q": {filterq.Format(core.RunFilter{Projects: projects})}, "range": {rng}}
	names := strings.Join(projects, ", ")
	if len(projects) > 5 {
		names = fmt.Sprintf("%s and %d more", strings.Join(projects[:5], ", "), len(projects)-5)
	}
	return shot.Page{Path: "/overview?" + q.Encode(), Height: 2000, Selector: "ov-body", Leave: []string{"ov-panel"}},
		fmt.Sprintf("the Overview of %s, %s", names, words), nil
}
