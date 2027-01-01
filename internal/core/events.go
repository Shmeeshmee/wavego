package core

import (
	"encoding/json"
	"time"
)

// Event is one line of a run's events.jsonl.
type Event struct {
	Seq    int64           `json:"seq"`             // 1, 2, 3... per run, set by Run.Emit
	Time   time.Time       `json:"ts"`              // UTC, RFC 3339 with milliseconds
	Type   string          `json:"type"`            // one of the Ev* constants
	Batch  int             `json:"batch,omitempty"` // 1-based
	Pkg    PackageID       `json:"pkg,omitempty"`   // or "batch-<n>" for an integration session
	Span   string          `json:"span,omitempty"`  // 16 hex
	Parent string          `json:"parent,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

// TimeFormat is the layout of Event.Time in JSON: RFC 3339 in UTC with milliseconds.
const TimeFormat = "2006-01-02T15:04:05.000Z07:00"

// MarshalJSON writes the time in UTC with milliseconds.
func (e Event) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Seq    int64           `json:"seq"`
		Time   string          `json:"ts"`
		Type   string          `json:"type"`
		Batch  int             `json:"batch,omitempty"`
		Pkg    PackageID       `json:"pkg,omitempty"`
		Span   string          `json:"span,omitempty"`
		Parent string          `json:"parent,omitempty"`
		Data   json.RawMessage `json:"data,omitempty"`
	}{e.Seq, e.Time.UTC().Format(TimeFormat), e.Type, e.Batch, e.Pkg, e.Span, e.Parent, e.Data})
}

// NewEvent builds an event of the given type with data marshalled to JSON (nil data: no data).
func NewEvent(typ string, data any) Event {
	e := Event{Type: typ}
	if data != nil {
		if b, err := json.Marshal(data); err == nil {
			e.Data = b
		}
	}
	return e
}

// Decode unmarshals the event's data into v; empty data leaves v unchanged.
func (e Event) Decode(v any) error {
	if len(e.Data) == 0 {
		return nil
	}
	return json.Unmarshal(e.Data, v)
}

// The event types (INTERFACES §4).
const (
	EvRunStarted          = "run.started"
	EvRunPlanReloaded     = "run.plan_reloaded"
	EvRunDraining         = "run.draining"
	EvRunStopping         = "run.stopping"
	EvRunFinished         = "run.finished"
	EvBatchStarted        = "batch.started"
	EvPkgQueued           = "pkg.queued"
	EvPkgAdmitted         = "pkg.admitted"
	EvPkgWorktree         = "pkg.worktree"
	EvSessionStarted      = "session.started"
	EvToolStarted         = "tool.started"
	EvToolFinished        = "tool.finished"
	EvCheckFinished       = "check.finished"
	EvSessionExited       = "session.exited"
	EvMemPeak             = "mem.peak"
	EvMemKill             = "mem.kill"
	EvPkgFinalized        = "pkg.finalized"
	EvMainStrays          = "main.strays"
	EvIntegrationStarted  = "integration.started"
	EvIntegrationFinished = "integration.finished"
	EvBatchFinished       = "batch.finished"
	EvPushDone            = "push.done"
	EvPROpened            = "pr.opened"
	EvWarning             = "warning"
	EvPurgeDone           = "purge.done"
	EvSessionRateLimited  = "session.rate_limited"
	EvQueuePaused         = "queue.paused"
	EvRunWaiting          = "run.waiting"
	EvRunCancelled        = "run.cancelled"
	EvMemPressure         = "mem.pressure"
	EvNotifySent          = "notify.sent"
	EvServicesExtra       = "services.extra"
	EvLandRead            = "land.read"
	EvLandPushed          = "land.pushed"
	EvLandReplied         = "land.replied"
	EvLandCI              = "land.ci"
	EvLandMerged          = "land.merged"
	EvSettingsChanged     = "settings.changed"
	EvLandRetargeted      = "land.retargeted"
	EvLandLocalChecks     = "land.local_checks"
	EvLandCommented       = "land.commented"
	EvTriageStarted       = "triage.started"
	EvTriageFinished      = "triage.finished"
	EvPkgUnheld           = "pkg.unheld"
	EvPkgCheckpoint       = "pkg.checkpoint"  // v2.5: wavego committed a stopped session's work
	EvRunCheckout         = "run.checkout"    // v2.11: the run checkout the run works in
	EvPkgQuestion         = "pkg.question"    // v2.12: a package session asked the owner (PkgQuestionData)
	EvPkgAnswered         = "pkg.answered"    // v2.12: the owner's answer was picked up (PkgAnsweredData)
	EvLandCopilot         = "land.copilot"    // v2.14: a land waited for Copilot's review (LandCopilotData)
	EvBillingBlocked      = "billing.blocked" // v2.14: a land marked the repository's billing down (BillingBlockedData)
	EvBillingCleared      = "billing.cleared" // v2.14: a land cleared the mark (BillingClearedData)
	EvDeployStarted       = "deploy.started"  // v2.18: a deploy run took its commit (DeployStartedData)
	EvDeployRun           = "deploy.run"      // v2.18: the workflow run of a deploy, found or changed (DeployRunData)
	EvDeployFinished      = "deploy.finished" // v2.18: a deploy ended (DeployFinishedData)
	EvDeployFix           = "deploy.fix"      // v2.18: a fix session opened a pull request (DeployFixData)
	EvPkgWrapUp           = "pkg.wrapup"      // v2.20: a session past its turn budget was asked to wrap up (PkgWrapUpData)
	EvTestStarted         = "test.started"    // v2.23: a test run took its commit and areas (TestStartedData)
	EvTestArea            = "test.area"       // v2.23: one area's session ended (TestAreaData)
	EvTestFiled           = "test.filed"      // v2.23: a finding became an issue or ticket, or a comment on one (TestFiledData)
	EvTestFinished        = "test.finished"   // v2.23: a test run ended (TestFinishedData)
	EvLandStale           = "land.stale"      // v2.25: a land updated a branch whose checks ran on an old base (LandStaleData)
	EvLandFlaky           = "land.flaky"      // v2.25: failed jobs passed when re-run (LandFlakyData)
	EvLandBaseRed         = "land.base_red"   // v2.25: a failing check also fails on the base's head (LandBaseRedData)
	EvLandBaseGreen       = "land.base_green" // v2.25: the base's checks passed again (LandBaseGreenData)
	EvPkgMerged           = "pkg.merged"      // v2.33: a graph run's package is merged and checked (PkgMergedData)
	EvJoinStarted         = "join.started"    // v2.33: a graph run needs a join session (JoinStartedData)
	EvJoinFinished        = "join.finished"   // v2.33: a join session ended (JoinFinishedData)
	EvContainers          = "containers"      // v2.34: a package's containers changed state (ContainersData)
	EvShared              = "shared"          // v2.35: the run's shared services changed state, or a package's part of them (SharedData)
	EvRunRolledBack       = "run.rolledback"  // a rollback reset the feature branch (RunRolledBackData)
)

// EventTypes lists every event type in the order of INTERFACES §4.
var EventTypes = []string{
	EvRunStarted, EvRunPlanReloaded, EvRunDraining, EvRunStopping, EvRunFinished, EvBatchStarted,
	EvPkgQueued, EvPkgAdmitted, EvPkgWorktree, EvSessionStarted, EvToolStarted, EvToolFinished,
	EvCheckFinished, EvSessionExited, EvMemPeak, EvMemKill, EvPkgFinalized, EvMainStrays, EvIntegrationStarted,
	EvIntegrationFinished, EvBatchFinished, EvPushDone, EvPROpened, EvWarning, EvPurgeDone,
	EvSessionRateLimited, EvQueuePaused, EvRunWaiting, EvRunCancelled, EvMemPressure, EvNotifySent,
	EvServicesExtra, EvLandRead, EvLandPushed, EvLandReplied, EvLandCI, EvLandMerged,
	EvSettingsChanged, EvLandRetargeted, EvLandLocalChecks, EvLandCommented, EvTriageStarted, EvTriageFinished,
	EvPkgUnheld, EvPkgCheckpoint, EvRunCheckout, EvPkgQuestion, EvPkgAnswered,
	EvLandCopilot, EvBillingBlocked, EvBillingCleared,
	EvDeployStarted, EvDeployRun, EvDeployFinished, EvDeployFix,
	EvPkgWrapUp,
	EvTestStarted, EvTestArea, EvTestFiled, EvTestFinished,
	EvLandStale, EvLandFlaky, EvLandBaseRed, EvLandBaseGreen,
	EvPkgMerged, EvJoinStarted, EvJoinFinished,
	EvContainers,
	EvShared,
	EvRunRolledBack,
}

// The stages a package or integration can stop at (pkg.finalized and integration.finished).
const (
	StageQueue       = "queue"
	StageWorktree    = "worktree"
	StageSession     = "session"
	StageTimeout     = "timeout"
	StageOOM         = "oom"
	StageVerify      = "verify"
	StageReport      = "report"
	StageIntegration = "integration"
	StagePush        = "push"
	StagePR          = "pr"
	StageRateLimit   = "rate_limit" // rate limited a second time
	StageReview      = "review"     // a land: the pull request waits for, or was stopped by, its reviewer
	StageCI          = "ci"         // a land: a check failed, stayed pending or timed out
	StageConflict    = "conflict"   // a land: the base does not merge into the pull request
	StageCIBlocked   = "ci_blocked" // a land: the forge's checks cannot run and nothing ran them here (v1.8)
	StageProtected   = "protected"  // a land: the base branch's rules refuse the merge to wavego (v1.8)
	StageStalled     = "stalled"    // the session made no progress for run.stall_timeout (v2.5)
	StageCeiling     = "ceiling"    // the session reached run.timeout (v2.5)
	StageStopped     = "stopped"    // the owner stopped the session; its work was checkpointed (v2.5)
)

// The kinds of progress a session makes (v2.5 SPEC §2).
const (
	ProgressOutput = "output" // new output in the session's stream
	ProgressCPU    = "cpu"    // CPU time used by the session's processes
	ProgressFiles  = "files"  // a file changed in the worktree
	ProgressCommit = "commit" // the branch head moved
)

// Progress is the last sign of life of a running session (v2.5). It is not written as an event for every
// sample: the supervisor keeps the last one per package in its RunState (RunState.SetProgress).
type Progress struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"` // ProgressOutput | ProgressCPU | ProgressFiles | ProgressCommit
	// Turns is the session's main-thread turns so far, and Boundary is true when the last main-thread
	// assistant message's tool calls have all returned, so the session is between turns (v2.20 SPEC B2).
	Turns    int  `json:"turns,omitempty"`
	Boundary bool `json:"boundary,omitempty"`
}

// PkgCheckpointData is the data of pkg.checkpoint: the commit wavego made of a stopped session's work in its
// worktree (v2.5 SPEC §3).
type PkgCheckpointData struct {
	Pkg    PackageID `json:"pkg"`
	Commit string    `json:"commit"`
	Reason string    `json:"reason"` // what stopped the session: "stalled" | "ceiling" | "oom" | "stopped"
	Files  []string  `json:"files"`  // the files the checkpoint committed
}

// RunStartedData is the data of run.started. ID, Project and Batches are there so Fold needs nothing else.
type RunStartedData struct {
	ID      string        `json:"id"`
	Project string        `json:"project"`
	Repo    string        `json:"repo"`
	Plan    string        `json:"plan"`
	Prefix  string        `json:"prefix"`
	Feature string        `json:"feature"`
	PR      PRMode        `json:"pr"`
	Max     int           `json:"max"`
	PID     int           `json:"pid"`
	Argv    []string      `json:"argv"`
	Batches [][]PackageID `json:"batches,omitempty"`
	Budget  float64       `json:"budget,omitempty"` // dollars; 0: no cap
	// Graph is what each package of a graph run waits on (v2.33); nil: a run with batches.
	Graph map[PackageID][]PackageID `json:"graph,omitempty"`
}

// RunCheckoutData is the data of run.checkout (v2.11 SPEC R1), emitted after run.started: the folder the run
// works in, whether this start made it, and whether it is the main checkout (shared).
type RunCheckoutData struct {
	Path    string `json:"path"`
	Created bool   `json:"created"`
	Shared  bool   `json:"shared"` // the main checkout is used
}

// PlanReloadedData is the data of run.plan_reloaded.
type PlanReloadedData struct {
	Changed []string `json:"changed"`
}

// ByData is the data of run.draining and run.stopping.
type ByData struct {
	By string `json:"by"` // "signal" | "stop" | "budget"
}

// RunFinishedData is the data of run.finished.
type RunFinishedData struct {
	Status string `json:"status"` // "finished" | "stopped" | "interrupted"
	Reason string `json:"reason"`
}

// PkgUnheldData is the data of pkg.unheld (v2.3 SPEC §3): the hold of package Pkg was released for this run,
// by "chat" (wave_resume's unhold) or "cli" (wavego resume --unhold). The run does not hold it again.
type PkgUnheldData struct {
	Pkg PackageID `json:"pkg"`
	By  string    `json:"by"`
}

// Who released a hold (PkgUnheldData.By).
const (
	UnheldByChat = "chat"
	UnheldByCLI  = "cli"
)

// BatchStartedData is the data of batch.started. Held lists the packages of the batch left out by "hold".
type BatchStartedData struct {
	Packages []PackageID `json:"packages"`
	BaseHead string      `json:"base_head"`
	Held     []PackageID `json:"held,omitempty"`
}

// PkgQueuedData is the data of pkg.queued.
type PkgQueuedData struct {
	Lease    string   `json:"lease"`
	Estimate int64    `json:"estimate"`
	Class    string   `json:"class,omitempty"`    // "bare" | "stack" | "svc:a,b"; "" before v1.4
	Services []string `json:"services,omitempty"` // what the package may start; nil: anything
	// BriefBytes is the size of the brief without inlined reads, BriefInlinedBytes with them (v1.7); 0
	// before v1.7.
	BriefBytes        int `json:"brief_bytes,omitempty"`
	BriefInlinedBytes int `json:"brief_inlined_bytes,omitempty"`
	// Inlined and Outlined name the brief's reads put in whole and given as an outline (v1.8); nil before.
	Inlined  []string `json:"inlined,omitempty"`
	Outlined []string `json:"outlined,omitempty"`
	// TurnBudget is the package's turn budget and TurnBudgetSource where it came from: "column", "header",
	// "estimate" or "default" (v2.20 SPEC B1); unset before v2.20 and for an integration session.
	TurnBudget       int    `json:"turn_budget,omitempty"`
	TurnBudgetSource string `json:"turn_budget_source,omitempty"`
}

// PkgWrapUpData is the data of pkg.wrapup (v2.20 SPEC B2): the session's main-thread turns passed its budget
// times run.turn_budget_margin, so wavego stopped it at a turn boundary and resumed it with the wrap-up prompt.
type PkgWrapUpData struct {
	Turns  int `json:"turns"`
	Budget int `json:"budget"`
}

// ServicesExtraData is the data of services.extra: compose services that ran in a package's worktree although
// the plan did not allow them.
type ServicesExtraData struct {
	Services []string `json:"services"`
}

// SettingsChangedData is the data of settings.changed: the config keys a supervisor reloaded.
type SettingsChangedData struct {
	Keys []string `json:"keys"`
}

// PkgAdmittedData is the data of pkg.admitted.
type PkgAdmittedData struct {
	WaitedMS int64 `json:"waited_ms"`
}

// PkgWorktreeData is the data of pkg.worktree.
type PkgWorktreeData struct {
	Path    string `json:"path"`
	Branch  string `json:"branch"`
	Created bool   `json:"created"`
	// Base is the commit of the feature branch the worktree was made from, in a graph run (v2.33 SPEC G2).
	Base string `json:"base,omitempty"`
	// Brief is set in a graph run: the brief as the session gets it, built from the worktree. It counts instead of the
	// one in pkg.queued, which was built before there was a worktree.
	Brief *BriefData `json:"brief,omitempty"`
}

// BriefData is a brief's sizes and the reads in it, as in PkgQueuedData.
type BriefData struct {
	Bytes        int      `json:"bytes"`
	InlinedBytes int      `json:"inlined_bytes"`
	Inlined      []string `json:"inlined,omitempty"`
	Outlined     []string `json:"outlined,omitempty"`
}

// PkgMergedData is the data of pkg.merged (v2.33 SPEC G3): the package is in the feature branch and the merge
// check passed, so what waits on it may start.
type PkgMergedData struct {
	Commit string `json:"commit"` // the package's commit
	Head   string `json:"head"`   // the feature branch after the merge
	By     string `json:"by"`     // MergedByCode, or the join session that merged it, such as "join-2"
}

// RunRolledBackData is the data of run.rolledback: the feature branch went back to the commit before the event's
// batch. In a graph run no package is merged any more; what the packages made stays on their branches.
type RunRolledBackData struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// MergedByCode is PkgMergedData.By of a merge wavego made itself.
const MergedByCode = "code"

// JoinStartedData is the data of join.started (v2.33 SPEC G3). The event has Batch 1 and Pkg JoinPkg(K).
type JoinStartedData struct {
	K        int         `json:"k"`                  // 1, 2, ...
	Packages []PackageID `json:"packages,omitempty"` // still to merge
	Why      string      `json:"why"`                // JoinConflict | JoinCheck | JoinNotes
	Notes    int         `json:"notes,omitempty"`    // how many open integration notes it takes
	PreHead  string      `json:"pre_head"`
}

// Why a join session starts (JoinStartedData.Why).
const (
	JoinConflict = "conflict" // a merge conflicts
	JoinCheck    = "check"    // the merge check failed
	JoinNotes    = "notes"    // a package about to start waits on one with an open integration note
)

// JoinFinishedData is the data of join.finished (v2.33).
type JoinFinishedData struct {
	K      int    `json:"k"`
	OK     bool   `json:"ok"`
	Head   string `json:"head"`
	Reason string `json:"reason"`
}

// The states of a package's containers (ContainersData.State).
const (
	ContainersWaiting = "waiting" // a check waits for room
	ContainersUp      = "up"      // a check uses them
	ContainersIdle    = "idle"    // up, and no check uses them
	ContainersStopped = "stopped"
	ContainersFailed  = "failed" // the services did not start
)

// Why containers were stopped (ContainersData.Why with ContainersStopped).
const (
	ContainersWhyIdle   = "idle"   // no check used them for containers.idle
	ContainersWhyWanted = "wanted" // another request needed the room
	ContainersWhyMemory = "memory" // available memory fell below memory.floor
	ContainersWhyEnded  = "ended"  // the package or the check that owned them ended
)

// ContainersData is the data of containers (v2.34).
type ContainersData struct {
	State    string   `json:"state"` // one of the Containers* states
	Services []string `json:"services,omitempty"`
	Lease    string   `json:"lease,omitempty"`
	WaitedMS int64    `json:"waited_ms,omitempty"` // with up: the wait for the lease before it
	Place    int      `json:"place,omitempty"`     // with waiting: the place in the queue
	Why      string   `json:"why,omitempty"`       // with stopped one of the ContainersWhy*, with failed the error
	Bytes    int64    `json:"bytes,omitempty"`     // with stopped: the peak
}

// The states of a run's shared services (SharedData.State).
const (
	SharedUp      = "up"      // the services run and are prepared
	SharedCreated = "created" // what one package needs was made
	SharedDropped = "dropped" // and removed
	SharedStopped = "stopped"
	SharedFailed  = "failed" // the services did not start; with a package, its create or drop failed and they still run
)

// SharedData is the data of shared (v2.35).
type SharedData struct {
	State    string    `json:"state"` // one of the Shared* states
	Services []string  `json:"services,omitempty"`
	Project  string    `json:"project,omitempty"` // the compose project
	Package  PackageID `json:"package,omitempty"` // with created and dropped, and with failed when it is about one package
	TookMS   int64     `json:"took_ms,omitempty"`
	Why      string    `json:"why,omitempty"` // with stopped the reason, with failed the error
}

// SessionStartedData is the data of session.started.
type SessionStartedData struct {
	Kind       string `json:"kind"` // "package" | "integration"
	PID        int    `json:"pid"`
	Scope      string `json:"scope"`
	Model      string `json:"model"`
	Effort     string `json:"effort"`
	SessionID  string `json:"session_id"`
	Resumed    bool   `json:"resumed"`
	BriefBytes int    `json:"brief_bytes"`
	// Argv is the command line the session ran, with the prompt replaced by PromptPlaceholder.
	Argv      []string `json:"argv,omitempty"`
	StrictMCP bool     `json:"strict_mcp"` // started without the user's MCP servers
	Capped    bool     `json:"capped"`     // the session runs in a memory-capped scope
	Measured  string   `json:"measured"`   // how its memory is measured: "cgroup" | "tree"
	// UncappedWhy says why an uncapped session has no memory-capped scope; empty when capped.
	UncappedWhy string `json:"uncapped_why,omitempty"`
	// ModelFrom and EffortFrom say where the model and the effort came from (FromRow and the others); empty
	// in events before v2.30.
	ModelFrom  string `json:"model_from,omitempty"`
	EffortFrom string `json:"effort_from,omitempty"`
	// Asked is the name passed to claude, when it is not the model that ran ("opus").
	Asked string `json:"asked,omitempty"`
}

// How a session's memory is measured (SessionStartedData.Measured).
const (
	MeasuredCgroup = "cgroup"
	MeasuredTree   = "tree"
)

// PromptPlaceholder stands for the prompt in SessionStartedData.Argv.
const PromptPlaceholder = "<prompt>"

// SessionRateLimitedData is the data of session.rate_limited.
type SessionRateLimitedData struct {
	ResetsAt string `json:"resets_at"` // RFC 3339, or "" when unknown
	Message  string `json:"message"`
}

// QueuePausedData is the data of queue.paused.
type QueuePausedData struct {
	Until  string `json:"until"` // RFC 3339
	Reason string `json:"reason"`
}

// RunWaitingData is the data of run.waiting: the run waits for run After to finish, on branch Branch.
type RunWaitingData struct {
	After  string `json:"after"`
	Branch string `json:"branch"`
}

// RunCancelledData is the data of run.cancelled.
type RunCancelledData struct {
	Reason string `json:"reason"`
}

// ToolStartedData is the data of tool.started.
type ToolStartedData struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Summary    string `json:"summary"`     // at most 120 characters, one line
	ParentTool string `json:"parent_tool"` // the Agent call's id for a subagent's tool, else empty
	AgentID    string `json:"agent_id"`
}

// ToolFinishedData is the data of tool.finished.
type ToolFinishedData struct {
	ID         string `json:"id"`
	OK         bool   `json:"ok"`
	DurationMS int64  `json:"duration_ms"`
}

// CheckFinishedData is the data of check.finished.
type CheckFinishedData struct {
	Name       string `json:"name"`
	OK         bool   `json:"ok"`
	Exit       int    `json:"exit"`
	DurationMS int64  `json:"duration_ms"`
	Log        string `json:"log"`
	WaitMS     int64  `json:"wait_ms,omitempty"` // time waited for a check slot; older lines have none
	OOM        bool   `json:"oom,omitempty"`     // the check was killed at its memory cap
	MemCap     int64  `json:"mem_cap,omitempty"` // the check's memory cap in bytes; 0 when it ran without one
}

// SessionExitedData is the data of session.exited.
type SessionExitedData struct {
	Exit           int    `json:"exit"`
	Signal         string `json:"signal"`
	OOM            bool   `json:"oom"`
	Timeout        string `json:"timeout"` // "" | "total" | "idle", and from v2.5 "stall" | "ceiling"
	DurationMS     int64  `json:"duration_ms"`
	Turns          int    `json:"turns"`
	Error          string `json:"error"`
	TerminalReason string `json:"terminal_reason"`
	Usage          Usage  `json:"usage"`
	RateLimited    bool   `json:"rate_limited"` // the session ended on a rate limit
	Pressure       bool   `json:"pressure"`     // stopped by the memory pressure guard
	// IdleReason says, for an idle timeout, what the session was doing: the tool in progress and its
	// command, or empty (v2.1).
	IdleReason string `json:"idle_reason,omitempty"`
	// StallReason is, for a session stopped for time (v2.5), the reason as SPEC §2 words it: "stalled: no
	// output, no CPU and no file change for 15m (last tool: ...)" or "ceiling: ran 4h".
	StallReason string `json:"stall_reason,omitempty"`
	// KillCause says, for a session a signal wavego did not send ended, who sent it: one of the Kill causes.
	KillCause string `json:"kill_cause,omitempty"`
}

// The causes of a kill (MemKillData.Cause, SessionExitedData.KillCause).
const (
	KillCap     = "cap"     // the session's own memory cap
	KillMachine = "machine" // the machine, or a group above the session's, ran out of memory
	KillOomd    = "oomd"    // systemd-oomd
	KillUnknown = "unknown" // nothing says who
)

// MemKillData is the data of mem.kill: the kernel killed a process of a session for memory. Process, PID and
// Bytes come from the kernel's log; they are empty when it cannot be read.
type MemKillData struct {
	Cause   string `json:"cause"`             // KillCap or KillMachine
	Cap     int64  `json:"cap"`               // the session's memory cap
	Process string `json:"process,omitempty"` // as the kernel names it: at most 15 characters
	PID     int    `json:"pid,omitempty"`
	Bytes   int64  `json:"bytes,omitempty"`   // its resident memory when it was killed
	Command string `json:"command,omitempty"` // the session's command it most likely came from
	// N is the number of that command among those of the session with kills at the cap; OfCommand is which of its
	// kills this is. Both 0 for KillMachine.
	N         int `json:"n"`
	OfCommand int `json:"of_command,omitempty"`
	// SampleAgeMS is how old the last memory sample was when the kill was seen; 0: not known.
	SampleAgeMS int64 `json:"sample_age_ms,omitempty"`
	// SampleBytes is what that sample read.
	SampleBytes int64 `json:"sample_bytes,omitempty"`
}

// MemPressureData is the data of mem.pressure: available memory fell below the floor and the guard stopped
// a session (StoppedPkg empty: none was running).
type MemPressureData struct {
	Available    int64     `json:"available"`
	Floor        int64     `json:"floor"`
	StoppedPkg   PackageID `json:"stopped_pkg"`
	StoppedBytes int64     `json:"stopped_bytes"`
	By           string    `json:"by,omitempty"` // the run whose guard asked for the stop; empty: this run's own guard (v2.1)
}

// The kinds of notify.sent.
const (
	NotifyDesktop = "desktop"
	NotifyCommand = "command"
)

// NotifySentData is the data of notify.sent.
type NotifySentData struct {
	Kind string `json:"kind"` // "desktop" | "command"
	OK   bool   `json:"ok"`
}

// MemPeakData is the data of mem.peak.
type MemPeakData struct {
	CgroupBytes int64 `json:"cgroup_bytes"`
	DockerBytes int64 `json:"docker_bytes"`
	Estimate    int64 `json:"estimate"`
	// CapHit is set when the session hit its memory cap: it would have used more, so the peak is at least this.
	CapHit bool `json:"cap_hit,omitempty"`
}

// The verdicts of pkg.finalized. Merged, waiting and skipped are verdicts of a land's pull requests.
const (
	VerdictDone        = "done"
	VerdictLeft        = "left"
	VerdictFailed      = "failed"
	VerdictInterrupted = "interrupted"
	VerdictMerged      = "merged"   // a land merged the pull request
	VerdictWaiting     = "waiting"  // a land fixed or answered it and waits for the reviewer
	VerdictSkipped     = "skipped"  // a land did not touch it: no word from a reviewer, held, a fork, a draft
	VerdictQuestion    = "question" // v2.12: the session asked the owner; also a Stage and a package state
)

// PkgFinalizedData is the data of pkg.finalized.
type PkgFinalizedData struct {
	Verdict string `json:"verdict"` // "done" | "left" | "failed" | "interrupted" | "merged" | "waiting" | "skipped" | "question"
	Stage   string `json:"stage"`
	Reason  string `json:"reason"`
	Commit  string `json:"commit"`
	// InlinedUsed and InlinedUnused are which of the brief's inlined reads the package's sessions referred to
	// and which they never used, as repository-relative paths (v2.20 SPEC U1); nil when nothing was counted.
	InlinedUsed   []string `json:"inlined_used,omitempty"`
	InlinedUnused []string `json:"inlined_unused,omitempty"`
}

// MainStraysData is the data of main.strays.
type MainStraysData struct {
	Files []string `json:"files"`
}

// IntegrationStartedData is the data of integration.started.
type IntegrationStartedData struct {
	PreHead string `json:"pre_head"`
}

// IntegrationFinishedData is the data of integration.finished.
type IntegrationFinishedData struct {
	OK     bool   `json:"ok"`
	Stage  string `json:"stage"`
	Reason string `json:"reason"`
	Head   string `json:"head"`
}

// BatchFinishedData is the data of batch.finished.
type BatchFinishedData struct {
	OK bool `json:"ok"`
	// Wiring are the `wiring:` notes of the batch's package reports, word for word, each as "<pkg>: <text>"
	// (v1.9); absent in older runs.
	Wiring []string `json:"wiring,omitempty"`
}

// PushDoneData is the data of push.done.
type PushDoneData struct {
	Branch string `json:"branch"`
	Head   string `json:"head"`
}

// PROpenedData is the data of pr.opened.
type PROpenedData struct {
	Mode    PRMode `json:"mode"`
	URL     string `json:"url"`
	Base    string `json:"base"`
	Head    string `json:"head"`
	Updated bool   `json:"updated"`
	Copilot string `json:"copilot"` // "requested" | "already" | "failed"
}

// LandReadData is the data of land.read: what a land read of one pull request and what it decided.
type LandReadData struct {
	Number   int      `json:"number"`
	Answer   string   `json:"answer"`        // "none" | "approved" | "land" | "changes_requested" | "hold"
	Action   string   `json:"action"`        // "skip" | "merge" | "fix_merge" | "fix_wait"
	Reason   string   `json:"reason"`        // one line a person can read
	Comments int      `json:"comments"`      // the comments the fix session must deal with
	Failing  []string `json:"failing"`       // the names of the failing checks
	URL      string   `json:"url,omitempty"` // the pull request's address; absent in runs before it was added
}

// LandPushedData is the data of land.pushed: a fix session's work was pushed to the pull request's branch.
type LandPushedData struct {
	Number int    `json:"number"`
	Head   string `json:"head"`
}

// LandRepliedData is the data of land.replied: a reply was posted to one comment.
type LandRepliedData struct {
	Number  int    `json:"number"`
	Comment string `json:"comment"` // the comment's id
	Verdict string `json:"verdict"` // "fixed" | "answered" | "disagree"
}

// The states of land.ci.
const (
	CIPass    = "pass"
	CIFail    = "fail"
	CIPending = "pending"
	CITimeout = "timeout"
	CIBlocked = "blocked" // the checks never started, for an account reason (v1.8)
)

// LandCIData is the data of land.ci: what the checks of a pull request came to.
type LandCIData struct {
	Number int    `json:"number"`
	State  string `json:"state"` // "pass" | "fail" | "pending" | "timeout" | "blocked"
}

// The sources of land.local_checks.
const (
	LocalSourceFile = ".wavego/checks"
	LocalSourceMake = "make check"
)

// LandLocalChecksData is the data of land.local_checks: a land ran the checks on this machine because the
// forge's could not run (v1.8). Fold ignores it.
type LandLocalChecksData struct {
	PR       int      `json:"pr"`
	Commit   string   `json:"commit"`
	Source   string   `json:"source"` // ".wavego/checks" | "make check"
	Commands []string `json:"commands"`
	OK       bool     `json:"ok"`
	Failed   string   `json:"failed,omitempty"` // the command that failed; "" when OK
}

// The kinds of land.commented.
const CommentLocalChecks = "local_checks"

// LandCommentedData is the data of land.commented: a land posted a conversation comment on a pull request
// (v1.8). Fold ignores it.
type LandCommentedData struct {
	PR   int    `json:"pr"`
	Kind string `json:"kind"` // "local_checks"
}

// LandCopilotData is the data of land.copilot: one per pull request that had Copilot requested without its
// review (v2.14). Fold ignores it.
type LandCopilotData struct {
	Number  int    `json:"number"`
	Waited  string `json:"waited"`  // how long the land waited, as a duration ("3m0s")
	Outcome string `json:"outcome"` // reviewed | timeout | blocked | not_requested
}

// BillingBlockedData is the data of billing.blocked (v2.14). Fold ignores it.
type BillingBlockedData struct {
	PR     int    `json:"pr"`
	Reason string `json:"reason"`
	Link   string `json:"link,omitempty"`
}

// BillingClearedData is the data of billing.cleared (v2.14). Fold ignores it.
type BillingClearedData struct {
	PR          int   `json:"pr"`
	MergedLocal []int `json:"merged_local,omitempty"`
}

// DeployStartedData is the data of deploy.started (v2.18 D2): the commit a deploy run deploys and the
// workflow file it goes through.
type DeployStartedData struct {
	Commit   string `json:"commit"`
	Workflow string `json:"workflow"`
}

// DeployRunData is the data of deploy.run (v2.18 D2): the GitHub Actions run of a deploy, written when it is
// found and when its status changes.
type DeployRunData struct {
	ID     int64  `json:"id"`
	URL    string `json:"url"`
	Status string `json:"status"` // queued | in_progress | completed
}

// DeployFinishedData is the data of deploy.finished (v2.18 D2, D4).
type DeployFinishedData struct {
	Verdict string `json:"verdict"` // done | waiting | failed
	Stage   string `json:"stage"`
	Reason  string `json:"reason"`
}

// DeployFixData is the data of deploy.fix (v2.18 D4): the pull request a fix session opened.
type DeployFixData struct {
	PR string `json:"pr"` // the pull request's URL
}

// The run kind, prefix and session kind of a deploy (v2.18 D2). A deploy run has one batch, whose one package
// is DeployPkg of its commit, and never integrates.
const (
	RunKindDeploy = "deploy"
	DeployPrefix  = "deploy"
	KindDeploy    = "deploy"
)

// DeployPkg returns the package name of a deploy of commit sha: "deploy-<short sha>", the first 7 characters.
func DeployPkg(sha string) PackageID {
	if len(sha) > 7 {
		sha = sha[:7]
	}
	return PackageID("deploy-" + sha)
}

// TestStartedData is the data of test.started (v2.23 T2): where the run tests, the commit and its areas.
type TestStartedData struct {
	Where  string   `json:"where"` // local | staging
	Commit string   `json:"commit"`
	Areas  []string `json:"areas"`
}

// TestAreaData is the data of test.area (v2.23 T2): how one area's session ended and how many findings it wrote.
type TestAreaData struct {
	Area     string `json:"area"`
	Status   string `json:"status"` // the package's verdict: done | failed | interrupted
	Findings int    `json:"findings"`
}

// TestFiledData is the data of test.filed (v2.23 T3): the issue or ticket a finding became; Again when it was
// already open and got a comment instead.
type TestFiledData struct {
	Area  string `json:"area"`
	URL   string `json:"url"`
	Again bool   `json:"again"`
}

// TestFinishedData is the data of test.finished (v2.23 T2, T3): the findings of the run and how many were filed.
type TestFinishedData struct {
	Findings int `json:"findings"`
	Filed    int `json:"filed"`
}

// LandStaleData is the data of land.stale: the checks failed on a branch behind its base, and the land
// updated the branch instead of starting a fix session (v2.25 SPEC L1). Fold ignores it.
type LandStaleData struct {
	Number   int    `json:"number"`
	BaseHead string `json:"base_head"` // the base's head commit the branch was behind
}

// LandFlakyData is the data of land.flaky: failed checks passed when their jobs were re-run (v2.25 SPEC L2).
// Fold ignores it.
type LandFlakyData struct {
	Number        int      `json:"number"`
	Checks        []string `json:"checks"`         // the names of the checks that failed, then passed
	FirstFailures []string `json:"first_failures"` // the first failure lines of the earlier log, at most 10
}

// LandBaseRedData is the data of land.base_red: checks that fail on the pull request also fail on the base
// branch's head, so the land waits for the base instead of a fix session (v2.25 SPEC L3). Fold ignores it.
type LandBaseRedData struct {
	Number int      `json:"number"`
	Checks []string `json:"checks"`           // the names of the checks that fail on both
	SHA    string   `json:"sha"`              // the base's head commit
	Base   string   `json:"base,omitempty"`   // the base branch's name
	Reason string   `json:"reason,omitempty"` // the waiting reason, which the report shows
}

// LandBaseGreenData is the data of land.base_green: the base's head passed the checks a land waited on
// (v2.25 SPEC L3). Fold ignores it.
type LandBaseGreenData struct {
	Number int    `json:"number"`
	SHA    string `json:"sha"` // the base's head commit that passed
}

// LandMergedData is the data of land.merged.
type LandMergedData struct {
	Number        int    `json:"number"`
	Method        string `json:"method"` // "squash" | "merge" | "rebase"
	BranchDeleted bool   `json:"branch_deleted"`
}

// LandRetargetedData is the data of land.retargeted: a stacked pull request was re-pointed to the branch the
// one under it was merged into. Fold ignores it.
type LandRetargetedData struct {
	PR   int    `json:"pr"`
	From string `json:"from"`
	To   string `json:"to"`
}

// The ticket events (v2.8). They go into the machine's events.jsonl, not a run's; Fold never sees them.
const (
	EventTicketPicked   = "ticket.picked"
	EventTicketIgnored  = "ticket.ignored"
	EventTicketPlanned  = "ticket.planned"
	EventTicketQuestion = "ticket.question"
	EventTicketStarted  = "ticket.started"
	EventTicketReview   = "ticket.review"
	EventTicketBlocked  = "ticket.blocked"
	EventTicketMerging  = "ticket.merging"
	EventTicketMerged   = "ticket.merged"
	EventTicketDropped  = "ticket.dropped"
)

// TicketEventTypes lists the ticket events. They are not in EventTypes, which are a run's.
var TicketEventTypes = []string{
	EventTicketPicked, EventTicketIgnored, EventTicketPlanned, EventTicketQuestion, EventTicketStarted,
	EventTicketReview, EventTicketBlocked, EventTicketMerging, EventTicketMerged, EventTicketDropped,
}

// TicketEventData is the data of every ticket event.
type TicketEventData struct {
	Repo   string      `json:"repo"`
	Number int         `json:"number"`
	State  TicketState `json:"state"`
	Run    string      `json:"run,omitempty"`
	PR     int         `json:"pr,omitempty"`
	Reason string      `json:"reason,omitempty"`
}

// WarningData is the data of warning.
type WarningData struct {
	Text string `json:"text"`
}

// PurgeDoneData is the data of purge.done: what the purge after a run removed. Fold ignores it.
type PurgeDoneData struct {
	PlanCommit  string   `json:"plan_commit"`
	PlanArchive string   `json:"plan_archive"`
	Branches    []string `json:"branches"`
	Files       int      `json:"files"`
	Bytes       int64    `json:"bytes"`
	Warnings    []string `json:"warnings"`
}

// Usage is the token use and cost of a session: the sum of the result's modelUsage entries.
type Usage struct {
	Input      int64            `json:"input"`
	Output     int64            `json:"output"`
	CacheRead  int64            `json:"cache_read"`
	CacheWrite int64            `json:"cache_write"`
	CostUSD    float64          `json:"cost_usd"`
	ByModel    map[string]Usage `json:"by_model,omitempty"` // without nested ByModel
	// Partial is set when the session gave no final result and the counts come from the messages seen (v2.1).
	Partial bool `json:"partial,omitempty"`
}

// Add returns the sum of u and o, ByModel merged.
func (u Usage) Add(o Usage) Usage {
	r := Usage{
		Input: u.Input + o.Input, Output: u.Output + o.Output,
		CacheRead: u.CacheRead + o.CacheRead, CacheWrite: u.CacheWrite + o.CacheWrite,
		CostUSD: u.CostUSD + o.CostUSD, Partial: u.Partial || o.Partial,
	}
	if len(u.ByModel)+len(o.ByModel) > 0 {
		r.ByModel = map[string]Usage{}
		for _, m := range []map[string]Usage{u.ByModel, o.ByModel} {
			for k, v := range m {
				v.ByModel = nil
				r.ByModel[k] = r.ByModel[k].Add(v)
			}
		}
	}
	return r
}

// Total returns all tokens: input, output and both cache counts.
func (u Usage) Total() int64 { return u.Input + u.Output + u.CacheRead + u.CacheWrite }
