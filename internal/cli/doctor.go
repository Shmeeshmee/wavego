package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/buildinfo"
	"github.com/Shmeeshmee/wavego/internal/check"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/deploy"
	bg "github.com/Shmeeshmee/wavego/internal/detach"
	"github.com/Shmeeshmee/wavego/internal/dockerx"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/jira"
	"github.com/Shmeeshmee/wavego/internal/land"
	"github.com/Shmeeshmee/wavego/internal/mem"
	"github.com/Shmeeshmee/wavego/internal/models"
	"github.com/Shmeeshmee/wavego/internal/notify"
	"github.com/Shmeeshmee/wavego/internal/plan"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/purge"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/sched"
	"github.com/Shmeeshmee/wavego/internal/session"
	sharedsvc "github.com/Shmeeshmee/wavego/internal/shared"
	"github.com/Shmeeshmee/wavego/internal/shot"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/testrun"
	"github.com/Shmeeshmee/wavego/internal/triage"
	"github.com/Shmeeshmee/wavego/internal/web"
)

// The levels of a doctor line.
const (
	levelOK      = "ok"
	levelWarning = "warning"
	levelFailed  = "failed"
)

// doctorLine is one item doctor checked: its level, its name and what was found or what to do.
type doctorLine struct {
	Level, Item, Text string
}

// doctorEnv is what doctor looks at; tests replace every part.
type doctorEnv struct {
	// Build is the build of wavego doctor runs as; its line comes first, so a pasted doctor output says
	// which build it is about.
	Build    buildinfo.Info
	Cfg      config.Config
	CfgPath  string
	CfgErr   error
	Dir      string                              // the working directory: the repository to check
	Run      core.Runner                         // runs git, claude and gh
	LookPath func(string) (string, error)        // finds a command on PATH
	Probe    core.MemProbe                       // memory and systemd scopes
	Docker   func() bool                         // whether Docker answers
	Alive    func(pid int, at time.Time) bool    // whether a run's supervisor lives
	OpenRepo func(dir string) (core.Repo, error) // opens the repository at dir
	// Scopes works out, in this process and environment, whether a session can run in a memory-capped
	// scope, and why not; nil: Probe.ScopesAvailable, without a reason.
	Scopes  func() (bool, string)
	Systemd func() int // the version of the user's systemd manager, 0 when it cannot be read; nil: not looked at
	// Estimates returns the queue's learned estimates per project and kind; nil: none are shown.
	Estimates func() ([]core.EstimateRow, error)
	// Bus tells whether a session bus can be reached for a desktop notification; nil: it cannot.
	Bus func() bool
	// Cores is the number of cores of the machine; 0: runtime.NumCPU.
	Cores int
	// OwnPath is the PATH doctor itself runs with; SessionBase is the PATH every session is sure to have
	// before run.path goes in front of it; "": systemPath.
	OwnPath, SessionBase string
	// Repair puts back what an interrupted put left in the plan store (planstore.Repair); nil: nothing is
	// repaired and the store line says nothing of it.
	Repair func() (restored, removed []string, err error)
	// Timer reads the state of the tickets timer (readTimerState); asked only when tickets.repos is set; nil:
	// the line says nothing of the timer.
	Timer func() timerState
	// Detach says why a detached run cannot start in a systemd user service of its own (detach.Usable), ""
	// when it can; nil: no detach line.
	Detach func() string
	// JiraCheck asks Jira for the token's account and, with Project set, that project (jira.Check); asked only
	// when tickets.jira_projects is set; nil: jira.Check. Getenv reads WAVEGO_JIRA_TOKEN; nil: os.Getenv.
	JiraCheck func(ctx context.Context, c jira.Config) (jira.CheckResult, error)
	Getenv    func(string) string
	// DeployActions returns the GitHub Actions calls for a repository of deploy.targets (v2.18 D1); nil, or a
	// nil answer: they cannot be made, and each deploy line fails.
	DeployActions func(repo string) deploy.Actions
	// RemoteState reads what a running `wavego serve --remote` keeps (readRemoteState); nil: it is off.
	RemoteState func() (remoteState, bool)
	// RemoteCert reads the remote listener's certificate (web.ReadCert); nil, or an error: there is none.
	RemoteCert func() (fingerprint string, notAfter time.Time, err error)
	// Devices lists the paired phones; nil: none are known.
	Devices func() ([]web.Device, error)
}

// systemPath is the PATH a session is sure to have wherever its run was started from: the default PATH of
// systemd's user services, which is all a run started by a desktop application or a service may get. A folder
// outside it reaches sessions only through run.path.
const systemPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// newDoctorEnv returns the environment of the machine doctor runs on.
var newDoctorEnv = func() doctorEnv {
	cfg, err := config.Load()
	if err != nil {
		cfg = config.Default()
	}
	dir, _ := os.Getwd()
	return doctorEnv{
		Build: buildInfo(),
		Cfg:   cfg, CfgPath: config.Path(), CfgErr: err, Dir: dir, OwnPath: os.Getenv("PATH"),
		Run: core.ExecRunner{}, LookPath: exec.LookPath, Probe: mem.NewProbe(),
		Docker:    func() bool { return dockerx.New().Available() },
		Alive:     sched.Alive,
		OpenRepo:  gitx.Open,
		Scopes:    session.ScopeCheck,
		Systemd:   session.SystemdVersion,
		Repair:    func() ([]string, []string, error) { return openRepairer(cfg.Home).Repair() },
		Timer:     readTimerState,
		Detach:    func() string { return bg.Usable(bg.Options{}) },
		JiraCheck: jira.Check,
		DeployActions: func(repo string) deploy.Actions {
			return deployActions(newForge(repo))
		},
		RemoteState: func() (remoteState, bool) { return readRemoteState(cfg.Home) },
		RemoteCert: func() (string, time.Time, error) {
			dir, err := remoteDir()
			if err != nil {
				return "", time.Time{}, err
			}
			return web.ReadCert(dir)
		},
		Devices: func() ([]web.Device, error) {
			if openPairing == nil {
				return nil, nil
			}
			p, err := pairing(cfg.Home)
			if err != nil {
				return nil, err
			}
			return p.Devices()
		},
		Estimates: func() ([]core.EstimateRow, error) {
			q, err := queue.Open(cfg.Home, cfg.Memory, mem.NewProbe())
			if err != nil {
				return nil, err
			}
			defer q.Close()
			return q.Estimates()
		},
		Bus: func() bool {
			for _, kv := range mem.SessionEnv(os.Environ()) {
				if v, ok := strings.CutPrefix(kv, "DBUS_SESSION_BUS_ADDRESS="); ok && v != "" {
					return true
				}
			}
			return false
		},
	}
}

func newDoctorCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Check that this machine and repository are ready",
		Long: "Say which build of wavego this is (the version line, first), then check git, the claude command and its flags, gh and Copilot, Docker, systemd scopes (whether a\n" +
			"run started from here caps its sessions), memory and the learned estimates, notifications, the page,\n" +
			"the tickets (tickets.repos, the hourly timer, the trusted logins),\n" +
			"the limits of `wavego check` (slots, niceness, cores), the store,\n" +
			"the preconditions of a run in the current repository, whether its sessions find the tools it needs (with\n" +
			"the `wavego path add` command when not), what `wavego land` would use there and what it would run\n" +
			"on this machine when CI cannot start (land.keep_going_billing, .wavego/checks or `make check`), the problems of\n" +
			"its .wavego/TESTS.md and its .wavego/services.conf when it has them. One line\n" +
			"per item: ok, warning or failed, with what to do. Exits 1 only when an item failed.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			lines := doctor(newDoctorEnv())
			printDoctor(cmd.OutOrStdout(), lines)
			for _, l := range lines {
				if l.Level == levelFailed {
					return &core.ExitError{Code: core.ExitStopped}
				}
			}
			return nil
		},
	}
	return cmd
}

// printDoctor writes one line per item.
func printDoctor(w io.Writer, lines []doctorLine) {
	for _, l := range lines {
		fmt.Fprintf(w, "%-7s  %-9s  %s\n", l.Level, l.Item, l.Text)
	}
}

// doctorCall bounds one external command doctor runs.
const doctorCall = 30 * time.Second

func (e doctorEnv) run(dir, name string, args ...string) (stdout, stderr string, exit int, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), doctorCall)
	defer cancel()
	return e.Run.Run(ctx, dir, name, args...)
}

// doctor checks everything and returns one line per item, in a fixed order.
func doctor(e doctorEnv) []doctorLine {
	var out []doctorLine
	add := func(level, item, format string, args ...any) {
		out = append(out, doctorLine{level, item, fmt.Sprintf(format, args...)})
	}
	add(levelOK, "version", "%s", e.Build.Line())
	if e.CfgErr != nil {
		add(levelFailed, "config", "%v; fix %s (keys in README.md), until then the defaults apply", e.CfgErr, e.CfgPath)
	} else if _, err := os.Stat(e.CfgPath); err == nil {
		add(levelOK, "config", "%s", e.CfgPath)
	} else {
		add(levelOK, "config", "no %s; the defaults apply", e.CfgPath)
	}
	doctorModel(e, add)
	doctorTimeouts(e, add)
	doctorGit(e, add)
	doctorClaude(e, add)
	doctorGH(e, add)
	if e.Docker() {
		add(levelOK, "docker", "docker answers; compose projects of worktrees are stopped and removed")
		doctorCompose(e, add)
	} else {
		add(levelWarning, "docker", "docker is not available; compose projects of worktrees are left alone (install or start Docker if the repositories use it)")
	}
	doctorMemory(e, add)
	doctorNotify(e, add)
	doctorTriage(e, add)
	doctorPage(e, add)
	doctorPictures(e, add)
	doctorRemote(e, add)
	doctorTickets(e, add)
	doctorJira(e, add)
	doctorDeploy(e, add)
	doctorDetach(e, add)
	doctorChecks(e, add)
	doctorCheckMemory(e, add)
	doctorStore(e, add)
	doctorPurge(e, add)
	doctorRepo(e, add)
	return out
}

type addFn func(level, item, format string, args ...any)

// doctorModel says where a session's model and effort come from, and says so plainly when the config sets
// none: wavego has no built-in model or effort, and passes neither when nothing sets them. Then one line per
// project of models.by_repo, and a warning for every setting that pins a model version (v2.30 SPEC S1, S2).
func doctorModel(e doctorEnv, add addFn) {
	r := e.Cfg.Run
	switch {
	case r.Model != "" && r.Effort != "":
		add(levelOK, "model", "run.model = %s, run.effort = %s in the config; a plan's header or a package's column overrides them", r.Model, r.Effort)
	case r.Model != "":
		add(levelOK, "model", "run.model = %s in the config, no run.effort: without one in the plan the claude command chooses the effort", r.Model)
	case r.Effort != "":
		add(levelOK, "model", "run.effort = %s in the config, no run.model: without one in the plan the claude command chooses the model", r.Effort)
	default:
		add(levelOK, "model", "no run.model or run.effort in the config: where a plan sets none either, wavego passes none and the claude command uses its own default")
	}
	warn := func(where, name string) {
		if w := models.Warning(where, name); w != "" {
			add(levelWarning, "model", "%s", w)
		}
	}
	warn("run.model", r.Model)
	warn("tickets.plan_model", e.Cfg.Tickets.PlanModel)
	byRepo := e.Cfg.Models.ByRepo
	repos := make([]string, 0, len(byRepo))
	for repo := range byRepo {
		repos = append(repos, repo)
	}
	sort.Strings(repos)
	for _, repo := range repos {
		var uses []string
		for _, use := range config.Uses {
			m, ok := byRepo[repo][use]
			if !ok {
				continue
			}
			s := string(use)
			if m.Model != "" {
				s += " " + m.Model
			}
			if m.Effort != "" {
				s += " at effort " + m.Effort
			}
			uses = append(uses, s)
		}
		add(levelOK, "models", "%s: %s (models.by_repo); before the machine's settings, after what a plan names", repo, strings.Join(uses, ", "))
		for _, use := range config.Uses {
			warn(fmt.Sprintf("models.by_repo %s:%s", repo, use), byRepo[repo][use].Model)
		}
	}
}

// doctorTimeouts says when a session is stopped (run.stall_timeout, run.timeout; v2.5 SPEC §2): after the
// stall time with no progress of any kind, and at the ceiling.
func doctorTimeouts(e doctorEnv, add addFn) {
	r, def := e.Cfg.Run, config.Default().Run
	stall, ceiling := r.StallTimeout, r.Timeout
	if stall <= 0 {
		stall = def.StallTimeout
	}
	if ceiling <= 0 {
		ceiling = def.Timeout
	}
	add(levelOK, "timeouts", "a session is stopped as stalled after %s with no output, no CPU and no file change (run.stall_timeout), "+
		"and at its ceiling of %s (run.timeout), with a warning at 80%%; its changes are saved in a checkpoint "+
		"that `wavego resume` continues; changeable on the Settings page", config.FormatDuration(stall), config.FormatDuration(ceiling))
}

// unsetModel lists the packages of p for which no model is set anywhere: not in the row, not in the plan's
// header, not in the config for the repository whose main checkout is repo.
func unsetModel(p *core.Plan, cfg config.Config, repo string) []string {
	c := cfg.ChoiceFor(repo, config.UsePackage)
	var out []string
	for _, pk := range p.Packages {
		if p.Resolve(pk.ID, core.Settings{Model: c.Model, Effort: c.Effort}).Model == "" {
			out = append(out, string(pk.ID))
		}
	}
	return out
}

func doctorGit(e doctorEnv, add addFn) {
	if _, err := e.LookPath("git"); err != nil {
		add(levelFailed, "git", "git is not on PATH; install git")
		return
	}
	out, errOut, exit, err := e.run("", "git", "--version")
	if err != nil || exit != 0 {
		add(levelFailed, "git", "git --version failed: %s; check the git installation", firstLine(errOut, err))
		return
	}
	add(levelOK, "git", "%s", strings.TrimSpace(out))
}

// claudeFlags are the flags wavego passes to claude (session.Args), as CLAUDE_CLI.md documents them.
func claudeFlags() []string {
	fresh, _ := session.Args(session.Installed, core.SessionSpec{Name: "n", Prompt: "p", SessionID: "s",
		AddDirs: []string{"/d"}, Settings: core.Settings{Model: "m", Effort: "low"}})
	resume, _ := session.Args(session.Installed, core.SessionSpec{Prompt: "p", ResumeID: "r"})
	seen := map[string]bool{}
	var flags []string
	for _, a := range append(fresh, resume...) {
		if strings.HasPrefix(a, "-") && !seen[a] {
			seen[a] = true
			flags = append(flags, a)
		}
	}
	sort.Strings(flags)
	return flags
}

func doctorClaude(e doctorEnv, add addFn) {
	name := e.Cfg.Claude
	if name == "" {
		name = "claude"
	}
	if _, err := e.LookPath(name); err != nil {
		add(levelFailed, "claude", "%s is not found; install Claude Code, or set WAVE_CLAUDE to the command", name)
		add(levelFailed, "flags", "cannot check the flags of %s; install it first", name)
		return
	}
	out, errOut, exit, err := e.run("", name, "--version")
	if err != nil || exit != 0 {
		add(levelFailed, "claude", "%s --version failed: %s; check the installation", name, firstLine(errOut, err))
	} else if need, old := models.TooOld(out); old {
		add(levelWarning, "claude", "%s %s is too old for the newest models: %s need %s; update Claude Code",
			name, strings.TrimSpace(out), need.Models, need.ClaudeCode)
	} else {
		add(levelOK, "claude", "%s %s", name, strings.TrimSpace(out))
	}
	help, errOut, exit, err := e.run("", name, "--help")
	if err != nil || exit != 0 {
		add(levelFailed, "flags", "%s --help failed: %s; check the installation", name, firstLine(errOut, err))
		return
	}
	var missing []string
	flags := claudeFlags()
	for _, f := range flags {
		if !strings.Contains(help, f) {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		add(levelFailed, "flags", "%s --help lacks %s, which wavego passes (docs/CLAUDE_CLI.md); update Claude Code, or update docs/CLAUDE_CLI.md and internal/session",
			name, strings.Join(missing, " "))
		return
	}
	add(levelOK, "flags", "all %d flags wavego passes are in %s --help", len(flags), name)
}

func doctorGH(e doctorEnv, add addFn) {
	if _, err := e.LookPath("gh"); err != nil {
		add(levelWarning, "gh", "gh is not on PATH; runs cannot open pull requests (use --pr none, or install gh)")
		add(levelWarning, "copilot", "Copilot cannot be requested without gh")
		return
	}
	if _, errOut, exit, err := e.run("", "gh", "auth", "status"); err != nil || exit != 0 {
		add(levelWarning, "gh", "gh is not logged in: %s; run `gh auth login`", firstLine(errOut, err))
	} else {
		add(levelOK, "gh", "gh is logged in")
	}
	help, errOut, exit, err := e.run("", "gh", "pr", "edit", "--help")
	switch {
	case err != nil || exit != 0:
		add(levelWarning, "copilot", "gh pr edit --help failed: %s; update gh", firstLine(errOut, err))
	case !strings.Contains(help, "--add-reviewer"):
		add(levelWarning, "copilot", "gh pr edit has no --add-reviewer; update gh so Copilot can be requested")
	default:
		add(levelOK, "copilot", "Copilot can be requested (gh pr edit --add-reviewer @copilot)")
	}
}

func doctorMemory(e doctorEnv, add addFn) {
	m := e.Cfg.Memory
	doctorScopes(e, add)
	total, terr := e.Probe.Total()
	avail, aerr := e.Probe.Available()
	if terr != nil || aerr != nil {
		add(levelFailed, "memory", "cannot read the machine's memory: %v; wavego needs /proc/meminfo", firstErr(terr, aerr))
		return
	}
	need := m.Reserve + m.DefaultEstimate
	fits := func(n int64) int64 {
		if m.DefaultEstimate <= 0 || n <= m.Reserve {
			return 0
		}
		return (n - m.Reserve) / m.DefaultEstimate
	}
	sizes := fmt.Sprintf("total %s, available %s; reserve %s, floor %s, estimate %s per session", config.FormatSize(total),
		config.FormatSize(avail), config.FormatSize(m.Reserve), config.FormatSize(m.Floor), config.FormatSize(m.DefaultEstimate))
	learned := learnedText(e)
	switch {
	case total < need:
		add(levelFailed, "memory", "%s: no session can ever start; lower memory.reserve or memory.default_estimate in the config; %s", sizes, learned)
	case avail < need:
		add(levelWarning, "memory", "%s: a session waits until memory is free; close programs or lower memory.reserve; %s", sizes, learned)
	default:
		n := fits(avail)
		if limit := int64(m.MaxSessions); limit > 0 && n > limit {
			n = limit
		}
		add(levelOK, "memory", "%s: %d session(s) fit now; %s", sizes, n, learned)
	}
}

// doctorCompose says whether Docker Compose has the flags `wavego check --services` starts services with, and how
// many stacks of the learned size fit now beside the sessions of a run (v2.34 SPEC C4).
func doctorCompose(e doctorEnv, add addFn) {
	help, errOut, exit, err := e.run("", "docker", "compose", "up", "--help")
	if err != nil || exit != 0 {
		add(levelWarning, "compose", "docker compose up --help failed: %s; `wavego check --services` cannot start services; install the Docker Compose plugin", firstLine(errOut, err))
		return
	}
	flags := strings.Fields(help)
	if !slices.Contains(flags, "--wait") || !slices.Contains(flags, "--wait-timeout") {
		add(levelWarning, "compose", "this docker compose has no --wait and --wait-timeout; `wavego check --services` cannot start services; update the Docker Compose plugin")
		return
	}
	const has = "docker compose has --wait"
	c, m := e.Cfg.Containers, e.Cfg.Memory
	if c.Mode == "session" {
		add(levelOK, "compose", "%s; containers.mode = session: a session holds its containers from its start to its end", has)
		return
	}
	avail, err := e.Probe.Available()
	if err != nil {
		add(levelOK, "compose", "%s; how many stacks fit is unknown: %v", has, err)
		return
	}
	// The largest learned sizes of all projects: what fits then fits for each of them.
	var stack, session int64
	if e.Estimates != nil {
		if rows, err := e.Estimates(); err == nil {
			for _, r := range rows {
				switch {
				case r.Source != core.EstimateLearned:
				case r.Kind == core.KindContainers:
					stack = max(stack, r.Estimate)
				case r.Kind == core.KindPackage && r.Class == core.ClassBare:
					session = max(session, r.Estimate)
				}
			}
		}
	}
	size := "the largest learned size"
	if stack == 0 {
		stack, size = queue.ServicesEstimate, "the default, nothing learned yet"
	}
	if session == 0 {
		if session = m.BareEstimate; session <= 0 {
			session = queue.BareEstimate
		}
	}
	sessions := int64(e.Cfg.Run.Max)
	if limit := int64(m.MaxSessions); limit > 0 && (sessions <= 0 || sessions > limit) {
		sessions = limit
	}
	n, most := max(avail-m.Reserve-sessions*session, 0)/stack, ""
	if c.Max > 0 {
		n, most = min(n, int64(c.Max)), fmt.Sprintf(", %d at most (containers.max)", c.Max)
	}
	level, then := levelOK, ""
	if n == 0 {
		level, then = levelWarning, ": a check that needs containers waits until sessions end; lower run.max or memory.reserve"
	}
	add(level, "compose", "%s; %s of %s (%s) fit now beside %d session(s) of %s%s%s", has, stackCount(int(n)),
		config.FormatSize(stack), size, sessions, config.FormatSize(session), most, then)
}

// maxLearned is the most learned estimates the memory line shows.
const maxLearned = 6

// learnedText says what the queue learned: the estimate per project and kind and how many sessions it comes
// from, or that nothing is learned yet (v1.3 SPEC §3, G5).
func learnedText(e doctorEnv) string {
	if e.Estimates == nil {
		return "learned estimates unknown"
	}
	rows, err := e.Estimates()
	if err != nil {
		return fmt.Sprintf("cannot read the learned estimates: %v", err)
	}
	var parts []string
	for _, r := range rows {
		if r.Source != core.EstimateLearned {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s %s %s (%s)", r.Project, r.Kind, config.FormatSize(r.Estimate), estimateSource(r)))
	}
	if len(parts) == 0 {
		return "nothing learned yet: every project starts at the default estimate (`wavego queue` shows the estimates)"
	}
	if len(parts) > maxLearned {
		parts = append(parts[:maxLearned], fmt.Sprintf("%d more in `wavego queue`", len(parts)-maxLearned))
	}
	return "learned: " + strings.Join(parts, ", ")
}

// doctorScopes says whether a run started from this environment caps its sessions (v1.3 SPEC §3, G2): the
// check runs here, with the environment this process has, as a supervisor started from here would run it.
func doctorScopes(e doctorEnv, add addFn) {
	m := e.Cfg.Memory
	if !m.Cap {
		add(levelOK, "scopes", "memory.cap = false: a run started from here runs its sessions without a hard memory cap; their memory is measured from the process tree")
		return
	}
	ok, why := false, ""
	if e.Scopes != nil {
		ok, why = e.Scopes()
	} else {
		ok = e.Probe.ScopesAvailable()
	}
	if ok {
		add(levelOK, "scopes", "a run started from here caps each session in a systemd user scope with the memory controller")
		doctorCapKills(e, add)
		return
	}
	if why == "" {
		why = "no systemd user scopes with the memory controller (cgroup v2, delegated memory)"
	}
	if m.RequireCap {
		add(levelFailed, "scopes", "a run started from here refuses to start (memory.require_cap = true): %s; enable delegation, or set memory.require_cap = false", why)
		return
	}
	add(levelWarning, "scopes", "a run started from here runs its sessions uncapped: %s; their memory is measured from the process tree and the run warns; "+
		"enable delegation, set memory.cap = false, or use --require-cap to refuse such a run", why)
}

// doctorCapKills says what a kill at a session's memory cap ends: the process, or on an older systemd the session.
func doctorCapKills(e doctorEnv, add addFn) {
	if e.Systemd == nil {
		return
	}
	switch v := e.Systemd(); {
	case v >= session.SurviveSystemd:
		add(levelOK, "cap kills", "a process that reaches a session's memory cap dies alone and the session goes on (systemd %d); the session is stopped at command number %d that does this", v, session.MaxCapCommands)
	case v == 0:
		add(levelWarning, "cap kills", "the version of the user's systemd manager cannot be read: a process that reaches a session's memory cap ends the whole session")
	default:
		add(levelWarning, "cap kills", "systemd %d: a process that reaches a session's memory cap ends the whole session; from systemd %d on it dies alone", v, session.SurviveSystemd)
	}
}

// doctorNotify says which notifications a run sends when it ends or needs a person (v1.3 SPEC §5, G7).
func doctorNotify(e doctorEnv, add addFn) {
	n := e.Cfg.Notify
	level := levelOK
	var parts []string
	if n.Desktop {
		_, err := e.LookPath("notify-send")
		switch {
		case err != nil:
			level = levelWarning
			parts = append(parts, "notify.desktop = true but notify-send is not installed: no desktop notification (install it, or set notify.desktop = false)")
		case e.Bus == nil || !e.Bus():
			level = levelWarning
			parts = append(parts, "notify.desktop = true but no session bus can be reached from here: no desktop notification")
		default:
			parts = append(parts, "a desktop notification with notify-send")
		}
	} else {
		parts = append(parts, "notify.desktop = false: no desktop notification")
	}
	if c := strings.TrimSpace(n.Command); c != "" {
		parts = append(parts, fmt.Sprintf("notify.command `%s` runs through the shell with WAVEGO_RUN_ID, WAVEGO_STATUS, WAVEGO_PROJECT, "+
			"WAVEGO_REASON, WAVEGO_COST and WAVEGO_REPORT set, for at most %s", c, notify.Limit))
	} else {
		parts = append(parts, "no notify.command")
	}
	add(level, "notify", "%s; sent when a run ends, is cancelled, or is paused by memory pressure or a rate limit", strings.Join(parts, "; "))
}

// doctorTriage says whether a run that ends badly gets a triage session, and with what limits (triage.mode,
// triage.timeout, triage.max_turns; v2.0 SPEC §4).
func doctorTriage(e doctorEnv, add addFn) {
	tc := e.Cfg.Triage
	if tc.Mode == "off" {
		add(levelOK, "triage", "triage.mode = \"off\": a run that ends stopped, failed or interrupted gets no diagnosis; "+
			"set triage.mode = \"on\" to have one")
		return
	}
	timeout, turns := tc.Timeout, tc.MaxTurns
	if timeout <= 0 {
		timeout = triage.DefaultTimeout
	}
	if turns <= 0 {
		turns = triage.DefaultMaxTurns
	}
	add(levelOK, "triage", "triage.mode = \"on\": a run that ends stopped, failed or interrupted, unless you or its budget stopped it, "+
		"gets one read-only session in the main checkout that writes triage.md in the run folder; at most %s (triage.timeout) "+
		"and %d turn(s) (triage.max_turns); triage.mode = \"off\" turns it off", durationText(timeout), turns)
}

// durationText writes a duration the way the config takes it: 10m rather than 10m0s.
func durationText(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// doctorPage says where `wavego serve` answers and how often the page refreshes (serve.addr,
// serve.refresh_live, serve.refresh_idle); an address that is not loopback is a warning, as serve refuses it.
func doctorPage(e doctorEnv, add addFn) {
	sv := e.Cfg.Serve
	live, idle := sv.RefreshLive, sv.RefreshIdle
	if live <= 0 {
		live = time.Duration(web.FastPollMS) * time.Millisecond
	}
	if idle <= 0 {
		idle = time.Duration(web.SlowPollMS) * time.Millisecond
	}
	if err := web.CheckAddr(sv.Addr); err != nil {
		add(levelWarning, "page", "serve.addr %q: %v; `wavego serve --addr 127.0.0.1:7878` still works", sv.Addr, err)
		return
	}
	add(levelOK, "page", "`wavego serve` answers at http://%s/; the page refreshes every %s while something runs and every %s otherwise "+
		"(serve.refresh_live, serve.refresh_idle; changeable on its Settings page)", sv.Addr, live, idle)
}

// doctorPictures says whether a browser is there for the pictures of the chat tool wave_look (v2.28 SPEC S7).
func doctorPictures(e doctorEnv, add addFn) {
	p, err := shot.Find(e.LookPath)
	if err != nil {
		add(levelWarning, "pictures", "%v; install one for the chat tool wave_look, everything else works without", err)
		return
	}
	add(levelOK, "pictures", "%s draws the pictures of the chat tool wave_look", p)
}

// certWarn is how near its end the remote listener's certificate makes the remote line a warning.
const certWarn = 30 * 24 * time.Hour

// doctorRemote says whether the page's remote listener for paired phones is on (v2.19 P1): its address, the
// certificate's fingerprint and expiry and the paired devices.
func doctorRemote(e doctorEnv, add addFn) {
	var parts []string
	level := levelOK
	st, on := remoteState{}, false
	if e.RemoteState != nil {
		st, on = e.RemoteState()
	}
	if on {
		parts = append(parts, fmt.Sprintf("the page's remote listener is on at %s; phones open https://%s/", st.Addr, st.Public))
	} else {
		parts = append(parts, "the page's remote listener is off (`wavego serve --remote 0.0.0.0:7443` serves the page to paired phones)")
	}
	fp, notAfter := st.Fingerprint, st.NotAfter
	if !on && e.RemoteCert != nil {
		if f, na, err := e.RemoteCert(); err == nil {
			fp, notAfter = f, na
		}
	}
	if fp != "" {
		parts = append(parts, fmt.Sprintf("certificate SHA-256 %s, expires %s", fp, notAfter.Local().Format("2006-01-02")))
		if time.Until(notAfter) < certWarn {
			level = levelWarning
			parts = append(parts, "it is made again at the next `wavego serve --remote` once it is within a day of its end; phones then warn again")
		}
	}
	if e.Devices != nil {
		if ds, err := e.Devices(); err != nil {
			level = levelWarning
			parts = append(parts, fmt.Sprintf("the paired devices cannot be read: %v", err))
		} else if len(ds) == 0 {
			parts = append(parts, "no phone is paired")
		} else {
			names := make([]string, 0, len(ds))
			for _, d := range ds {
				names = append(names, d.Name)
			}
			sort.Strings(names)
			parts = append(parts, fmt.Sprintf("%d paired device(s): %s (`wavego pair --remove <name>` ends one)", len(ds), strings.Join(names, ", ")))
		}
	}
	add(level, "remote", "%s", strings.Join(parts, "; "))
}

// doctorTickets says which repositories' labelled issues wavego works on, the state of the timer that polls
// them and whose label counts (v2.8 SPEC §7 T2). Without tickets.repos nothing is asked of systemd.
func doctorTickets(e doctorEnv, add addFn) {
	tk := e.Cfg.Tickets
	if len(tk.Repos) == 0 {
		add(levelOK, "tickets", "no tickets.repos: tickets are off")
		return
	}
	level := levelOK
	parts := []string{fmt.Sprintf("issues labelled %q in %s become plans and runs", tk.Label, strings.Join(tk.Repos, ", "))}
	if e.Timer != nil {
		st := e.Timer()
		if st.Err != nil || st.failed() || (st.Installed && !st.Enabled) {
			level = levelWarning
		}
		parts = append(parts, st.summary())
		if st.NoKillMode {
			level = levelWarning
			parts = append(parts, fmt.Sprintf("the installed %s has no %s, so stopping a poll can stop the runs it started: "+
				"`wavego tickets timer install` rewrites it", timerService, killModeLine))
		}
	}
	if len(tk.Trusted) == 0 {
		parts = append(parts, "the label counts only from the login gh is signed in as (no tickets.trusted)")
	} else {
		parts = append(parts, "the label counts from "+strings.Join(tk.Trusted, ", ")+" (tickets.trusted)")
	}
	add(level, "tickets", "%s", strings.Join(parts, "; "))
}

// doctorJira is the jira line when a repository takes its tickets from Jira (v2.15 J6): the token file's
// mode, the site and the token, and each project of tickets.jira_projects, with what to do for each failure.
// No line, and nothing asked of Jira, when tickets.jira_projects is empty.
func doctorJira(e doctorEnv, add addFn) {
	tk := e.Cfg.Tickets
	if len(tk.JiraProjects) == 0 {
		return
	}
	getenv, check := e.Getenv, e.JiraCheck
	if getenv == nil {
		getenv = os.Getenv
	}
	if check == nil {
		check = jira.Check
	}
	level := levelOK
	var parts []string
	fail := func(format string, args ...any) {
		level = levelFailed
		parts = append(parts, fmt.Sprintf(format, args...))
	}
	fromEnv := strings.TrimSpace(getenv(jira.TokenEnv)) != ""
	if fi, err := os.Stat(tk.JiraTokenFile); tk.JiraTokenFile != "" && err == nil {
		if perm := fi.Mode().Perm(); perm&0o077 != 0 {
			fail("the token file %s may be read by others (mode %04o): run chmod 600 %s", tk.JiraTokenFile, perm, tk.JiraTokenFile)
		} else {
			parts = append(parts, fmt.Sprintf("the token file %s has mode %04o", tk.JiraTokenFile, perm))
		}
	} else if fromEnv {
		level = levelWarning
		parts = append(parts, fmt.Sprintf("the token comes from %s only, which the hourly timer does not have: "+
			"run `wavego tickets jira login` to store it in %s", jira.TokenEnv, orDash(tk.JiraTokenFile)))
	}
	tok, err := jira.Token(getenv, tk.JiraTokenFile)
	if err != nil {
		if level != levelFailed {
			fail("%v", err)
		}
		parts = append(parts, "the site and the projects are not checked without a token")
		add(levelFailed, "jira", "%s", strings.Join(parts, "; "))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), jiraCallTimeout)
	defer cancel()
	base := jira.Config{Site: tk.JiraSite, Email: tk.JiraEmail, Token: tok}
	me, err := check(ctx, base)
	if err != nil {
		fail("the site %s or the token of %s failed (%s): check tickets.jira_site and tickets.jira_email, or run "+
			"`wavego tickets jira login` with a new token", tk.JiraSite, tk.JiraEmail, hideToken(err, tok))
		add(level, "jira", "%s", strings.Join(parts, "; "))
		return
	}
	parts = append(parts, fmt.Sprintf("%s answers and the token of %s is valid (%s)", tk.JiraSite, tk.JiraEmail, orDash(me.Name)))
	repos := make([]string, 0, len(tk.JiraProjects))
	for r := range tk.JiraProjects {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	for _, r := range repos {
		c := base
		c.Project = tk.JiraProjects[r]
		if _, err := check(ctx, c); err != nil {
			fail("project %s of %s failed (%s): fix the key in tickets.jira_projects, or give the account access to it",
				c.Project, r, hideToken(err, tok))
			continue
		}
		parts = append(parts, fmt.Sprintf("project %s of %s exists", c.Project, r))
	}
	add(level, "jira", "%s", strings.Join(parts, "; "))
}

// doctorDetach says where a detached run's supervisor runs (v2.13 SPEC D1).
func doctorDetach(e doctorEnv, add addFn) {
	if e.Detach == nil {
		return
	}
	if why := e.Detach(); why != "" {
		add(levelWarning, "detach", "a detached run starts in the starter's group (%s): if the starter's unit stops, the run stops with it", why)
		return
	}
	add(levelOK, "detach", "a detached run starts in a systemd user service of its own (wavego-<run>), apart from its starter")
}

// doctorChecks says how `wavego check` spares the machine (check.max, check.nice, check.procs): how many
// checks may run at once and how many hold a slot now, the niceness, and the cores a check's Go commands get.
// Slots that cannot be read are a warning: checks then run without one.
func doctorChecks(e doctorEnv, add addFn) {
	c := e.Cfg.Check
	cores := e.Cores
	if cores <= 0 {
		cores = runtime.NumCPU()
	}
	procs := check.ProcsFor(c.Procs, cores)
	how := fmt.Sprintf("check.procs = %d", c.Procs)
	if c.Procs <= 0 {
		how = "check.procs = 0: half the cores, at least 2"
	}
	nice := fmt.Sprintf("niceness %d (check.nice)", c.Nice)
	if c.Nice <= 0 {
		nice = "usual priority (check.nice = 0)"
	}
	rest := fmt.Sprintf("%s; Go commands get %d of %d cores (%s) unless the environment sets GOMAXPROCS or GOFLAGS -p; "+
		"changeable on the Settings page", nice, procs, cores, how)
	dir := filepath.Join(e.Cfg.Home, "checks")
	held, err := heldSlots(dir, c.Max)
	if err != nil {
		add(levelWarning, "checks", "at most %d check(s) at once (check.max), but the slots in %s cannot be read: %v; checks run without a slot until it is fixed; %s",
			c.Max, dir, err, rest)
		return
	}
	add(levelOK, "checks", "at most %d check(s) at once on this machine (check.max), %d of the slots in use now; %s", c.Max, held, rest)
}

// doctorCheckMemory says whether `wavego check` caps a check's memory on this machine, and at what limit
// (check.memory, SPEC v2.7 §1 C7). No scope is a warning: checks then run uncapped.
func doctorCheckMemory(e doctorEnv, add addFn) {
	limit, warning, _ := check.MemLimit("", false, os.Getenv(check.MemEnv), e.Cfg.Check.Memory)
	from := "check.memory"
	if warning == "" && strings.TrimSpace(os.Getenv(check.MemEnv)) != "" {
		from = "$" + check.MemEnv
	}
	if limit <= 0 {
		add(levelOK, "check mem", "checks run without a memory cap (%s = off)", from)
		return
	}
	ok, why := false, ""
	if e.Scopes != nil {
		ok, why = e.Scopes()
	} else {
		ok = e.Probe.ScopesAvailable()
	}
	if ok {
		add(levelOK, "check mem", "each check runs in its own systemd scope with a memory cap of %s (%s; --mem changes it for one check), less when the machine has less free beside its reserve, but at least %s",
			config.FormatSize(limit), from, config.FormatSize(min(limit, check.MinMem)))
		return
	}
	if why == "" {
		why = "no systemd user scopes with the memory controller"
	}
	add(levelWarning, "check mem", "checks run without their memory cap of %s (%s): %s", config.FormatSize(limit), from, why)
}

// heldSlots counts the slot files of `wavego check` in dir that another process holds now. A missing folder
// or slot file holds nothing.
func heldSlots(dir string, n int) (int, error) {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	held := 0
	for i := 1; i <= n; i++ {
		f, err := os.Open(filepath.Join(dir, fmt.Sprintf("slot-%d.lock", i)))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			held++
		}
		_ = f.Close() // drops a lock taken here
	}
	return held, nil
}

func doctorStore(e doctorEnv, add addFn) {
	home := e.Cfg.Home
	if home == "" {
		add(levelFailed, "store", "no store folder; set WAVEGO_HOME")
		return
	}
	if err := os.MkdirAll(home, 0o755); err != nil {
		add(levelFailed, "store", "cannot create %s: %v; set WAVEGO_HOME to a writable folder", home, err)
		return
	}
	// Looked for before the store is opened, which removes the v1 database files it knows.
	dbs := dbFiles(home)
	f, err := os.CreateTemp(home, ".doctor-")
	if err != nil {
		add(levelFailed, "store", "cannot write in %s: %v; set WAVEGO_HOME to a writable folder", home, err)
		return
	}
	f.Close()
	os.Remove(f.Name())
	st, err := store.Open(home)
	if err != nil {
		add(levelFailed, "store", "cannot open the store in %s: %v; move the folder away and run again", home, err)
		return
	}
	st.Close()
	// Repaired before the plans are counted, so the count holds a plan that was put back.
	level, repaired := levelOK, ""
	if e.Repair != nil {
		level, repaired = repairText(e.Repair())
	}
	add(level, "store", "%s; %s, %s%s", home, storedCount(home), retentionText(e.Cfg.Retention.Plans), repaired)
	if len(dbs) > 0 {
		shown := dbs
		if len(shown) > 5 {
			shown = append(append([]string{}, shown[:5]...), "...")
		}
		add(levelFailed, "database", "%d *.db file(s) in the store (%s); wavego keeps no database since v1.1 and reads none: remove them",
			len(dbs), strings.Join(shown, ", "))
	} else {
		add(levelOK, "database", "no *.db file in the store: history and the queue are plain files")
	}
}

// repairText is what the store line adds about one repair of the plan store (v2.0 SPEC §2): each plan put
// back from its .prev and each half-written folder removed, or why the repair failed; "" when there was
// nothing to do. Something put back is a warning, so the owner looks at the plan before the next run.
func repairText(restored, removed []string, err error) (level, text string) {
	level = levelOK
	if len(restored) > 0 {
		level = levelWarning
		text += fmt.Sprintf("; put back %d stored plan(s) an interrupted put had left missing, from the version before (.prev): %s; "+
			"check with `wavego plan list` and put the plan again if it is not the version you want", len(restored), strings.Join(restored, ", "))
	}
	if len(removed) > 0 {
		text += fmt.Sprintf("; removed %d half-written plan folder(s) an interrupted put had left: %s", len(removed), strings.Join(removed, ", "))
	}
	if err != nil {
		level = levelWarning
		text += fmt.Sprintf("; the plan store could not be repaired: %v; check the permissions of its folders", err)
	}
	return level, text
}

// storedCount says how many plans the plan store holds, over every project (v1.9 SPEC §2).
func storedCount(home string) string {
	ps := planstore.Open(home)
	projects, _ := os.ReadDir(filepath.Join(home, "projects"))
	n, bad := 0, 0
	for _, p := range projects {
		if !p.IsDir() {
			continue
		}
		infos, err := ps.List(p.Name())
		if err != nil {
			bad++
			continue
		}
		n += len(infos)
	}
	text := fmt.Sprintf("%d stored plan(s)", n)
	if bad > 0 {
		text += fmt.Sprintf(" (the plans of %d project(s) could not be read)", bad)
	}
	return text
}

// retentionText says how long a stored plan is kept after its last run (retention.plans).
func retentionText(d time.Duration) string {
	switch {
	case d <= 0:
		return "retention.plans = 0: `wavego gc` never removes a stored plan"
	case d%(24*time.Hour) == 0:
		return fmt.Sprintf("retention.plans = %d day(s): `wavego gc` removes a stored plan that long after its last run finished", d/(24*time.Hour))
	default:
		return fmt.Sprintf("retention.plans = %s: `wavego gc` removes a stored plan that long after its last run finished", d)
	}
}

// doctorStored lists the stored plans of the repository's project (v1.9 SPEC §2), with their last run.
func doctorStored(e doctorEnv, root string, add addFn) {
	st, err := store.Open(e.Cfg.Home)
	if err != nil {
		add(levelWarning, "stored", "cannot open the store to name this repository's project: %v", err)
		return
	}
	defer st.Close()
	project, err := projectOf(st, root)
	if err != nil {
		add(levelWarning, "stored", "cannot name this repository's project: %v", err)
		return
	}
	infos, err := planstore.Open(e.Cfg.Home).List(project)
	if err != nil {
		add(levelWarning, "stored", "cannot list the stored plans of project %s: %v", project, err)
		return
	}
	if len(infos) == 0 {
		add(levelOK, "stored", "no plan is stored for project %s; `wavego plan put <folder>` stores one", project)
		return
	}
	var names []string
	for _, in := range infos {
		last := "never run"
		if r, ok := lastStoredRun(st, project, in.Name); ok {
			last = "last run " + r.ID + ", " + r.Status
		}
		names = append(names, fmt.Sprintf("%s (%d package(s), %s)", in.Name, in.Packages, last))
	}
	add(levelOK, "stored", "%d stored plan(s) of project %s: %s; start one with `wavego run <name> --all`", len(infos), project,
		strings.Join(names, ", "))
}

// dbFiles lists the *.db files under the store folder, relative to it.
func dbFiles(home string) []string {
	var out []string
	_ = filepath.WalkDir(home, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".db" {
			return nil
		}
		rel, _ := filepath.Rel(home, p)
		out = append(out, rel)
		return nil
	})
	return out
}

// doctorPurge shows the purge settings: what is removed after a finished run (SPEC v1.1 §7).
func doctorPurge(e doctorEnv, add addFn) {
	p := e.Cfg.Purge
	var what []string
	switch p.Transcripts {
	case "keep":
		what = append(what, "session files are kept")
	case "read":
		what = append(what, "session files go once the run is marked read")
	default:
		what = append(what, "session files go when the run finishes")
	}
	if p.Plan == "keep" {
		what = append(what, "the plan folder stays on the feature branch")
	} else {
		what = append(what, "the plan folder is archived in the run folder and removed from the feature branch")
	}
	if p.Branches {
		what = append(what, "merged wt/ branches are deleted")
	} else {
		what = append(what, "wt/ branches are kept")
	}
	add(levelOK, "purge", "transcripts = %s, plan = %s, branches = %t: %s; `wavego purge --dry-run` lists leftovers",
		p.Transcripts, p.Plan, p.Branches, strings.Join(what, ", "))
}

// doctorRepo checks the preconditions of a run (SPEC §5.1) for the repository of the working directory.
func doctorRepo(e doctorEnv, add addFn) {
	repo, err := e.OpenRepo(e.Dir)
	if err != nil {
		add(levelWarning, "repo", "%s is not in a git repository; run doctor in a repository to check its preconditions", e.Dir)
		return
	}
	root := repo.Root()
	if main, err := repo.IsMainCheckout(); err != nil || !main {
		add(levelFailed, "checkout", "%s is a worktree; run wavego from the main checkout", root)
	} else {
		add(levelOK, "checkout", "%s is the main checkout", root)
	}
	branch, err := repo.Branch()
	switch {
	case err != nil:
		add(levelFailed, "branch", "cannot read the branch: %v", err)
	case branch == "":
		add(levelFailed, "branch", "detached HEAD; check out the feature branch (feat/<prefix>)")
	case branch == "main" || branch == "master":
		add(levelFailed, "branch", "on %s; check out the feature branch (feat/<prefix>) before a run", branch)
	default:
		add(levelOK, "branch", "on %s", branch)
	}
	tracked, untracked, err := repo.Dirty("")
	switch {
	case err != nil:
		add(levelFailed, "clean", "cannot read the status: %v", err)
	case len(tracked)+len(untracked) > 0:
		files := append(tracked, untracked...)
		if len(files) > 5 {
			files = append(files[:5], "...")
		}
		add(levelFailed, "clean", "%d uncommitted file(s) (%s); commit or remove them before a run",
			len(tracked)+len(untracked), strings.Join(files, ", "))
	default:
		add(levelOK, "clean", "no uncommitted files")
	}
	if repo.HasRemote() {
		add(levelOK, "remote", "a remote: runs push and open pull requests (--pr)")
	} else {
		add(levelOK, "remote", "no remote: runs use --pr none")
	}
	doctorTools(e, root, add)
	doctorLand(e, repo, add)
	doctorCIBlocked(e, repo, add)
	doctorTests(root, add)
	doctorShared(e, root, add)
	doctorPlans(e, repo, branch, add)
	doctorStored(e, root, add)
	doctorRunCheckouts(e, repo, add)
}

// doctorShared checks the repository's .wavego/services.conf (v2.35 SPEC H5): its lines, that its commands exist, and
// that Docker Compose is new enough to share its services. No line without the file.
func doctorShared(e doctorEnv, root string, add addFn) {
	const item = "shared"
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(sharedsvc.Path)))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		add(levelFailed, item, "cannot read %s: %v", sharedsvc.Path, err)
		return
	}
	d := dockerx.NewWith(e.Run, e.LookPath)
	known, err := d.ComposeServices(root)
	if err == nil && known == nil {
		known = []string{} // no compose file: no service that the file could name
	}
	f, err := sharedsvc.Parse(data, known)
	if err != nil {
		add(levelFailed, item, "%s: %v", sharedsvc.Path, err)
		return
	}
	if len(f.Shared) == 0 {
		add(levelWarning, item, "%s shares nothing: it has no line such as \"# shared: db\"", sharedsvc.Path)
		return
	}
	bad := false
	var has []string
	for _, c := range [][2]string{{"create", f.Create}, {"drop", f.Drop}, {"prepare", f.Prepare}} {
		if c[1] == "" {
			continue
		}
		if missing := missingProgram(root, c[1], e.LookPath); missing != "" {
			bad = true
			add(levelFailed, item, "%s: the %s command needs %s, which does not exist or cannot be run; write it or fix the line",
				sharedsvc.Path, c[0], missing)
			continue
		}
		has = append(has, c[0])
	}
	names := strings.Join(f.Shared, ", ")
	if e.Cfg.Containers.Mode == "session" {
		add(levelWarning, item, "%s: with containers.mode = session every package holds its own containers, so %s is not shared", sharedsvc.Path, names)
		return
	}
	if !e.Docker() {
		add(levelWarning, item, "%s shares %s; Docker does not answer, so its Compose version is not checked", sharedsvc.Path, names)
		return
	}
	tmp, err := os.MkdirTemp("", "wavego-doctor-")
	if err != nil {
		add(levelWarning, item, "cannot check whether %s can be shared: %v", names, err)
		return
	}
	defer os.RemoveAll(tmp)
	_, err = sharedsvc.Prepare(d, f, root, tmp, sharedsvc.ServerProject("doctor", "check", root))
	switch {
	case errors.Is(err, sharedsvc.ErrOldCompose):
		add(levelWarning, item, "%v; until it is updated every package gets its own %s", err, names)
	case err != nil:
		add(levelFailed, item, "%s cannot be shared: %v", names, err)
	case !bad:
		cmds := "it has no commands"
		if len(has) > 0 {
			cmds = "found the commands of " + strings.Join(has, ", ")
		}
		add(levelOK, item, "%s: the packages of a run share %s; %s", sharedsvc.Path, names, cmds)
	}
}

// missingProgram returns the program or script that a shell command line of services.conf starts with when it is not
// there, "" when it is, or when only a shell could tell. A script is found from root, where the commands run.
func missingProgram(root, line string, lookPath func(string) (string, error)) string {
	words := strings.Fields(line)
	for len(words) > 0 && strings.Contains(words[0], "=") { // NAME=value before the command
		words = words[1:]
	}
	plain := func(w string) bool { return !strings.ContainsAny(w, "$`\"'\\(){}[]<>|&;*?~!#") }
	if len(words) == 0 || !plain(words[0]) {
		return ""
	}
	path := func(w string) string {
		if filepath.IsAbs(w) {
			return w
		}
		return filepath.Join(root, w)
	}
	prog := words[0]
	if strings.Contains(prog, "/") {
		if fi, err := os.Stat(path(prog)); err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
			return prog
		}
		return ""
	}
	switch prog { // the shell's own
	case "cd", "set", "export", "test", "true", "false", "echo", "printf", "exec", "eval", "command", "if", "for", "while", "case", "umask", "unset", ".", ":":
		return ""
	}
	if _, err := lookPath(prog); err != nil {
		return prog
	}
	switch prog {
	case "sh", "bash", "python3", "node": // the script they are given
		if len(words) > 1 && !strings.HasPrefix(words[1], "-") && plain(words[1]) {
			if fi, err := os.Stat(path(words[1])); err != nil || fi.IsDir() {
				return words[1]
			}
		}
	}
	return ""
}

// doctorRunCheckouts lists the run checkouts of the repository that exist, with their run and its state
// (v2.11 SPEC R7); no line when there is none.
func doctorRunCheckouts(e doctorEnv, repo core.Repo, add addFn) {
	main := repo.MainCheckout()
	if main == "" {
		main = repo.Root()
	}
	st, err := store.Open(e.Cfg.Home)
	if err != nil {
		add(levelWarning, "run checkouts", "cannot open the store to list this repository's run checkouts: %v", err)
		return
	}
	defer st.Close()
	cos, err := purge.RunCheckouts(st, main)
	if err != nil {
		add(levelWarning, "run checkouts", "cannot list this repository's run checkouts: %v", err)
		return
	}
	if len(cos) == 0 {
		return
	}
	var names []string
	for _, c := range cos {
		names = append(names, fmt.Sprintf("%s (run %s, %s)", c.Path, c.Run, c.Status))
	}
	add(levelOK, "run checkouts", "%d: %s; `wavego purge` removes those of finished runs that are clean", len(cos),
		strings.Join(names, ", "))
}

// repoTools lists the tools the repository at root plainly needs, each with the file that says so (v1.7
// SPEC §3), in a fixed order.
func repoTools(root string) [][2]string {
	has := func(name string) bool {
		fi, err := os.Stat(filepath.Join(root, name))
		return err == nil && !fi.IsDir()
	}
	var out [][2]string
	if has("go.mod") {
		out = append(out, [2]string{"go", "go.mod"})
	}
	if has("package.json") {
		out = append(out, [2]string{"node", "package.json"}, [2]string{"npm", "package.json"})
	}
	if has("pubspec.yaml") {
		tool := "dart" // a Dart package; a Flutter app names flutter in its pubspec
		if b, err := os.ReadFile(filepath.Join(root, "pubspec.yaml")); err == nil && strings.Contains(string(b), "flutter") {
			tool = "flutter"
		}
		out = append(out, [2]string{tool, "pubspec.yaml"})
	}
	for _, f := range []string{"pyproject.toml", "requirements.txt"} {
		if has(f) {
			out = append(out, [2]string{"python3", f})
			break
		}
	}
	if has("Makefile") {
		out = append(out, [2]string{"make", "Makefile"})
	}
	return out
}

// sessionPath is the PATH a session is sure to have: run.path in front of SessionBase (session.Env).
func (e doctorEnv) sessionPath() string {
	base := e.SessionBase
	if base == "" {
		base = systemPath
	}
	path := base
	for _, kv := range session.Env([]string{"PATH=" + base}, e.Cfg.Run) {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	return path
}

// lookIn finds an executable file name in the folders of the PATH list path, as a shell would.
func lookIn(name, path string) (string, bool) {
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return p, true
		}
	}
	return "", false
}

// doctorTools says, for each tool the repository needs, whether a session would find it (v1.7 SPEC §3).
// A tool found only on doctor's own PATH is a warning with the `wavego path add` command that gives it to
// sessions; one found nowhere is a warning that says to install it.
func doctorTools(e doctorEnv, root string, add addFn) {
	sessions := e.sessionPath()
	for _, t := range repoTools(root) {
		tool, file := t[0], t[1]
		if p, ok := lookIn(tool, sessions); ok {
			add(levelOK, tool, "%s needs %s; sessions find it at %s (run.path, then the system folders)", file, tool, p)
			continue
		}
		if p, ok := lookIn(tool, e.OwnPath); ok {
			add(levelWarning, tool, "%s needs %s; it is at %s on this PATH, but a session may not find it there (sessions are sure of "+
				"run.path and the system folders only); give it to them with `wavego path add %s`", file, tool, p, filepath.Dir(p))
			continue
		}
		add(levelWarning, tool, "%s needs %s, but it is found neither in run.path, the system folders nor on this PATH; install it, "+
			"then run `wavego path add <its folder>` if it is outside the system folders", file, tool)
	}
}

// doctorLand says whether `wavego land` can work here and how (v1.4 SPEC §2, §3): the remote, who gh is
// signed in as, the reviewers whose word counts, and the merge method.
func doctorLand(e doctorEnv, repo core.Repo, add addFn) {
	if !repo.HasRemote() {
		add(levelOK, "land", "no remote: `wavego land` has no pull requests to land here")
		return
	}
	remote := e.landRemote(repo)
	if _, err := e.LookPath("gh"); err != nil {
		add(levelWarning, "land", "remote %s, but gh is not on PATH: `wavego land` needs it; install the GitHub CLI and run `gh auth login`", remote)
		return
	}
	out, errOut, exit, err := e.run(repo.Root(), "gh", "api", "user")
	var u struct {
		Login string `json:"login"`
	}
	if err != nil || exit != 0 || json.Unmarshal([]byte(strings.TrimSpace(out)), &u) != nil || u.Login == "" {
		add(levelWarning, "land", "remote %s, but gh cannot say who is signed in (%s): `wavego land` refuses until `gh auth login`",
			remote, firstLine(errOut, err))
		return
	}
	l := e.Cfg.Land
	reviewers := fmt.Sprintf("reviewers %s (land.reviewers)", strings.Join(l.Reviewers, ", "))
	if len(l.Reviewers) == 0 {
		reviewers = fmt.Sprintf("reviewer %s (the signed-in user; set land.reviewers for others)", u.Login)
	}
	merge := l.Merge
	if merge == "" {
		merge = "squash"
	}
	branch := "head branches are kept"
	if l.DeleteBranch {
		branch = "head branches are deleted"
	}
	add(levelOK, "land", "remote %s, gh signed in as %s; %s; merge with %s (a pull request others are stacked on with merge), %s; "+
		"only a reviewer's word lands anything", remote, u.Login, reviewers, merge, branch)
}

// doctorPlans checks every plan folder docs/*/RUN.tsv of the repository.
func doctorPlans(e doctorEnv, repo core.Repo, branch string, add addFn) {
	root := repo.Root()
	files, _ := filepath.Glob(filepath.Join(root, "docs", "*", plan.RunFile))
	if len(files) == 0 {
		add(levelWarning, "plans", "no docs/<plan>/RUN.tsv in %s; nothing to run here yet", root)
		return
	}
	var st core.Store
	if s, err := store.Open(e.Cfg.Home); err == nil {
		st = s
		defer s.Close()
	}
	for _, f := range files {
		dir, _ := filepath.Rel(root, filepath.Dir(f))
		dir = filepath.ToSlash(dir)
		item := "plan " + filepath.Base(dir)
		p, err := plan.Load(plan.RepoDir(root, dir))
		if err != nil {
			add(levelFailed, item, "%v; fix %s", err, f)
			continue
		}
		var notes []string
		level := levelOK
		if len(p.Batches) > 0 {
			if _, err := os.Stat(filepath.Join(root, dir, "INTEGRATE.md")); err != nil {
				notes = append(notes, "no INTEGRATE.md: prompt built-in")
			}
		}
		if branch != "" && branch != "feat/"+p.Prefix {
			level = levelWarning
			notes = append(notes, fmt.Sprintf("the branch is %s, not feat/%s (the run integrates into %s)", branch, p.Prefix, branch))
		}
		var held []string
		for _, pk := range p.Packages {
			if pk.Hold {
				held = append(held, string(pk.ID))
			}
		}
		if len(held) > 0 {
			level = levelWarning
			notes = append(notes, fmt.Sprintf("on hold: %s (a run stops before their batch unless --unhold)", strings.Join(held, " ")))
		}
		if st != nil {
			if run, ok, err := st.Active(root, p.Prefix); err == nil && ok {
				level = levelWarning
				if pid, at, found := startedPID(run); found && e.Alive(pid, at) {
					notes = append(notes, fmt.Sprintf("run %s is active (pid %d); a second run is refused; follow it with `wavego status %s` or stop it with `wavego stop %s`",
						run.ID(), pid, run.ID(), run.ID()))
				} else {
					notes = append(notes, fmt.Sprintf("run %s did not finish and its supervisor is gone; continue it with `wavego resume %s`",
						run.ID(), run.ID()))
				}
			}
		}
		if none := unsetModel(p, e.Cfg, repo.MainCheckout()); len(none) == len(p.Packages) && len(none) > 0 {
			notes = append(notes, "no model is set anywhere (package rows, plan header, config): the claude command's default model runs every package")
		} else if len(none) > 0 {
			notes = append(notes, fmt.Sprintf("no model is set anywhere for %s: the claude command's default model runs them", strings.Join(none, " ")))
		}
		if w := plan.Warnings(p); len(w) > 0 {
			level = levelWarning
			notes = append(notes, w...)
		}
		text := fmt.Sprintf("prefix %s, %d package(s) in %d batch(es)", p.Prefix, len(p.Packages), len(p.Batches))
		if len(notes) > 0 {
			text += "; " + strings.Join(notes, "; ")
		}
		add(level, item, "%s", text)
	}
}

// startedPID returns the supervisor pid of a run's last run.started event.
func startedPID(run core.Run) (int, time.Time, bool) {
	events, err := run.Events()
	if err != nil {
		return 0, time.Time{}, false
	}
	pid, at, found := 0, time.Time{}, false
	for _, ev := range events {
		var d core.RunStartedData
		if ev.Type == core.EvRunStarted && ev.Decode(&d) == nil {
			pid, at, found = d.PID, ev.Time, true
		}
	}
	return pid, at, found
}

// firstLine is the first line of a command's stderr, else the error.
func firstLine(stderr string, err error) string {
	if s := strings.TrimSpace(stderr); s != "" {
		line, _, _ := strings.Cut(s, "\n")
		return line
	}
	if err != nil {
		return err.Error()
	}
	return "no output"
}

// landRemote is the remote a land works with: origin, else the first remote git names.
func (e doctorEnv) landRemote(repo core.Repo) string {
	remote := "origin"
	if out, _, exit, err := e.run(repo.Root(), "git", "remote"); err == nil && exit == 0 {
		names := strings.Fields(out)
		if len(names) > 0 && !slices.Contains(names, "origin") {
			remote = names[0]
		}
	}
	return remote
}

// landBases are the base branches doctor looks at for the local checks, in order: the remote's default
// branch when git knows it, else main and master.
func (e doctorEnv) landBases(repo core.Repo, remote string) []string {
	out, _, exit, err := e.run(repo.Root(), "git", "symbolic-ref", "--short", "refs/remotes/"+remote+"/HEAD")
	if b, ok := strings.CutPrefix(strings.TrimSpace(out), remote+"/"); err == nil && exit == 0 && ok && b != "" {
		return []string{b}
	}
	return []string{"main", "master"}
}

// doctorCIBlocked says what a land does when the forge's checks cannot start for an account reason (v1.8
// SPEC §4): the land.keep_going_billing setting (v2.14; land.ci_blocked when unset) and the commands it would run here, with where they come from
// (.wavego/checks on the base branch, else its Makefile's check target, else nothing).
func doctorCIBlocked(e doctorEnv, repo core.Repo, add addFn) {
	if !repo.HasRemote() {
		return
	}
	remote := e.landRemote(repo)
	var (
		cmds        []string
		source, ref string
		firstErr    error
	)
	found := false
	for _, b := range e.landBases(repo, remote) {
		c, s, err := land.LocalCommands(repo, remote, b)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		cmds, source, ref, found = c, s, remote+"/"+b, true
		break
	}
	if !found {
		add(levelWarning, "ci", "cannot tell what a land would run here when CI cannot start (%v); run `git fetch %s` and doctor again",
			firstErr, remote)
		return
	}
	l := e.Cfg.Land
	var what string
	switch source {
	case core.LocalSourceFile:
		what = fmt.Sprintf("%d command(s) from %s on %s: %s", len(cmds), core.LocalSourceFile, ref, quoteCommands(cmds))
	case core.LocalSourceMake:
		what = fmt.Sprintf("`make check`, the check target of the Makefile on %s (add %s there to choose the commands)",
			ref, core.LocalSourceFile)
	default:
		what = fmt.Sprintf("nothing: %s has no %s and its Makefile no check target, so such a pull request waits for you; "+
			"add %s to %s with the commands that check it, one per line", ref, core.LocalSourceFile, core.LocalSourceFile, ref)
	}
	if !l.KeepGoing() {
		add(levelOK, "ci", "land.keep_going_billing = false: a pull request whose CI cannot start for an account reason waits for you; "+
			"with land.keep_going_billing = true a land would run %s", what)
		return
	}
	timeout := l.LocalTimeout
	if timeout <= 0 {
		timeout = config.Default().Land.LocalTimeout
	}
	if source == "" {
		add(levelOK, "ci", "land.keep_going_billing = true: when CI cannot start for an account reason, a land runs %s", what)
		return
	}
	add(levelOK, "ci", "land.keep_going_billing = true: when CI cannot start for an account reason, a land runs %s in the pull request's "+
		"worktree on this machine, each up to %s (land.local_timeout), and a pass counts as CI", what, config.FormatDuration(timeout))
}

// doctorTests reports the repository's .wavego/TESTS.md (v2.23 SPEC T1): its areas and URLs when it has no
// problem, else each problem; no line when the repository has no such file.
func doctorTests(root string, add addFn) {
	f, ok, problems := testrun.Load(root)
	if !ok {
		return
	}
	if len(problems) > 0 {
		add(levelWarning, "tests", "%s has %d problem(s): %s; fix them (`wavego test --check` lists them)",
			testrun.FileName, len(problems), strings.Join(problems, "; "))
		return
	}
	var api, browser int
	for _, a := range f.Areas {
		if a.Kind == testrun.KindBrowser {
			browser++
		} else {
			api++
		}
	}
	var where []string
	if f.Staging != "" {
		where = append(where, "staging "+f.Staging)
	}
	if f.Local != "" {
		where = append(where, "local "+f.Local)
	}
	runs := ""
	if browser > 0 {
		runs = fmt.Sprintf(", browser areas %s", map[string]string{testrun.BrowserEveryDeploy: "after every staging deploy",
			testrun.BrowserOnDemand: "on demand"}[f.BrowserRuns])
	}
	add(levelOK, "tests", "%s: %d api and %d browser area(s), %d account variable(s); %s%s",
		testrun.FileName, api, browser, len(f.Accounts), strings.Join(where, ", "), runs)
}

// doctorDeploy has a deploy line per repository of deploy.targets (v2.18 D1): the workflow file is on the
// default branch, it has a push trigger on that branch or workflow_dispatch, and gh can read its runs.
func doctorDeploy(e doctorEnv, add addFn) {
	repos := make([]string, 0, len(e.Cfg.Deploy.Targets))
	for r := range e.Cfg.Deploy.Targets {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	for _, repo := range repos {
		t := e.Cfg.Deploy.Targets[repo]
		if fi, err := os.Stat(repo); err != nil || !fi.IsDir() {
			add(levelFailed, "deploy", "%s of deploy.targets is not a folder; fix the path or take it out of deploy.targets", repo)
			continue
		}
		remote := "origin"
		if out, _, exit, err := e.run(repo, "git", "remote"); err == nil && exit == 0 {
			if names := strings.Fields(out); len(names) > 0 && !slices.Contains(names, "origin") {
				remote = names[0]
			}
		}
		out, _, exit, err := e.run(repo, "git", "symbolic-ref", "--short", "refs/remotes/"+remote+"/HEAD")
		branch, ok := strings.CutPrefix(strings.TrimSpace(out), remote+"/")
		if err != nil || exit != 0 || !ok || branch == "" {
			add(levelWarning, "deploy", "%s: cannot tell its default branch; run `git remote set-head %s --auto` there and doctor again", repo, remote)
			continue
		}
		var a deploy.Actions
		if e.DeployActions != nil {
			a = e.DeployActions(repo)
		}
		if a == nil {
			add(levelFailed, "deploy", "%s: this wavego cannot read GitHub Actions, so it cannot deploy %s; this is a bug in wavego", repo, t.Workflow)
			continue
		}
		push, dispatch, err := a.WorkflowInfo(t.Workflow, branch)
		if err != nil {
			add(levelFailed, "deploy", "%s: cannot read the workflow %s on %s (%v); add .github/workflows/%s to %s, or fix deploy.targets",
				repo, t.Workflow, branch, err, t.Workflow, branch)
			continue
		}
		if !push && !dispatch {
			add(levelFailed, "deploy", "%s: the workflow %s has neither a push trigger on %s nor workflow_dispatch, so a deploy cannot start it; add one of them",
				repo, t.Workflow, branch)
			continue
		}
		if _, err := a.WorkflowRuns(t.Workflow, branch, ""); err != nil {
			add(levelFailed, "deploy", "%s: gh cannot read the runs of %s (%v); check `gh auth status`", repo, t.Workflow, err)
			continue
		}
		var how []string
		if push {
			how = append(how, "a push trigger on "+branch)
		}
		if dispatch {
			how = append(how, "workflow_dispatch")
		}
		add(levelOK, "deploy", "%s: a merge into %s deploys to %s through %s (%s); gh reads its runs",
			repo, branch, t.Environment, t.Workflow, strings.Join(how, " and "))
	}
}

// quoteCommands writes commands as `a`; `b`.
func quoteCommands(cmds []string) string {
	q := make([]string, len(cmds))
	for i, c := range cmds {
		q[i] = "`" + c + "`"
	}
	return strings.Join(q, "; ")
}
