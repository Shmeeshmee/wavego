// Package ticketplan runs the planning session of a ticket (v2.8 SPEC §3): one headless session, read-only in a
// detached worktree of the base branch, that turns a GitHub or Jira issue into a small plan or into questions.
// The plan is checked and stored as issue-<n> in the repository's plan store.
package ticketplan

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/mem"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/session"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/triage"
)

// Options say which issue to plan and how.
type Options struct {
	Repo   string     // the repository's main checkout, an absolute path
	Issue  core.Issue // with its comments
	Model  string     // the planning session's model; "": claude's default
	Effort string     // its effort; "": claude's default
	Home   string     // $WAVEGO_HOME: where the plan store and the session's files are

	// What follows is optional; production leaves it empty.
	Base     string        // the branch to plan against; "": the repository's default branch
	Project  string        // the project of Repo in the store; "": the store's name for it
	Claude   string        // the claude command; "": config.Claude()
	Exec     triage.Exec   // how the session is started; nil: triage.Process
	Timeout  time.Duration // 0: DefaultTimeout
	MaxTurns int           // 0: DefaultMaxTurns
	Env      []string      // added to the session's environment, after wavego's own (such as session.Env's PATH)
	Queue    core.Queue    // the machine's queue; nil: opened at Home with the [memory] of config.Load
	Mem      core.MemProbe // measures the session's memory; nil: mem.NewProbe()
}

// ErrNoPlace is what Plan returns, wrapped with the queue's reason, when the machine's queue cannot admit the
// planning session at once (v2.9 SPEC Q2): no session ran, nothing was written, and the caller tries again
// later. Its NoPlace method lets a caller that cannot import this package recognise it.
var ErrNoPlace error = noPlace{}

type noPlace struct{}

func (noPlace) Error() string { return "no free place in the memory queue" }
func (noPlace) NoPlace() bool { return true }

// The lease of a planning session: no service, one at a time per issue.
const leaseClass = core.ClassBare

// sampleEvery is how often the session's memory is measured while it runs.
var sampleEvery = 2 * time.Second

// openQueue opens the machine's queue at home; tests replace it.
var openQueue = func(home string, probe core.MemProbe) (core.Queue, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	return queue.Open(home, cfg.Memory, probe)
}

// Result is what planning a ticket gave. Ready with a PlanName: the plan is stored. Not Ready with Questions:
// the issue needs answers first. Problems not empty: the planning failed (the ticket becomes blocked) and
// nothing was stored. CostUSD is what the session cost.
type Result struct {
	Ready     bool
	Summary   string
	Questions []string
	Files     []string
	Size      string
	PlanName  string
	Problems  []string
	CostUSD   float64
	PeakBytes int64 // the session's measured peak, given back to the queue; 0: not measured
}

// The limits of a planning session when Options give none.
const (
	DefaultTimeout  = 20 * time.Minute
	DefaultMaxTurns = 60
)

// MaxPackages is the most packages a ticket's plan may have (SPEC §3 S2).
const MaxPackages = 6

// Tools are the only tools a planning session has: reading and searching, and writing into its folder.
var Tools = []string{"Read", "Grep", "Glob", "Write", "Edit"}

// The files of a planning session in its work folder, <home>/projects/<project>/ticketplan/issue-<n>/.
const (
	BriefFile  = "brief.md"
	StreamFile = "session.jsonl"
	StderrFile = "session.stderr"
	OutDir     = "out"      // the folder the session writes into
	TreeDir    = "worktree" // the detached worktree it runs in, removed when it ends
	TicketFile = "ticket.json"
)

// PlanName is the stored plan of issue n (SPEC §3 S4).
func PlanName(n int) string { return "issue-" + strconv.Itoa(n) }

// Prefix is the plan prefix of issue n.
func Prefix(n int) string { return "i" + strconv.Itoa(n) }

// Args returns the claude command line of a planning session (docs/CLAUDE_CLI.md, "Command line"): print mode
// with the stream, the work folder added, the tools cut to Tools and only those allowed, edits accepted with
// nobody to answer a prompt (anything that would prompt is denied: a write outside the worktree and the work
// folder), no MCP server, the model and effort, a fresh session id and a name. The prompt is the last argument.
func Args(model, effort, sessionID, name, workDir, prompt string) []string {
	tools := strings.Join(Tools, ",")
	args := []string{"-p", "--output-format", "stream-json", "--verbose",
		"--add-dir", workDir,
		"--tools", tools,
		"--allowedTools", tools,
		"--permission-mode", "acceptEdits", "--permission-prompts", "none",
		session.StrictMCPFlag}
	if model != "" {
		args = append(args, "--model", model)
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}
	return append(args, "--session-id", sessionID, "--name", name, prompt)
}

// Plan runs the planning session of o.Issue and reads what it wrote. A ready plan that passes the checks is
// stored as issue-<n>, prefix i<n>, base the default branch, with the headers "# issue: <n>" ("# jira: <key>
// <url>" for a Jira issue) and "# pr: plan".
// The session first takes a place in the machine's queue, kind ticketplan, without waiting: when the queue
// cannot admit it at once the error wraps ErrNoPlace. The place is given back with the session's measured peak.
// An error means no session ran (a bad option, no place in the queue, the worktree could not be made); a
// session that failed, or wrote something wrong, comes back as Problems.
func Plan(ctx context.Context, o Options) (Result, error) {
	if !filepath.IsAbs(o.Repo) {
		return Result{}, fmt.Errorf("ticketplan: the repository %q is not an absolute path", o.Repo)
	}
	if o.Issue.Number <= 0 {
		return Result{}, errors.New("ticketplan: the issue has no number")
	}
	if o.Home == "" {
		return Result{}, errors.New("ticketplan: no wavego home was given")
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	if o.MaxTurns <= 0 {
		o.MaxTurns = DefaultMaxTurns
	}
	if o.Exec == nil {
		o.Exec = triage.Process
	}
	if o.Claude == "" {
		o.Claude = config.Claude()
	}
	if o.Project == "" {
		st, err := store.OpenWith(o.Home, store.Options{})
		if err != nil {
			return Result{}, fmt.Errorf("ticketplan: open the store: %w", err)
		}
		if o.Project, err = st.ProjectName(o.Repo); err != nil {
			return Result{}, fmt.Errorf("ticketplan: %w", err)
		}
	}
	if o.Base == "" {
		o.Base = defaultBranch(o.Repo)
	}
	start, err := startRef(o.Repo, o.Base)
	if err != nil {
		return Result{}, fmt.Errorf("ticketplan: %w", err)
	}

	if o.Mem == nil {
		o.Mem = mem.NewProbe()
	}
	if o.Queue == nil {
		q, err := openQueue(o.Home, o.Mem)
		if err != nil {
			return Result{}, fmt.Errorf("ticketplan: open the queue: %w", err)
		}
		defer q.Close()
		o.Queue = q
	}
	lease, err := admit(o.Queue, o.Project, o.Issue.Number)
	if err != nil {
		return Result{}, err
	}
	var peak int64
	defer func() { _ = o.Queue.Release(lease, peak) }()

	n := o.Issue.Number
	work := filepath.Join(o.Home, "projects", o.Project, "ticketplan", PlanName(n))
	out, tree := filepath.Join(work, OutDir), filepath.Join(work, TreeDir)
	// What an earlier planning of this issue left is not this one's.
	removeTree(o.Repo, tree)
	if err := os.RemoveAll(work); err != nil {
		return Result{}, fmt.Errorf("ticketplan: clear %s: %w", work, err)
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return Result{}, fmt.Errorf("ticketplan: %w", err)
	}
	if msg, err := git(o.Repo, "worktree", "add", "--detach", tree, start); err != nil {
		return Result{}, fmt.Errorf("ticketplan: make a detached worktree of %s: %s", o.Base, firstLine(msg, err))
	}
	defer removeTree(o.Repo, tree)

	claudeMD, _ := os.ReadFile(filepath.Join(tree, "CLAUDE.md"))
	briefPath := filepath.Join(work, BriefFile)
	text := Brief(BriefInput{Issue: o.Issue, ClaudeMD: string(claudeMD), Base: o.Base, Worktree: tree, Out: out, Turns: o.MaxTurns})
	if err := os.WriteFile(briefPath, []byte(text), 0o644); err != nil {
		return Result{}, fmt.Errorf("ticketplan: write the brief: %w", err)
	}
	prompt := "Read the planning brief at " + briefPath + " and follow it."

	m := &sampler{probe: o.Mem, q: o.Queue, lease: lease}
	cost, why := run(ctx, o, work, tree, prompt, m)
	peak = m.peak()
	if why != "" {
		return Result{Problems: []string{"the planning session did not finish: " + why}, CostUSD: cost, PeakBytes: peak}, nil
	}
	r := CollectIssue(o.Home, o.Project, out, o.Issue, o.Base)
	r.CostUSD, r.PeakBytes = cost, peak
	return r, nil
}

// admit asks the queue once for the planning session's place, kind ticketplan, and returns its lease. The
// poll never waits for a place (v2.9 SPEC Q2): when it is not admitted at once, the request is taken back and
// the error wraps ErrNoPlace with the queue's reason.
func admit(q core.Queue, project string, n int) (string, error) {
	pkg := core.TicketPlanPkg(n)
	est := q.Estimate(project, core.KindTicketPlan, leaseClass, 0)
	lease, err := q.Enqueue(core.LeaseRequest{RunID: string(pkg), Project: project, Pkg: pkg,
		Kind: core.KindTicketPlan, Estimate: est, RunMax: 1, Class: leaseClass})
	if err != nil {
		return "", fmt.Errorf("ticketplan: the queue refused the planning session: %w", err)
	}
	ok, reason, err := q.TryAdmit(lease)
	switch {
	case err != nil:
		_ = q.Release(lease, 0)
		return "", fmt.Errorf("ticketplan: the queue failed: %w", err)
	case !ok:
		_ = q.Release(lease, 0)
		if reason == "" {
			return "", ErrNoPlace
		}
		return "", fmt.Errorf("%w: %s", ErrNoPlace, reason)
	}
	return lease, nil
}

// sampler measures the planning session's memory and keeps the peak. The session is a child of this process,
// which Exec does not name, so it measures this process with every descendant and takes away what this
// process alone held before the session started.
type sampler struct {
	probe core.MemProbe
	q     core.Queue
	lease string

	mu         sync.Mutex
	base, most int64
	last       time.Time
}

// start measures what is there before the session.
func (m *sampler) start() {
	b, _ := m.probe.Tree(os.Getpid())
	m.mu.Lock()
	m.base = b
	m.mu.Unlock()
}

// sample measures the session now; unless force, at most once every sampleEvery.
func (m *sampler) sample(force bool) {
	m.mu.Lock()
	if !force && !m.last.IsZero() && time.Since(m.last) < sampleEvery {
		m.mu.Unlock()
		return
	}
	m.last = time.Now()
	base := m.base
	m.mu.Unlock()
	t, err := m.probe.Tree(os.Getpid())
	if err != nil {
		return
	}
	cur := max(t-base, 0)
	m.mu.Lock()
	m.most = max(m.most, cur)
	m.mu.Unlock()
	_ = m.q.Used(m.lease, cur)
}

func (m *sampler) peak() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.most
}

// errTurns ends a session that went past its turn limit.
var errTurns = errors.New("turn limit")

// run starts the session in tree and reads its stream; why says why it did not finish, "" when it did.
func run(ctx context.Context, o Options, work, tree, prompt string, m *sampler) (cost float64, why string) {
	argv := append([]string{o.Claude}, Args(o.Model, o.Effort, newUUID(), "wavego-plan-"+PlanName(o.Issue.Number), work, prompt)...)
	own, err := session.ConfigEnv(work)
	if err != nil {
		return 0, "it could not start: " + err.Error()
	}
	env := []string{"CLAUDE_CODE_DISABLE_TERMINAL_TITLE=1", "WAVEGO_HOME=" + o.Home}
	if cfg, err := config.Load(); err == nil {
		env = session.CacheEnv(env, cfg.Run)
	}
	env = append(append(env, o.Env...), own) // last, so that nothing else names the config file

	stream, _ := os.OpenFile(filepath.Join(work, StreamFile), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if stream != nil {
		defer stream.Close()
	}
	tctx, cancel := context.WithTimeoutCause(ctx, o.Timeout, context.DeadlineExceeded)
	defer cancel()
	sctx, stop := context.WithCancelCause(tctx)
	defer stop(nil)

	m.start()
	ticks := time.NewTicker(sampleEvery)
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			case <-ticks.C:
				m.sample(true)
			}
		}
	}()
	var p reader
	exit, stderr, err := o.Exec(sctx, tree, argv, env, func(line []byte) {
		m.sample(false)
		if stream != nil {
			_, _ = stream.Write(append(bytes.TrimRight(line, "\r\n"), '\n'))
		}
		if p.line(line) > o.MaxTurns {
			stop(errTurns)
		}
	})
	ticks.Stop()
	close(done)
	wg.Wait()
	if stderr != "" {
		_ = os.WriteFile(filepath.Join(work, StderrFile), []byte(stderr), 0o644)
	}
	switch {
	case errors.Is(context.Cause(sctx), errTurns):
		return p.cost, fmt.Sprintf("it reached its limit of %d turns", o.MaxTurns)
	case errors.Is(tctx.Err(), context.DeadlineExceeded):
		return p.cost, "it ran past its time limit of " + o.Timeout.String()
	case ctx.Err() != nil:
		return p.cost, "it was stopped"
	case err != nil:
		return p.cost, "it could not start: " + err.Error()
	case p.isError:
		return p.cost, "it ended on an error: " + clip(p.result, 200)
	case exit != 0:
		why := fmt.Sprintf("it exited with status %d", exit)
		if s := firstLine(stderr, nil); s != "" {
			why += ": " + clip(s, 200)
		}
		return p.cost, why
	}
	return p.cost, ""
}

// reader reads a planning session's stream: its main-thread turns, its final text and its cost.
type reader struct {
	turns   map[string]bool
	n       int
	result  string
	isError bool
	cost    float64
}

// line reads one line and returns the turns seen so far: one per message of the main thread.
func (r *reader) line(b []byte) int {
	var l struct {
		Type            string  `json:"type"`
		ParentToolUseID *string `json:"parent_tool_use_id"`
		Message         *struct {
			ID string `json:"id"`
		} `json:"message"`
		Result       string  `json:"result"`
		IsError      bool    `json:"is_error"`
		TotalCostUSD float64 `json:"total_cost_usd"`
	}
	if json.Unmarshal(bytes.TrimSpace(b), &l) != nil {
		return r.n
	}
	switch l.Type {
	case "assistant":
		if l.ParentToolUseID != nil && *l.ParentToolUseID != "" {
			return r.n
		}
		id := ""
		if l.Message != nil {
			id = l.Message.ID
		}
		if r.turns == nil {
			r.turns = map[string]bool{}
		}
		if id == "" || !r.turns[id] {
			r.turns[id] = true
			r.n++
		}
	case "result":
		r.result, r.isError, r.cost = l.Result, l.IsError, l.TotalCostUSD
	}
	return r.n
}

// git runs git in dir and returns its combined output.
func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	b, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(b)), err
}

// defaultBranch is the repository's default branch: the one origin/HEAD names, else the branch of the main
// checkout, else main.
func defaultBranch(repo string) string {
	if s, err := git(repo, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if b := strings.TrimPrefix(s, "origin/"); b != "" && b != s {
			return b
		}
	}
	if s, err := git(repo, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil && s != "" {
		return s
	}
	return "main"
}

// startRef is what the worktree starts from: the local branch base, else origin's.
func startRef(repo, base string) (string, error) {
	for _, ref := range []string{"refs/heads/" + base, "refs/remotes/origin/" + base} {
		if _, err := git(repo, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err == nil {
			return ref, nil
		}
	}
	return "", fmt.Errorf("the repository has no branch %s to plan against", base)
}

// removeTree removes the session's worktree, whatever it holds, and forgets it.
func removeTree(repo, tree string) {
	if _, err := os.Stat(tree); err == nil {
		_, _ = git(repo, "worktree", "remove", "--force", tree)
		_ = os.RemoveAll(tree)
	}
	_, _ = git(repo, "worktree", "prune")
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// firstLine is the first line of msg, else of err.
func firstLine(msg string, err error) string {
	s := strings.TrimSpace(msg)
	if s == "" && err != nil {
		s = err.Error()
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

// clip joins the words of s and cuts it to n characters.
func clip(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		s = string(r[:n-1]) + "…"
	}
	return s
}
