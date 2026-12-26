package mcp

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/flow"
)

// wave_flow (v2.14 SPEC F1, F3, F4; v2.17 SPEC G2): make, follow, stop, resume and add plans to flows.

// FlowIn is the input of wave_flow.
type FlowIn struct {
	Action string   `json:"action"` // create | status | list | stop | resume | add
	Repo   string   `json:"repo"`
	Plans  []string `json:"plans"`
	Name   string   `json:"name"`
	Branch bool     `json:"branch"`
	DryRun bool     `json:"dry_run"`
	Flow   string   `json:"flow"`
}

// FlowDeps builds the flow.Deps of a repository (an allowed, normalized path) with the server's run store;
// repo "" gives deps with the flow store and the config alone. The command line sets it (cli). Nil: wave_flow
// says flows are not available in this server.
var FlowDeps func(repo string, runs core.Store) (flow.Deps, error)

// FlowFuncs are the flow functions wave_flow and `wavego flow` call. Tests replace them with fakes.
type FlowFuncs struct {
	Create    func(ctx context.Context, d flow.Deps, in flow.CreateIn) (flow.CreateOut, error)
	Supervise func(ctx context.Context, d flow.Deps, project, id string) error
	Stop      func(d flow.Deps, project, id string) error
	Resume    func(ctx context.Context, d flow.Deps, project, id string) error
	Open      func(st flow.Store, project, id string) (flow.State, error)
	List      func(st flow.Store, repo string) ([]flow.State, error)
	Find      func(st flow.Store, id string) (project string, err error)
	Answer    func(st flow.Store, project, id, plan, text, verdict, by string) error
	Add       func(ctx context.Context, d flow.Deps, project, id string, in flow.AddIn) (flow.CreateOut, error)
	// Live is when a flow will be done and what it will have cost (v2.29 SPEC S1); d are the deps of the flow's
	// repository. Nil: the answers carry no finish.
	Live func(d flow.Deps, st flow.State, now time.Time) flow.LiveFinish
}

// NewFlowFuncs returns the flow package's functions.
func NewFlowFuncs() FlowFuncs {
	return FlowFuncs{
		Create:    flow.Create,
		Supervise: flow.Supervise,
		Stop:      flow.Stop,
		Resume:    flow.Resume,
		Open:      flow.Store.Open,
		List:      flow.Store.List,
		Find:      flow.Store.Find,
		Answer:    flow.Store.Answer,
		Add:       flow.Add,
		Live:      liveFlow,
	}
}

// liveFlow is flow.Live with the flow's lanes. Without readable lanes each plan waits for every earlier one.
func liveFlow(d flow.Deps, st flow.State, now time.Time) flow.LiveFinish {
	ln, err := d.Store.Lanes(st.Project, st.ID)
	if err != nil {
		ln = flow.Lanes{}
	}
	return flow.Live(d, st, ln, now)
}

// flows are the flow functions wave_flow calls; tests replace them.
var flows = NewFlowFuncs()

// FlowActions are the actions of wave_flow.
var FlowActions = []string{"create", "status", "list", "stop", "resume", "add"}

// FlowPlanOut is one plan of a flow as create (its lane and what it waits for) and status (its state) give it.
type FlowPlanOut struct {
	Plan     string   `json:"plan"`
	Lane     int      `json:"lane,omitempty"` // create: 1-based
	WaitsFor []string `json:"waits_for,omitempty"`
	Why      []string `json:"why,omitempty"`     // one reason per plan waited for
	Shared   []string `json:"shared,omitempty"`  // create: the shared files that did not order it (v2.26 SPEC S1)
	Skipped  []string `json:"skipped,omitempty"` // create: its §1 tokens not read as paths (v2.26 SPEC S2)
	State    string   `json:"state,omitempty"`
	Run      string   `json:"run,omitempty"`
	Land     string   `json:"land,omitempty"`
	PR       int      `json:"pr,omitempty"`
	PRURL    string   `json:"pr_url,omitempty"`
	PRs      []int    `json:"prs,omitempty"`     // status: every part of a split run, in stack order (v2.22 SPEC S2)
	PRURLs   []string `json:"pr_urls,omitempty"` // status: their addresses
	Reason   string   `json:"reason,omitempty"`
	Todo     string   `json:"todo,omitempty"`
	Question string   `json:"question,omitempty"`
	Note     string   `json:"note,omitempty"` // status: the owner's note given to the land (SPEC N2)
	// Estimate is the plan's estimate in a dry run of create (v2.21 SPEC E2).
	Estimate *FlowEstimate `json:"estimate,omitempty"`
	// Finish is when the plan is expected to start and to be merged (v2.29 SPEC S1), in status; nil for a merged
	// or skipped plan.
	Finish *FlowPlanFinish `json:"finish,omitempty"`
}

// FlowFinish is when a going flow is expected to be done and what it will have cost (v2.29 SPEC S1), or in
// None why that is not known.
type FlowFinish struct {
	At          time.Time `json:"at,omitzero"`
	Low         time.Time `json:"low,omitzero"`
	High        time.Time `json:"high,omitzero"`
	Cost        float64   `json:"cost,omitempty"`
	CostLow     float64   `json:"cost_low,omitempty"`
	CostHigh    float64   `json:"cost_high,omitempty"`
	Basis       string    `json:"basis,omitempty"`
	None        string    `json:"none,omitempty"`
	WaitsForYou bool      `json:"waits_for_you,omitempty"` // a plan waits for the owner; the finish is of the rest
}

// FlowPlanFinish is a plan's expected start and finish (v2.29 SPEC S1), or in Why the reason it has none. Start
// is when a running or landing plan started.
type FlowPlanFinish struct {
	Start time.Time `json:"start,omitzero"`
	At    time.Time `json:"at,omitzero"`
	Low   time.Time `json:"low,omitzero"`
	High  time.Time `json:"high,omitzero"`
	Why   string    `json:"why,omitempty"`
}

// Line is the plan's finish in one line, as "done about 03:30 (01:50 to 05:10)", or "no time yet: " and why.
func (f FlowPlanFinish) Line(now time.Time, loc *time.Location) string {
	if f.At.IsZero() {
		why := f.Why
		if why == "" {
			why = "not known"
		}
		return "no time yet: " + why
	}
	return flow.LiveFinish{Finish: flow.Span{Low: f.Low, Mid: f.At, High: f.High}}.Line(now, loc)
}

// FlowFinishOf is l as the answers give it: times to the second in UTC, costs to the cent.
func FlowFinishOf(l flow.LiveFinish) *FlowFinish {
	return &FlowFinish{At: finishTime(l.Finish.Mid), Low: finishTime(l.Finish.Low), High: finishTime(l.Finish.High),
		Cost: cents(l.Cost[1]), CostLow: cents(l.Cost[0]), CostHigh: cents(l.Cost[2]),
		Basis: l.Basis, None: l.None, WaitsForYou: l.You}
}

func finishTime(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Second)
}

// FlowGoes says whether st still goes on and so has a finish: a stopped or finished flow has none.
func FlowGoes(st flow.State) bool {
	return st.Status == flow.FlowRunning || st.Status == flow.FlowStopping
}

// FlowEstimate is an estimate as wave_flow's dry run answers it (v2.21 SPEC E2):
// {"wall": ["1h10m", "1h35m", "2h20m"], "cost": [18.4, 24.9, 33.0], "basis": 41, "from": "this project"}, or
// {"none": "not enough past packages to estimate (3 found)"}.
type FlowEstimate struct {
	Wall  []string  `json:"wall,omitempty"`
	Cost  []float64 `json:"cost,omitempty"`
	Basis int       `json:"basis,omitempty"`
	From  string    `json:"from,omitempty"`
	None  string    `json:"none,omitempty"`
}

// FlowEstimateOf is e as wave_flow answers it; costs to the cent.
func FlowEstimateOf(e core.Estimate) *FlowEstimate {
	if e.None != "" {
		return &FlowEstimate{None: e.None}
	}
	out := &FlowEstimate{Basis: e.Basis, From: e.From}
	for i := range e.Wall {
		out.Wall = append(out.Wall, core.EstimateDuration(e.Wall[i]))
		out.Cost = append(out.Cost, cents(e.Cost[i]))
	}
	return out
}

// Estimate is the estimate e says, back from its answer (durations to the minute, costs to the cent).
func (e FlowEstimate) Estimate() core.Estimate {
	if e.None != "" {
		return core.Estimate{None: e.None}
	}
	out := core.Estimate{Basis: e.Basis, From: e.From}
	for i := 0; i < 3; i++ {
		if i < len(e.Wall) {
			out.Wall[i], _ = time.ParseDuration(e.Wall[i])
		}
		if i < len(e.Cost) {
			out.Cost[i] = e.Cost[i]
		}
	}
	return out
}

// Line is the one-line text of the estimate (v2.21 SPEC E2).
func (e FlowEstimate) Line() string { return e.Estimate().Line() }

// FlowCreateOut is the answer of create.
type FlowCreateOut struct {
	Flow   string        `json:"flow,omitempty"`
	Repo   string        `json:"repo"`
	Target string        `json:"target,omitempty"`
	DryRun bool          `json:"dry_run,omitempty"`
	Lanes  [][]string    `json:"lanes"`
	Plans  []FlowPlanOut `json:"plans"`
	// Estimate is the flow's estimate in a dry run (v2.21 SPEC E2); each plan's is in Plans.
	Estimate *FlowEstimate `json:"estimate,omitempty"`
	Next     string        `json:"next"`
}

// FlowStatusOut is the answer of status, stop and resume.
type FlowStatusOut struct {
	Flow    string        `json:"flow"`
	Title   string        `json:"title,omitempty"` // what the page calls it (v2.28 SPEC S3)
	Name    string        `json:"name,omitempty"`
	Repo    string        `json:"repo"`
	Status  string        `json:"status"`
	Target  string        `json:"target,omitempty"`
	Branch  bool          `json:"branch,omitempty"`
	Created time.Time     `json:"created"`
	Plans   []FlowPlanOut `json:"plans"`
	PRURL   string        `json:"pr_url,omitempty"` // the flow branch's closing pull request
	Note    string        `json:"note,omitempty"`
	Next    string        `json:"next,omitempty"`
	// Finish is when the flow will be done, in status of a flow that goes on (v2.29 SPEC S1), and FinishLine the
	// same in one line: "done about 03:30 (01:50 to 05:10), about $92".
	Finish     *FlowFinish `json:"finish,omitempty"`
	FinishLine string      `json:"finish_line,omitempty"`
}

// SetFinish puts l on the flow and on each plan it names.
func (r *FlowStatusOut) SetFinish(l flow.LiveFinish, now time.Time) {
	r.Finish, r.FinishLine = FlowFinishOf(l), l.Line(now, nil)
	plans := make(map[string]flow.PlanFinish, len(l.Plans))
	for _, p := range l.Plans {
		plans[p.Plan] = p
	}
	for i := range r.Plans {
		if p, ok := plans[r.Plans[i].Plan]; ok {
			r.Plans[i].Finish = &FlowPlanFinish{Start: finishTime(p.Start.Mid), At: finishTime(p.Finish.Mid),
				Low: finishTime(p.Finish.Low), High: finishTime(p.Finish.High), Why: p.Why}
		}
	}
}

// FlowListItem is one flow of list.
type FlowListItem struct {
	Flow    string         `json:"flow"`
	Title   string         `json:"title,omitempty"` // what the page calls it (v2.28 SPEC S3)
	Name    string         `json:"name,omitempty"`
	Repo    string         `json:"repo"`
	Status  string         `json:"status"`
	Created time.Time      `json:"created"`
	Plans   int            `json:"plans"`
	States  map[string]int `json:"states,omitempty"` // plans per state
	PRURL   string         `json:"pr_url,omitempty"`
	// Finish and FinishLine are as in FlowStatusOut, for a flow that goes on; wave_flow list sets them.
	Finish     *FlowFinish `json:"finish,omitempty"`
	FinishLine string      `json:"finish_line,omitempty"`
}

type FlowListOut struct {
	Flows []FlowListItem `json:"flows"`
}

// flow runs one action of wave_flow, in allowed repositories only.
func (s *server) flow(ctx context.Context, in FlowIn) (string, error) {
	action := strings.TrimSpace(in.Action)
	switch action {
	case "create":
		return s.flowCreate(ctx, in)
	case "list":
		return s.flowList(in)
	case "status", "stop", "resume":
		return s.flowByID(ctx, action, in)
	case "add":
		return s.flowAdd(ctx, in)
	}
	return "", fmt.Errorf("wave_flow: action %q: give one of %s", in.Action, strings.Join(FlowActions, ", "))
}

// flowDeps builds the deps of an allowed repository.
func (s *server) flowDeps(repo string) (flow.Deps, error) {
	if FlowDeps == nil {
		return flow.Deps{}, errors.New("wave_flow: flows are not available in this server")
	}
	return FlowDeps(repo, s.d.Store)
}

func (s *server) flowCreate(ctx context.Context, in FlowIn) (string, error) {
	repo, err := s.allowed(in.Repo)
	if err != nil {
		return "", err
	}
	plans := cleanPlans(in.Plans)
	if len(plans) == 0 {
		return "", errors.New("wave_flow create: give plans, the stored plans' names (wave_plan list), in the order they should land")
	}
	d, err := s.flowDeps(repo)
	if err != nil {
		return "", err
	}
	out, err := flows.Create(ctx, d, flow.CreateIn{Repo: repo, Plans: plans, Name: strings.TrimSpace(in.Name),
		Branch: in.Branch, DryRun: in.DryRun})
	if err != nil {
		return "", err
	}
	if len(out.Problems) > 0 {
		return "", fmt.Errorf("wave_flow create refused; nothing was written:\n- %s", strings.Join(out.Problems, "\n- "))
	}
	res := CreateResult(repo, plans, out, in.DryRun)
	return jsonResult(res)
}

// CreateResult is the answer of create for the plans asked, in their order.
func CreateResult(repo string, plans []string, out flow.CreateOut, dryRun bool) FlowCreateOut {
	res := FlowCreateOut{Flow: out.ID, Repo: repo, Target: out.Target, DryRun: dryRun, Lanes: out.Lanes.Lanes}
	if res.Lanes == nil {
		res.Lanes = [][]string{}
	}
	lane := map[string]int{}
	for i, l := range out.Lanes.Lanes {
		for _, p := range l {
			lane[p] = i + 1
		}
	}
	for _, p := range plans {
		res.Plans = append(res.Plans, FlowPlanOut{Plan: p, Lane: lane[p], WaitsFor: out.Lanes.Deps[p], Why: out.Lanes.Why[p],
			Shared: out.Lanes.Shared[p], Skipped: out.Skipped[p]})
	}
	if out.Estimates != nil {
		per := map[string]core.Estimate{}
		for _, pe := range out.Estimates.Plans {
			per[pe.Plan] = pe.Estimate
		}
		for i := range res.Plans {
			if e, ok := per[res.Plans[i].Plan]; ok {
				res.Plans[i].Estimate = FlowEstimateOf(e)
			}
		}
		res.Estimate = FlowEstimateOf(out.Estimates.Total)
	}
	if dryRun {
		res.Next = "wave_flow create without dry_run makes the flow and starts it"
	} else {
		res.Next = "wave_flow status"
	}
	return res
}

func (s *server) flowList(in FlowIn) (string, error) {
	repo := ""
	if strings.TrimSpace(in.Repo) != "" {
		n, err := s.allowed(in.Repo)
		if err != nil {
			return "", err
		}
		repo = n
	}
	st, err := s.flowStore(repo)
	if err != nil {
		return "", err
	}
	all, err := flows.List(st, repo)
	if err != nil {
		return "", err
	}
	res := FlowListOut{Flows: []FlowListItem{}}
	for _, f := range all {
		if repo == "" && !s.ok(normRepo(f.Repo)) {
			continue
		}
		it := ListItem(f)
		it.Title = s.flowTitle(f)
		if FlowGoes(f) && flows.Live != nil {
			now := s.d.Now()
			l := s.flowLive(f, now)
			it.Finish, it.FinishLine = FlowFinishOf(l), l.Line(now, nil)
		}
		res.Flows = append(res.Flows, it)
	}
	return jsonResult(res)
}

// flowLive is the finish of st, with the deps of its repository; deps that cannot be made are its reason.
func (s *server) flowLive(st flow.State, now time.Time) flow.LiveFinish {
	d, err := s.flowDeps(st.Repo)
	if err != nil {
		return flow.LiveFinish{None: "the repository cannot be opened: " + firstLine(err.Error())}
	}
	return flows.Live(d, st, now)
}

// flowStore is the flow store of the deps of repo; with repo "", of the deps without a repository (every
// flow is under the same wavego home).
func (s *server) flowStore(repo string) (flow.Store, error) {
	d, err := s.flowDeps(repo)
	if err != nil {
		return flow.Store{}, err
	}
	return d.Store, nil
}

// ListItem is one flow as list gives it.
func ListItem(f flow.State) FlowListItem {
	it := FlowListItem{Flow: f.ID, Name: f.Name, Repo: f.Repo, Status: f.Status, Created: f.Created,
		Plans: len(f.Meta.Plans), PRURL: f.PRURL}
	for _, p := range f.Plans {
		if p.State == "" {
			continue
		}
		if it.States == nil {
			it.States = map[string]int{}
		}
		it.States[p.State]++
	}
	return it
}

// flowOf finds the flow in.Flow and checks its repository is allowed (and is in.Repo when given): its project,
// its state and its normalized repository.
func (s *server) flowOf(action string, in FlowIn) (project string, state flow.State, repo string, err error) {
	id := strings.TrimSpace(in.Flow)
	if id == "" {
		return "", flow.State{}, "", fmt.Errorf("wave_flow %s: give flow, the flow id (wave_flow list gives them)", action)
	}
	st, err := s.flowStore("")
	if err != nil {
		return "", flow.State{}, "", err
	}
	if project, err = flows.Find(st, id); err != nil {
		return "", flow.State{}, "", err
	}
	if state, err = flows.Open(st, project, id); err != nil {
		return "", flow.State{}, "", err
	}
	if repo, err = s.allowed(state.Repo); err != nil {
		return "", flow.State{}, "", err
	}
	if in.Repo != "" {
		if r, err := s.allowed(in.Repo); err != nil {
			return "", flow.State{}, "", err
		} else if r != repo {
			return "", flow.State{}, "", fmt.Errorf("wave_flow %s: flow %s is of %s, not of %s", action, id, state.Repo, in.Repo)
		}
	}
	return project, state, repo, nil
}

// flowByID runs status, stop or resume on the flow in.Flow, after checking its repository is allowed.
func (s *server) flowByID(ctx context.Context, action string, in FlowIn) (string, error) {
	project, state, repo, err := s.flowOf(action, in)
	if err != nil {
		return "", err
	}
	id := state.ID
	note, next := "", ""
	switch action {
	case "stop", "resume":
		d, err := s.flowDeps(repo)
		if err != nil {
			return "", err
		}
		if action == "stop" {
			err = flows.Stop(d, project, id)
			note = "no new run or land starts; the runs and lands already going carry on to their end"
		} else {
			err = flows.Resume(ctx, d, project, id)
			note = "the flow's supervisor was started again"
		}
		if err != nil {
			return "", err
		}
		next = "wave_flow status"
		if again, err := flows.Open(d.Store, project, id); err == nil {
			state = again
		}
	}
	res := StatusResult(state)
	res.Title = s.flowTitle(state)
	res.Note, res.Next = note, next
	if action == "status" && FlowGoes(state) && flows.Live != nil {
		now := s.d.Now()
		res.SetFinish(s.flowLive(state, now), now)
	}
	return jsonResult(res)
}

// flowAdd adds stored plans to the end of a running flow (SPEC G2).
func (s *server) flowAdd(ctx context.Context, in FlowIn) (string, error) {
	plans := cleanPlans(in.Plans)
	if len(plans) == 0 {
		return "", errors.New("wave_flow add: give plans, the stored plans' names (wave_plan list) to add to the end of the flow")
	}
	project, state, repo, err := s.flowOf("add", in)
	if err != nil {
		return "", err
	}
	if flows.Add == nil {
		return "", errors.New("wave_flow add: adding plans is not available in this server")
	}
	d, err := s.flowDeps(repo)
	if err != nil {
		return "", err
	}
	out, err := flows.Add(ctx, d, project, state.ID, flow.AddIn{Plans: plans, DryRun: in.DryRun})
	if err != nil {
		return "", err
	}
	if len(out.Problems) > 0 {
		return "", fmt.Errorf("wave_flow add refused; nothing was written:\n- %s", strings.Join(out.Problems, "\n- "))
	}
	return jsonResult(AddResult(repo, state.ID, plans, out, in.DryRun))
}

// cleanPlans are the plan names given, trimmed, without the store prefix, the empty ones left out.
func cleanPlans(in []string) []string {
	var plans []string
	for _, p := range in {
		if p = strings.TrimSpace(p); p != "" {
			plans = append(plans, strings.TrimPrefix(p, StorePrefix))
		}
	}
	return plans
}

// AddResult is the answer of add: the whole flow's lanes after the add, and the plans added with what each
// waits for.
func AddResult(repo, id string, plans []string, out flow.CreateOut, dryRun bool) FlowCreateOut {
	res := CreateResult(repo, plans, out, dryRun)
	res.Flow = id
	if dryRun {
		res.Next = "wave_flow add without dry_run adds the plans; the flow's supervisor starts each when what it waits for has merged"
	}
	return res
}

// StatusResult is a flow as status gives it: per plan its state, run, pull request and reason, and the flow's
// pull request.
func StatusResult(f flow.State) FlowStatusOut {
	res := FlowStatusOut{Flow: f.ID, Name: f.Name, Repo: f.Repo, Status: f.Status, Target: f.Target,
		Branch: f.Branch, Created: f.Created, PRURL: f.PRURL, Plans: []FlowPlanOut{}}
	for _, p := range f.Plans {
		res.Plans = append(res.Plans, FlowPlanOut{Plan: p.Name, State: p.State, Run: p.Run, Land: p.Land, PR: p.PR,
			PRURL: p.PRURL, PRs: p.PRs, PRURLs: p.PRURLs, Reason: p.Reason, Todo: p.Todo, Question: p.Question, Note: p.Note})
	}
	return res
}

// StateCounts are the counts of a flow's plans per state, in a stable order, as "2 merged, 1 stuck".
func StateCounts(f flow.State) string {
	n := map[string]int{}
	for _, p := range f.Plans {
		n[p.State]++
	}
	keys := make([]string, 0, len(n))
	for k := range n {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%d %s", n[k], k))
	}
	return strings.Join(parts, ", ")
}
