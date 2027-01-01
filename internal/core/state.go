package core

import (
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The statuses of a run.
const (
	RunRunning     = "running"
	RunDraining    = "draining"
	RunFinished    = "finished"
	RunStopped     = "stopped"
	RunInterrupted = "interrupted"
	RunWaiting     = "waiting"   // started with --after: waits for an earlier run to finish
	RunCancelled   = "cancelled" // the run it waited for did not finish; nothing was started
)

// The statuses of a batch.
const (
	BatchPending     = "pending"
	BatchRunning     = "running"
	BatchIntegrating = "integrating"
	BatchDone        = "done"
	BatchFailed      = "failed"
	BatchHeld        = "held" // stopped by a hold before any of its packages ran; its integration never started
)

// The statuses of a package.
const (
	PkgPending     = "pending"
	PkgQueued      = "queued"
	PkgRunning     = "running"
	PkgDone        = "done"
	PkgLeft        = "left"
	PkgFailed      = "failed"
	PkgInterrupted = "interrupted"
	PkgHeld        = "held"
	PkgMerged      = "merged"   // a land's pull request was merged
	PkgWaiting     = "waiting"  // a land's pull request waits for its reviewer
	PkgSkipped     = "skipped"  // a land did not touch the pull request
	PkgQuestion    = "question" // v2.12: its session asked the owner and waits for the answer
)

// The kinds of run (RunState.Kind, RunSummary.Kind).
const (
	RunKindPlan = "plan"
	RunKindLand = "land"
	RunKindTest = "test" // v2.23 T2: one package per area of .wavego/TESTS.md, all in one batch
)

// TestPrefix is the prefix of every test run (v2.23 T2). A test run has one batch, whose packages are the areas
// it tests, and never integrates.
const TestPrefix = "test"

// LandPrefix is the prefix of every land run. A land run has one batch, whose packages are its pull requests
// ("pr-<number>"), and never integrates.
const LandPrefix = "land"

// LandPkg returns the package name of pull request number in a land run: "pr-<number>".
func LandPkg(number int) PackageID { return PackageID("pr-" + strconv.Itoa(number)) }

// LandNumber returns the pull request number of a land run's package name "pr-<number>", else 0.
func LandNumber(pkg PackageID) int {
	s, ok := strings.CutPrefix(string(pkg), "pr-")
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0
	}
	return n
}

// RunKind returns the kind of a run with the given prefix: "land" for LandPrefix, "deploy" for DeployPrefix
// (v2.18), "test" for TestPrefix (v2.23), else "plan".
func RunKind(prefix string) string {
	switch prefix {
	case LandPrefix:
		return RunKindLand
	case DeployPrefix:
		return RunKindDeploy
	case TestPrefix:
		return RunKindTest
	}
	return RunKindPlan
}

// RunState is the state of a run, folded from its events.
type RunState struct {
	ID, Project, Repo, Plan, Prefix, Feature string
	Kind                                     string // "plan" | "land"
	Status                                   string // waiting | running | draining | finished | stopped | interrupted | cancelled
	Reason                                   string
	After, AfterBranch                       string // from run.waiting: the run waited for and the branch
	Batches                                  []BatchState
	Budget                                   float64 // dollars, from run.started; 0: no cap
	Outcome                                  Outcome
	// Carried are the notes carried between batches (v1.9): the wiring lines of every batch.finished, in the
	// order of the events.
	Carried []string
	// StopBy is who drained or stopped the run since its last start: "signal" | "stop" | "budget" (the By of
	// the last run.draining or run.stopping); empty when nobody did (v2.0).
	StopBy string
	// Triage is the triage of the run's last end; nil when none started since the last start (v2.0 SPEC §4).
	Triage *TriageState
	// Checkout is the run checkout of the last run.checkout (v2.11 SPEC R1). A run without the event (before
	// v2.11) reads as working in the main checkout (Repo), shared.
	Checkout CheckoutState
	// Questions is how many packages are in question: waiting on the owner's answer (v2.12 SPEC Q2).
	Questions int
	// Graph is what each package of a graph run waits on, from the last run.started (v2.33); nil: a run with
	// batches.
	Graph map[PackageID][]PackageID
	// Shared is the run's shared services since its last start (v2.35); a run without any has the zero value.
	Shared SharedState
}

// SharedState is the state of a run's shared services.
type SharedState struct {
	State     string   // SharedUp, SharedStopped or SharedFailed; "" before the first check that needs them
	Services  []string // of the last event that named them
	Databases int      // how many times a package's part was made (SharedCreated), over every start of the run
	Since     time.Time
}

// CheckoutState is the folder a run works in and whether it is the main checkout.
type CheckoutState struct {
	Path   string
	Shared bool
}

// LandCounts are the pull requests of a land by what became of them (v1.8 SPEC §5). Waiting counts the
// verdict "waiting" of any stage, a review asked for as much as checks that cannot run or a protected base;
// it is never also counted as left or failed.
type LandCounts struct {
	Total, Merged, Done, Waiting, Skipped, Left, Failed, Interrupted, Open int // Open: not ended yet
}

// LandCounts counts the packages of the run by their status; for a plan run it counts the same statuses.
func (s RunState) LandCounts() LandCounts {
	var n LandCounts
	for _, b := range s.Batches {
		for _, p := range b.Packages {
			n.Total++
			switch p.Status {
			case PkgMerged:
				n.Merged++
			case PkgDone:
				n.Done++
			case PkgWaiting:
				n.Waiting++
			case PkgSkipped:
				n.Skipped++
			case PkgLeft:
				n.Left++
			case PkgFailed:
				n.Failed++
			case PkgInterrupted:
				n.Interrupted++
			default:
				n.Open++
			}
		}
	}
	return n
}

// Outcome counts what happened to a run on the way (v1.3 G8).
type Outcome struct {
	Resumes, FailedIntegrations, RateLimitPauses, PressureStops, Uncapped int
	PRURL                                                                 string
	PRMerged                                                              bool // not in the events: set by whoever asks the forge
}

// MaxPressureRequeues is how many times the pressure guard may put a package back in the queue; the next
// stop fails it with stage "oom".
const MaxPressureRequeues = 2

// BatchState is the state of one batch.
type BatchState struct {
	N             int
	Status        string // pending | running | integrating | done | failed | held
	PreHead, Head string
	Packages      []PkgState
	Integration   *SessionState
	Joins         []JoinState // the join sessions of a graph run, in the order they started (v2.33)
}

// The statuses of a join session (JoinState.Status).
const (
	JoinRunning = "running"
	JoinDone    = "done"
	JoinFailed  = "failed"
)

// JoinState is one join session of a graph run (v2.33 SPEC G3).
type JoinState struct {
	K int
	// Status is JoinRunning | JoinDone | JoinFailed. One whose run ended without a join.finished stays
	// JoinRunning, so that a resume sees it was cut off.
	Status, Why, Reason, PreHead, Head string
	Packages                           []PackageID // what was still to merge when it started
	Session                            SessionState
}

// PkgState is the state of one package of a batch.
type PkgState struct {
	ID PackageID
	// Status is pending | queued | running | done | left | failed | interrupted | held | question, and for a
	// land's pull request also merged | waiting | skipped.
	Status                       string
	Stage, Reason, Commit        string
	QueuedAt, StartedAt, EndedAt time.Time
	Session                      SessionState
	RateLimited                  int        // how many of its sessions ended on a rate limit
	Pressure                     int        // how many of its sessions the pressure guard stopped
	Capped                       bool       // its last session ran in a memory-capped scope
	Measured                     string     // how its last session's memory was measured: "cgroup" | "tree"
	Land                         *LandState // a land's pull request; nil in a plan run
	// Held: a hold left the package out of its batch (batch.started's held list, the "pkg.held" of v2.3);
	// Unheld: pkg.unheld released that hold, so this run does not hold it again (v2.3 SPEC §3).
	Held, Unheld bool
	// Checkpoint is the commit of the last pkg.checkpoint: the work of a stopped session saved on its branch
	// (v2.5); empty when none.
	Checkpoint string
	// Progress is the last progress of its running session, set by the supervisor from its samples, not from
	// events (v2.5 SPEC §2); zero when none is known.
	Progress Progress
	// Question is what the package's session asked (pkg.question), while it waits for the answer; nil when
	// it asked nothing or pkg.answered cleared it (v2.12).
	Question *PkgQuestionData
	// Base is the commit a graph run's package started from (pkg.worktree), After what it waits on, and Merged
	// says since MergedAt that it is in the feature branch and checked (v2.33). A merged package keeps the
	// status done: PkgMerged is a land's status only.
	Base     string
	Merged   bool
	MergedAt time.Time
	After    []PackageID
	// Containers is the last state of the package's containers (v2.34); its State is empty when it had none.
	Containers PkgContainers
}

// PkgContainers is what is known of a package's containers, from the containers events.
type PkgContainers struct {
	State    string // one of the Containers* states
	Services []string
	Since    time.Time     // when State began
	Waited   time.Duration // all the waits for containers of the package so far
}

// LandState is what a land run knows of one pull request, from the land.* events.
type LandState struct {
	Number         int
	Answer, Action string // from land.read
	Reason         string
	Comments       int
	Failing        []string
	Head           string // the last head pushed
	Replies        int
	Disagreed      int    // replies with verdict "disagree"
	CI             string // the last land.ci state
	Merged         bool
	Method         string
	BranchDeleted  bool
}

// SessionState is what is known of a package's or an integration's session.
type SessionState struct {
	SessionID, Model, Effort string
	ModelFrom, EffortFrom    string // where they came from: FromRow and the others; "" before v2.30
	Asked                    string // the name passed to claude, when it is not Model
	Exit                     int
	Signal                   string
	OOM                      bool
	Timeout                  string
	Duration                 time.Duration // of the last session, once it exited; Total has them all
	Usage                    Usage
	PeakBytes                int64
	PeakCapped               bool          `json:",omitempty"` // it hit its memory cap: the peak is at least PeakBytes
	Earlier                  time.Duration // the sessions before this one
	Started                  time.Time     // when this one started
	// ended is when a session was over: it exited, or its package, integration or run ended without it
	// saying so.
	ended time.Time
}

// Total returns how long all sessions of the package or integration took: the earlier ones and this one, which
// counts up to now while it runs.
func (s SessionState) Total(now time.Time) time.Duration { return s.Earlier + s.last(now) }

// last is how long this session took, up to now while it runs.
func (s SessionState) last(now time.Time) time.Duration {
	switch {
	case s.Duration > 0:
		return s.Duration
	case s.Started.IsZero():
		return 0
	case !s.ended.IsZero():
		now = s.ended
	}
	return max(0, now.Sub(s.Started))
}

// end notes that the session is over at t, unless it is known to be already.
func (s *SessionState) end(t time.Time) {
	if s.ended.IsZero() {
		s.ended = t
	}
}

// Usage returns the token use of every session of the run, integrations and joins included.
func (s RunState) Usage() Usage {
	var u Usage
	for _, b := range s.Batches {
		for _, p := range b.Packages {
			u = u.Add(p.Session.Usage)
		}
		if b.Integration != nil {
			u = u.Add(b.Integration.Usage)
		}
		for _, j := range b.Joins {
			u = u.Add(j.Session.Usage)
		}
	}
	return u
}

// Batch returns batch n (1-based), or nil.
func (s *RunState) Batch(n int) *BatchState {
	if n < 1 || n > len(s.Batches) {
		return nil
	}
	return &s.Batches[n-1]
}

// Pkg returns the state of a package in any batch, or nil.
func (s *RunState) Pkg(id PackageID) *PkgState {
	for i := range s.Batches {
		if p := s.Batches[i].pkg(id); p != nil {
			return p
		}
	}
	return nil
}

func (b *BatchState) pkg(id PackageID) *PkgState {
	for i := range b.Packages {
		if b.Packages[i].ID == id {
			return &b.Packages[i]
		}
	}
	return nil
}

// IntegrationBatch returns n for an integration session's package name "batch-<n>", else 0.
func IntegrationBatch(pkg PackageID) int {
	s, ok := strings.CutPrefix(string(pkg), "batch-")
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0
	}
	return n
}

// IntegrationPkg returns the package name of batch n's integration session: "batch-<n>".
func IntegrationPkg(n int) PackageID { return PackageID("batch-" + strconv.Itoa(n)) }

// JoinPkg returns the package name of a graph run's k-th join session: "join-<k>". Its events have Batch 1.
func JoinPkg(k int) PackageID { return PackageID("join-" + strconv.Itoa(k)) }

// JoinOf returns k for a join session's package name "join-<k>". A plan with batches may have a package of that
// name; a graph plan may not.
func JoinOf(pkg PackageID) (int, bool) {
	s, ok := strings.CutPrefix(string(pkg), "join-")
	if !ok {
		return 0, false
	}
	k, err := strconv.Atoi(s)
	if err != nil || k < 1 || JoinPkg(k) != pkg {
		return 0, false
	}
	return k, true
}

// Join returns the join session named id ("join-<k>") of a graph run, or nil. A package of that name in a plan with
// batches is no join.
func (s *RunState) Join(id PackageID) *JoinState {
	k, ok := JoinOf(id)
	if !ok {
		return nil
	}
	for i := range s.Batches {
		for j := range s.Batches[i].Joins {
			if s.Batches[i].Joins[j].K == k {
				return &s.Batches[i].Joins[j]
			}
		}
	}
	return nil
}

// JoinDir is the folder of join session k in the run folder: batches/1/joins/<k>.
func JoinDir(runDir string, k int) string {
	return filepath.Join(runDir, "batches", "1", "joins", strconv.Itoa(k))
}

// Fold derives a run's state from its events, in order. Data that does not decode is ignored.
func Fold(events []Event) RunState {
	var s RunState
	for _, e := range events {
		s.apply(e)
	}
	s.Questions = 0
	for _, b := range s.Batches {
		for i := range b.Packages {
			p := &b.Packages[i]
			p.After = s.Graph[p.ID]
			if p.Status == PkgQuestion {
				s.Questions++
			}
		}
	}
	return s
}

// batch returns batch n, growing the list with pending batches as needed; nil when n < 1.
func (s *RunState) batch(n int) *BatchState {
	if n < 1 {
		return nil
	}
	for len(s.Batches) < n {
		s.Batches = append(s.Batches, BatchState{N: len(s.Batches) + 1, Status: BatchPending})
	}
	return &s.Batches[n-1]
}

// pkgOf finds the package an event is about: by its batch when set, else by id anywhere. A land run has
// one batch, so an event of it without a batch is about batch 1.
func (s *RunState) pkgOf(e Event) *PkgState {
	if e.Pkg == "" || IntegrationBatch(e.Pkg) > 0 || s.joinK(e.Pkg) > 0 {
		return nil
	}
	if e.Batch == 0 && s.Kind == RunKindLand {
		e.Batch = 1
	}
	if b := s.Batch(e.Batch); b != nil {
		if p := b.pkg(e.Pkg); p != nil {
			return p
		}
	}
	if p := s.Pkg(e.Pkg); p != nil {
		return p
	}
	if b := s.batch(e.Batch); b != nil {
		b.Packages = append(b.Packages, PkgState{ID: e.Pkg, Status: PkgPending})
		return &b.Packages[len(b.Packages)-1]
	}
	return nil
}

// SetProgress keeps p as the last progress of package id's running session (v2.5); an unknown package or a
// progress older than the one kept changes nothing.
func (s *RunState) SetProgress(id PackageID, p Progress) {
	if pk := s.Pkg(id); pk != nil && !p.At.Before(pk.Progress.At) {
		pk.Progress = p
	}
}

// joinK returns k when id names a join session, else 0. A package of that name in a plan with batches is a
// package: run.started or batch.started named it before anything else did.
func (s *RunState) joinK(id PackageID) int {
	k, ok := JoinOf(id)
	if !ok || s.Pkg(id) != nil {
		return 0
	}
	return k
}

// join returns join session k of the run's one batch, made on first use; nil when k < 1.
func (s *RunState) join(k int) *JoinState {
	if k < 1 {
		return nil
	}
	b := s.batch(1)
	for i := range b.Joins {
		if b.Joins[i].K == k {
			return &b.Joins[i]
		}
	}
	b.Joins = append(b.Joins, JoinState{K: k, Status: JoinRunning})
	return &b.Joins[len(b.Joins)-1]
}

// sessionOf returns the session an event is about: a batch's integration, a join session or a package's session.
func (s *RunState) sessionOf(e Event) *SessionState {
	if n := IntegrationBatch(e.Pkg); n > 0 {
		b := s.batch(n)
		if b.Integration == nil {
			b.Integration = &SessionState{}
		}
		return b.Integration
	}
	if j := s.join(s.joinK(e.Pkg)); j != nil {
		return &j.Session
	}
	if p := s.pkgOf(e); p != nil {
		return &p.Session
	}
	return nil
}

func (s *RunState) apply(e Event) {
	switch e.Type {
	case EvRunStarted:
		var d RunStartedData
		if e.Decode(&d) != nil {
			return
		}
		s.ID, s.Project, s.Repo, s.Plan, s.Prefix, s.Feature = d.ID, d.Project, d.Repo, d.Plan, d.Prefix, d.Feature
		s.Kind = RunKind(d.Prefix)
		s.Budget = d.Budget
		if d.Graph != nil {
			s.Graph = d.Graph
		}
		s.Status, s.Reason = RunRunning, ""
		s.StopBy, s.Triage = "", nil
		// A supervisor that starts has no shared services up, whatever the last one left in the events.
		s.Shared.State, s.Shared.Since = "", time.Time{}
		if s.Checkout.Path == "" {
			s.Checkout = CheckoutState{Path: d.Repo, Shared: true}
		}
		for i, ids := range d.Batches {
			b := s.batch(i + 1)
			for _, id := range ids {
				if b.pkg(id) == nil {
					b.Packages = append(b.Packages, PkgState{ID: id, Status: PkgPending})
				}
			}
		}
	case EvRunCheckout:
		var d RunCheckoutData
		if e.Decode(&d) != nil || d.Path == "" {
			return
		}
		s.Checkout = CheckoutState{Path: d.Path, Shared: d.Shared}
	case EvRunWaiting:
		var d RunWaitingData
		if e.Decode(&d) != nil {
			return
		}
		s.Status, s.After, s.AfterBranch = RunWaiting, d.After, d.Branch
	case EvRunCancelled:
		var d RunCancelledData
		if e.Decode(&d) != nil {
			return
		}
		s.Status, s.Reason = RunCancelled, d.Reason
	case EvRunDraining, EvRunStopping:
		if s.Status == RunRunning || s.Status == RunWaiting || s.Status == "" {
			s.Status = RunDraining
		}
		var d ByData
		if e.Decode(&d) == nil && d.By != "" {
			s.StopBy = d.By
		}
	case EvTriageStarted:
		var d TriageStartedData
		if e.Decode(&d) != nil {
			return
		}
		s.Triage = &TriageState{Session: d.Session}
	case EvTriageFinished:
		var d TriageFinishedData
		if e.Decode(&d) != nil {
			return
		}
		if s.Triage == nil {
			s.Triage = &TriageState{}
		}
		s.Triage.Done, s.Triage.Finished = true, d.Finished
		s.Triage.Kind, s.Triage.Next, s.Triage.Confidence, s.Triage.CostUSD = d.Kind, d.Next, d.Confidence, d.CostUSD
	case EvRunFinished:
		var d RunFinishedData
		if e.Decode(&d) != nil {
			return
		}
		s.Status, s.Reason = d.Status, d.Reason
		if s.Kind == RunKindLand {
			// A land's one batch never integrates: it ends with the run.
			for i := range s.Batches {
				if b := &s.Batches[i]; b.Status == BatchPending || b.Status == BatchRunning {
					b.Status = BatchDone
					if d.Status != RunFinished {
						b.Status = BatchFailed
					}
				}
			}
		}
		for i := range s.Batches {
			b := &s.Batches[i]
			if b.Integration != nil {
				b.Integration.end(e.Time)
			}
			for j := range b.Joins {
				b.Joins[j].Session.end(e.Time)
			}
			for j := range b.Packages {
				b.Packages[j].Session.end(e.Time)
			}
		}
		if d.Status != RunFinished {
			for i := range s.Batches {
				if b := &s.Batches[i]; heldBeforeStart(b) {
					b.Status = BatchHeld
				}
				for j := range s.Batches[i].Packages {
					p := &s.Batches[i].Packages[j]
					if p.Status == PkgQueued || p.Status == PkgRunning {
						p.Status = PkgInterrupted
						if p.EndedAt.IsZero() {
							p.EndedAt = e.Time
						}
					}
				}
			}
		}
	case EvBatchStarted:
		var d BatchStartedData
		b := s.batch(e.Batch)
		if b == nil || e.Decode(&d) != nil {
			return
		}
		b.Status, b.PreHead = BatchRunning, d.BaseHead
		if s.Status == RunWaiting {
			s.Status = RunRunning // the run it waited for has finished
		}
		for _, id := range d.Packages {
			if p := b.pkg(id); p == nil {
				b.Packages = append(b.Packages, PkgState{ID: id, Status: PkgPending})
			}
		}
		for _, id := range d.Held {
			p := b.pkg(id)
			if p == nil {
				b.Packages = append(b.Packages, PkgState{ID: id})
				p = &b.Packages[len(b.Packages)-1]
			}
			p.Status, p.Held = PkgHeld, true
		}
	case EvPkgCheckpoint:
		var d PkgCheckpointData
		if e.Decode(&d) != nil {
			return
		}
		if p := s.pkgOf(e); p != nil {
			p.Checkpoint = d.Commit
		}
	case EvPkgUnheld:
		var d PkgUnheldData
		if e.Decode(&d) != nil {
			return
		}
		id := d.Pkg
		if id == "" {
			id = e.Pkg
		}
		for i := range s.Batches {
			b := &s.Batches[i]
			p := b.pkg(id)
			if p == nil {
				continue
			}
			p.Held, p.Unheld = false, true
			if p.Status == PkgHeld {
				p.Status = PkgPending
			}
			if b.Status == BatchHeld {
				b.Status = BatchPending
				for _, q := range b.Packages {
					if q.Held {
						b.Status = BatchHeld
					}
				}
			}
		}
	case EvPkgQuestion:
		var d PkgQuestionData
		if e.Decode(&d) != nil {
			return
		}
		if p := s.pkgOf(e); p != nil {
			p.Status, p.Stage, p.Reason, p.EndedAt = PkgQuestion, VerdictQuestion, "", e.Time
			p.Question = &d
		}
	case EvPkgAnswered:
		// The answer puts the package back in the queue; its session is resumed once admitted (Q3).
		if p := s.pkgOf(e); p != nil {
			p.Question = nil
			if p.Status == PkgQuestion {
				p.Status, p.QueuedAt = PkgQueued, e.Time
				p.Stage, p.Reason, p.EndedAt = "", "", time.Time{}
			}
		}
	case EvPkgQueued:
		if p := s.pkgOf(e); p != nil {
			p.Status, p.QueuedAt = PkgQueued, e.Time
			p.Stage, p.Reason, p.EndedAt = "", "", time.Time{}
		}
	case EvPkgAdmitted, EvPkgWorktree:
		if p := s.pkgOf(e); p != nil {
			p.Status = PkgRunning
			if p.StartedAt.IsZero() || e.Type == EvPkgAdmitted {
				p.StartedAt = e.Time
			}
			var d PkgWorktreeData
			if e.Type == EvPkgWorktree && e.Decode(&d) == nil && d.Base != "" {
				p.Base = d.Base
			}
		}
	case EvPkgMerged:
		var d PkgMergedData
		if e.Decode(&d) != nil {
			return
		}
		if p := s.pkgOf(e); p != nil {
			p.Merged, p.MergedAt = true, e.Time
			if p.Commit == "" {
				p.Commit = d.Commit
			}
		}
	case EvRunRolledBack:
		if b := s.Batch(e.Batch); b != nil {
			for i := range b.Packages {
				b.Packages[i].Merged, b.Packages[i].MergedAt = false, time.Time{}
			}
		}
	case EvJoinStarted:
		var d JoinStartedData
		if e.Decode(&d) != nil {
			return
		}
		if j := s.join(d.K); j != nil {
			j.Status, j.Why, j.Reason, j.PreHead, j.Head = JoinRunning, d.Why, "", d.PreHead, ""
			j.Packages = d.Packages
		}
	case EvJoinFinished:
		var d JoinFinishedData
		if e.Decode(&d) != nil {
			return
		}
		if j := s.join(d.K); j != nil {
			j.Status, j.Reason, j.Head = JoinDone, d.Reason, d.Head
			if !d.OK {
				j.Status = JoinFailed
				s.Outcome.FailedIntegrations++
			}
			j.Session.end(e.Time)
		}
	case EvSessionStarted:
		var d SessionStartedData
		if e.Decode(&d) != nil {
			return
		}
		// A v1.2 event has no capped field: a scope then means capped.
		capped := d.Capped || d.Scope != ""
		if d.Resumed {
			s.Outcome.Resumes++
		}
		if !capped {
			s.Outcome.Uncapped++
		}
		if n := IntegrationBatch(e.Pkg); n > 0 {
			s.batch(n).Status = BatchIntegrating
		} else if p := s.pkgOf(e); p != nil {
			p.Status = PkgRunning
			if p.StartedAt.IsZero() {
				p.StartedAt = e.Time
			}
			p.Capped, p.Measured = capped, d.Measured
		}
		if ss := s.sessionOf(e); ss != nil {
			earlier := ss.Earlier
			if !ss.ended.IsZero() { // else nobody knows how long it ran: its supervisor died
				earlier = ss.Total(ss.ended)
			}
			*ss = SessionState{SessionID: d.SessionID, Model: d.Model, Effort: d.Effort,
				ModelFrom: d.ModelFrom, EffortFrom: d.EffortFrom, Asked: d.Asked,
				PeakBytes: ss.PeakBytes, PeakCapped: ss.PeakCapped, Usage: ss.Usage, Earlier: earlier, Started: e.Time}
		}
	case EvSessionExited:
		var d SessionExitedData
		if e.Decode(&d) != nil {
			return
		}
		if ss := s.sessionOf(e); ss != nil {
			ss.Exit, ss.Signal, ss.OOM, ss.Timeout = d.Exit, d.Signal, d.OOM, d.Timeout
			ss.Duration = time.Duration(d.DurationMS) * time.Millisecond
			ss.end(e.Time)
			// A resumed session adds to what the earlier attempt used.
			ss.Usage = ss.Usage.Add(d.Usage)
		}
		if d.RateLimited {
			if p := s.pkgOf(e); p != nil {
				// The first rate limit puts the package back in the queue, to be resumed once the limit
				// resets; a second one fails it.
				p.RateLimited++
				if p.RateLimited == 1 {
					p.Status, p.QueuedAt = PkgQueued, e.Time
					p.Stage, p.Reason, p.EndedAt = "", "", time.Time{}
				} else {
					p.Status, p.Stage, p.EndedAt = PkgFailed, StageRateLimit, e.Time
					p.Reason = "rate limited again after resuming"
				}
			}
		}
		if d.Pressure {
			s.Outcome.PressureStops++
			if p := s.pkgOf(e); p != nil {
				// The pressure guard put the package back in the queue; the third stop fails it.
				p.Pressure++
				if p.Pressure <= MaxPressureRequeues {
					p.Status, p.QueuedAt = PkgQueued, e.Time
					p.Stage, p.Reason, p.EndedAt = "", "", time.Time{}
				} else {
					p.Status, p.Stage, p.EndedAt = PkgFailed, StageOOM, e.Time
					p.Reason = "stopped by the memory pressure guard " + strconv.Itoa(p.Pressure) + " times"
				}
			}
		}
	case EvMemPeak:
		var d MemPeakData
		if e.Decode(&d) != nil {
			return
		}
		if ss := s.sessionOf(e); ss != nil {
			switch peak := d.CgroupBytes + d.DockerBytes; {
			case peak > ss.PeakBytes:
				ss.PeakBytes, ss.PeakCapped = peak, d.CapHit // a later session may peak higher below a higher cap
			case peak == ss.PeakBytes:
				ss.PeakCapped = ss.PeakCapped || d.CapHit
			}
		}
	case EvPkgFinalized:
		var d PkgFinalizedData
		if e.Decode(&d) != nil {
			return
		}
		if p := s.pkgOf(e); p != nil {
			p.Status, p.Stage, p.Reason, p.Commit, p.EndedAt = d.Verdict, d.Stage, d.Reason, d.Commit, e.Time
			p.Session.end(e.Time)
			if p.Containers.State == ContainersWaiting {
				// Its check gave up its turn and did not come back: nothing waits any more.
				p.Containers.State, p.Containers.Since = "", time.Time{}
			}
		}
	case EvContainers:
		var d ContainersData
		if e.Decode(&d) != nil || d.State == "" {
			return
		}
		if p := s.pkgOf(e); p != nil {
			c := &p.Containers
			if c.State != d.State {
				c.State, c.Since = d.State, e.Time
			}
			if len(d.Services) > 0 {
				c.Services = append([]string(nil), d.Services...)
			}
			c.Waited += time.Duration(d.WaitedMS) * time.Millisecond
		}
	case EvShared:
		var d SharedData
		if e.Decode(&d) != nil || d.State == "" {
			return
		}
		sh := &s.Shared
		if len(d.Services) > 0 {
			sh.Services = append([]string(nil), d.Services...)
		}
		switch d.State {
		case SharedCreated:
			sh.Databases++
		case SharedDropped:
		default:
			if d.State == SharedFailed && d.Package != "" {
				return // one package's part: the services still run
			}
			if sh.State != d.State {
				sh.State, sh.Since = d.State, e.Time
			}
		}
	case EvIntegrationStarted:
		var d IntegrationStartedData
		b := s.batch(e.Batch)
		if b == nil || e.Decode(&d) != nil {
			return
		}
		b.Status = BatchIntegrating
		if d.PreHead != "" {
			b.PreHead = d.PreHead
		}
	case EvIntegrationFinished:
		var d IntegrationFinishedData
		b := s.batch(e.Batch)
		if b == nil || e.Decode(&d) != nil {
			return
		}
		if d.Head != "" {
			b.Head = d.Head
		}
		if b.Integration != nil {
			b.Integration.end(e.Time)
		}
		if !d.OK {
			b.Status = BatchFailed
			s.Outcome.FailedIntegrations++
		}
	case EvBatchFinished:
		var d BatchFinishedData
		b := s.batch(e.Batch)
		if b == nil || e.Decode(&d) != nil {
			return
		}
		s.Carried = append(s.Carried, d.Wiring...)
		if d.OK {
			b.Status = BatchDone
		} else {
			b.Status = BatchFailed
		}
	case EvQueuePaused:
		s.Outcome.RateLimitPauses++
	case EvPROpened:
		var d PROpenedData
		if e.Decode(&d) == nil && d.URL != "" {
			s.Outcome.PRURL = d.URL
		}
	case EvPushDone:
		var d PushDoneData
		if b := s.Batch(e.Batch); b != nil && e.Decode(&d) == nil && d.Head != "" && b.Head == "" {
			b.Head = d.Head
		}
	case EvLandRead:
		var d LandReadData
		if l := s.landOf(e, &d); l != nil {
			if d.Number > 0 {
				l.Number = d.Number
			}
			l.Answer, l.Action, l.Reason, l.Comments = d.Answer, d.Action, d.Reason, d.Comments
			l.Failing = append([]string(nil), d.Failing...)
		}
	case EvLandPushed:
		var d LandPushedData
		if l := s.landOf(e, &d); l != nil && d.Head != "" {
			l.Head = d.Head
		}
	case EvLandReplied:
		var d LandRepliedData
		if l := s.landOf(e, &d); l != nil {
			l.Replies++
			if d.Verdict == "disagree" {
				l.Disagreed++
			}
		}
	case EvLandCI:
		var d LandCIData
		if l := s.landOf(e, &d); l != nil {
			l.CI = d.State
		}
	case EvLandMerged:
		var d LandMergedData
		if l := s.landOf(e, &d); l != nil {
			l.Merged, l.Method, l.BranchDeleted = true, d.Method, d.BranchDeleted
		}
	}
	// run.plan_reloaded, tool.*, check.finished, main.strays, warning, purge.done, session.rate_limited,
	// mem.pressure, notify.sent, services.extra, settings.changed, land.retargeted, land.local_checks and
	// land.commented carry no state: readers take them from the events or the store's index.
}

// landOf decodes a land.* event into d and returns the land state of its pull request, made on first use;
// nil when the data does not decode or the event names no package.
// heldBeforeStart reports whether a running batch was stopped by a hold before any of its packages ran: it
// holds a package, and every other package is still pending, or merged in a graph run (v2.33).
func heldBeforeStart(b *BatchState) bool {
	if b.Status != BatchRunning {
		return false
	}
	held := false
	for _, p := range b.Packages {
		switch {
		case p.Status == PkgHeld:
			held = true
		case p.Status != PkgPending && !p.Merged:
			return false
		}
	}
	return held
}

func (s *RunState) landOf(e Event, d any) *LandState {
	if e.Decode(d) != nil {
		return nil
	}
	p := s.pkgOf(e)
	if p == nil {
		return nil
	}
	if p.Land == nil {
		p.Land = &LandState{Number: LandNumber(p.ID)}
	}
	return p.Land
}
