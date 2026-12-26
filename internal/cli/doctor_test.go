package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/buildinfo"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/gitx"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/store"
)

type doctorProbe struct {
	total, avail int64
	scopes       bool
	err          error
}

func (p doctorProbe) Available() (int64, error)           { return p.avail, p.err }
func (p doctorProbe) Total() (int64, error)               { return p.total, p.err }
func (p doctorProbe) Cgroup(string) (int64, int64, error) { return 0, 0, nil }
func (p doctorProbe) Tree(int) (int64, error)             { return 0, nil }
func (p doctorProbe) ScopesAvailable() bool               { return p.scopes }

// doctorRepoDir makes a git repository on feat/x with a plan docs/x (prefix x) and returns its root.
func doctorRepoDir(t *testing.T, branch string) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"docs/x/RUN.tsv":                "# prefix: x\n# batch: 1.1\n# batch: 2.1\n1.1\t-\tOne\t\n2.1\t-\tTwo\t\n",
		"docs/x/INTEGRATE.md":           "# Integration\n",
		"docs/x/README.md":              "# x\n",
		"docs/x/IMPLEMENTATION_PLAN.md": "### 1.1 One\n\n### 2.1 Two\n",
	}
	for name, text := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-q", "-m", "setup")
	if branch != "main" {
		git("checkout", "-q", "-b", branch)
	}
	return dir
}

// okEnv is a machine where everything is in order.
func okEnv(t *testing.T) (doctorEnv, *core.FakeRunner) {
	t.Helper()
	help, err := os.ReadFile(filepath.Join("..", "..", "testdata", "claude-cli", "claude-help.txt"))
	if err != nil {
		t.Fatal(err)
	}
	r := &core.FakeRunner{}
	r.On("git --version", core.Response{Stdout: "git version 2.43.0\n"})
	r.On("claude --version", core.Response{Stdout: "2.1.354 (Claude Code)\n"})
	r.On("claude --help", core.Response{Stdout: string(help)})
	r.On("gh auth status", core.Response{Stdout: "Logged in\n"})
	r.On("gh pr edit --help", core.Response{Stdout: "  --add-reviewer login   Add reviewers\n"})
	r.On("docker compose up --help", core.Response{Stdout: "      --wait             Wait for services\n      --wait-timeout int Maximum duration\n"})
	cfg := config.Default()
	cfg.Home = filepath.Join(t.TempDir(), "home")
	cfg.Claude = "claude"
	return doctorEnv{
		Build: buildinfo.Info{Version: "v2.1.0", Revision: "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
			Time: time.Date(2026, 12, 9, 9, 50, 0, 0, time.UTC)},
		Cfg: cfg, CfgPath: filepath.Join(t.TempDir(), "config.toml"), Dir: doctorRepoDir(t, "feat/x"),
		Run:       r,
		LookPath:  func(name string) (string, error) { return "/usr/bin/" + name, nil },
		Probe:     doctorProbe{total: 64 << 30, avail: 40 << 30, scopes: true},
		Docker:    func() bool { return true },
		Alive:     func(int, time.Time) bool { return false },
		OpenRepo:  gitx.Open,
		Scopes:    func() (bool, string) { return true, "" },
		Estimates: func() ([]core.EstimateRow, error) { return nil, nil },
		Bus:       func() bool { return true },
	}, r
}

func lineOf(t *testing.T, lines []doctorLine, item string) doctorLine {
	t.Helper()
	for _, l := range lines {
		if l.Item == item {
			return l
		}
	}
	t.Fatalf("no %q line in %+v", item, lines)
	return doctorLine{}
}

// runDoctor runs `wavego doctor` with env and returns stdout, stderr and the exit code.
func runDoctor(t *testing.T, env doctorEnv) (string, string, int) {
	t.Helper()
	old := newDoctorEnv
	newDoctorEnv = func() doctorEnv { return env }
	t.Cleanup(func() { newDoctorEnv = old })
	return run(t, "doctor")
}

var doctorItems = []string{"version", "config", "model", "timeouts", "git", "claude", "flags", "gh", "copilot", "docker", "compose", "scopes", "memory",
	"notify", "triage", "page", "pictures", "remote", "tickets", "checks", "check mem", "store", "database", "purge", "checkout", "branch", "clean", "remote", "land", "plan x", "stored"}

func TestDoctorAllOK(t *testing.T) {
	env, r := okEnv(t)
	out, errOut, code := runDoctor(t, env)
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q\n%s", code, errOut, out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != len(doctorItems) {
		t.Fatalf("%d lines, want one per item (%d):\n%s", len(lines), len(doctorItems), out)
	}
	for i, l := range lines {
		if !strings.HasPrefix(l, fmt.Sprintf("%-7s  %-9s  ", "ok", doctorItems[i])) {
			t.Errorf("line %d %q: want ok %s", i, l, doctorItems[i])
		}
	}
	for _, want := range []string{"claude --help", "gh pr edit --help", "git --version"} {
		found := false
		for _, l := range r.Lines() {
			found = found || l == want
		}
		if !found {
			t.Errorf("doctor did not run %q: %q", want, r.Lines())
		}
	}
	if _, err := os.Stat(env.Cfg.Home); err != nil {
		t.Errorf("the store folder was not made: %v", err)
	}
}

// TestDoctorVersionFirst: the first line of doctor is the build's version line, ok whatever the build. The
// end-to-end TestE2EVersionMatchesBuild checks it against the real binary.
func TestDoctorVersionFirst(t *testing.T) {
	env, _ := okEnv(t)
	out, _, _ := runDoctor(t, env)
	first, _, _ := strings.Cut(out, "\n")
	want := fmt.Sprintf("%-7s  %-9s  %s", "ok", "version", "wavego v2.1.0 (a1b2c3d4e5f6, 2026-12-09 09:50 UTC)")
	if first != want {
		t.Errorf("first line %q, want %q", first, want)
	}

	env.Build = buildinfo.Info{Version: buildinfo.Dev}
	if l := doctor(env)[0]; l.Item != "version" || l.Level != levelOK || l.Text != "wavego dev (no revision: built outside version control)" {
		t.Errorf("version line of a build without a revision: %+v", l)
	}
}

func TestDoctorWarningsExitZero(t *testing.T) {
	env, _ := okEnv(t)
	env.LookPath = func(name string) (string, error) {
		if name == "gh" {
			return "", errors.New("not found")
		}
		return "/usr/bin/" + name, nil
	}
	env.Docker = func() bool { return false }
	env.Probe = doctorProbe{total: 64 << 30, avail: 8 << 30, scopes: false}
	env.Scopes = nil // the probe's answer
	out, errOut, code := runDoctor(t, env)
	if code != 0 || errOut != "" {
		t.Fatalf("exit %d, stderr %q: warnings must not fail\n%s", code, errOut, out)
	}
	lines := doctor(env)
	for _, item := range []string{"gh", "copilot", "docker", "scopes", "memory"} {
		if l := lineOf(t, lines, item); l.Level != levelWarning {
			t.Errorf("%s: %+v, want a warning", item, l)
		}
	}
	if l := lineOf(t, lines, "gh"); !strings.Contains(l.Text, "--pr none") {
		t.Errorf("gh line says no next step: %q", l.Text)
	}
}

func TestDoctorFailedExitsOne(t *testing.T) {
	env, _ := okEnv(t)
	env.LookPath = func(name string) (string, error) {
		if name == "claude" {
			return "", errors.New("not found")
		}
		return "/usr/bin/" + name, nil
	}
	out, errOut, code := runDoctor(t, env)
	if code != 1 || errOut != "" {
		t.Fatalf("exit %d, stderr %q, want 1 and nothing on stderr\n%s", code, errOut, out)
	}
	if !strings.Contains(out, "failed   claude") || !strings.Contains(out, "WAVE_CLAUDE") {
		t.Errorf("no failed claude line with what to do:\n%s", out)
	}
}

func TestDoctorClaudeFlagMissing(t *testing.T) {
	env, r := okEnv(t)
	help, _ := os.ReadFile(filepath.Join("..", "..", "testdata", "claude-cli", "claude-help.txt"))
	r.On("claude --help", core.Response{Stdout: strings.ReplaceAll(string(help), "--effort", "--eff")})
	l := lineOf(t, doctor(env), "flags")
	if l.Level != levelFailed || !strings.Contains(l.Text, "--effort") {
		t.Errorf("flags %+v, want failed naming --effort", l)
	}
	if got := claudeFlags(); !contains(got, "--resume") || !contains(got, "--session-id") || !contains(got, "--model") {
		t.Errorf("claudeFlags() = %q", got)
	}
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func TestDoctorMemory(t *testing.T) {
	env, _ := okEnv(t)
	env.Probe = doctorProbe{total: 8 << 30, avail: 8 << 30, scopes: true}
	if l := lineOf(t, doctor(env), "memory"); l.Level != levelFailed || !strings.Contains(l.Text, "memory.reserve") {
		t.Errorf("total below reserve + estimate: %+v, want failed", l)
	}
	env.Probe = doctorProbe{err: errors.New("no meminfo")}
	if l := lineOf(t, doctor(env), "memory"); l.Level != levelFailed {
		t.Errorf("unreadable memory: %+v, want failed", l)
	}
	env.Probe = doctorProbe{total: 64 << 30, avail: 40 << 30}
	env.Cfg.Memory.Cap = false
	if l := lineOf(t, doctor(env), "scopes"); l.Level != levelOK {
		t.Errorf("cap off: %+v, want ok", l)
	}
	if l := lineOf(t, doctor(env), "memory"); l.Level != levelOK || !strings.Contains(l.Text, "4 session(s)") {
		t.Errorf("40G free, 6G reserve, 6G estimate, at most 4: %+v", l)
	}
}

// TestDoctorScopes: the scopes line says whether a run started from this environment caps its sessions,
// with the reason when it does not, and fails when a cap is required.
func TestDoctorScopes(t *testing.T) {
	env, _ := okEnv(t)
	env.Cfg.Memory.Cap = true
	if l := lineOf(t, doctor(env), "scopes"); l.Level != levelOK || !strings.Contains(l.Text, "caps each session") {
		t.Errorf("scopes available: %+v", l)
	}
	env.Scopes = func() (bool, string) { return false, "systemd-run is not installed" }
	l := lineOf(t, doctor(env), "scopes")
	if l.Level != levelWarning || !strings.Contains(l.Text, "uncapped") || !strings.Contains(l.Text, "systemd-run is not installed") ||
		!strings.Contains(l.Text, "process tree") {
		t.Errorf("no scopes: %+v, want a warning saying uncapped, why and how it is measured", l)
	}
	env.Cfg.Memory.RequireCap = true
	if l := lineOf(t, doctor(env), "scopes"); l.Level != levelFailed || !strings.Contains(l.Text, "refuses") {
		t.Errorf("no scopes with require_cap: %+v, want failed", l)
	}
	env.Cfg.Memory.Cap = false
	if l := lineOf(t, doctor(env), "scopes"); l.Level != levelOK || !strings.Contains(l.Text, "memory.cap = false") {
		t.Errorf("cap off: %+v", l)
	}
}

// TestDoctorLearnedEstimates: the memory line shows the queue's learned estimates, or says none is learned.
func TestDoctorLearnedEstimates(t *testing.T) {
	env, _ := okEnv(t)
	if l := lineOf(t, doctor(env), "memory"); !strings.Contains(l.Text, "nothing learned yet") {
		t.Errorf("nothing learned: %+v", l)
	}
	env.Estimates = func() ([]core.EstimateRow, error) {
		return []core.EstimateRow{
			{Project: "example-app", Kind: "package", Estimate: 3 << 30, Source: core.EstimateLearned, Peaks: []int64{1 << 30, 2 << 30}},
			{Project: "example-app", Kind: "integration", Estimate: 6 << 30, Source: core.EstimateDefault},
		}, nil
	}
	l := lineOf(t, doctor(env), "memory")
	if l.Level != levelOK || !strings.Contains(l.Text, "learned: example-app package 3G (learned from 2 sessions)") {
		t.Errorf("learned estimate: %+v", l)
	}
	if strings.Contains(l.Text, "integration") {
		t.Errorf("a default estimate is shown as learned: %+v", l)
	}
	env.Estimates = func() ([]core.EstimateRow, error) { return nil, errors.New("queue damaged") }
	if l := lineOf(t, doctor(env), "memory"); !strings.Contains(l.Text, "queue damaged") {
		t.Errorf("unreadable queue: %+v", l)
	}
}

// TestDoctorNotify: the notify line says whether a desktop notification can be shown and which command runs.
func TestDoctorNotify(t *testing.T) {
	env, _ := okEnv(t)
	if l := lineOf(t, doctor(env), "notify"); l.Level != levelOK || !strings.Contains(l.Text, "notify-send") ||
		!strings.Contains(l.Text, "no notify.command") {
		t.Errorf("defaults: %+v", l)
	}
	env.Bus = func() bool { return false }
	if l := lineOf(t, doctor(env), "notify"); l.Level != levelWarning || !strings.Contains(l.Text, "session bus") {
		t.Errorf("no bus: %+v", l)
	}
	env.LookPath = func(name string) (string, error) {
		if name == "notify-send" {
			return "", errors.New("not found")
		}
		return "/usr/bin/" + name, nil
	}
	if l := lineOf(t, doctor(env), "notify"); l.Level != levelWarning || !strings.Contains(l.Text, "not installed") {
		t.Errorf("no notify-send: %+v", l)
	}
	env.Cfg.Notify.Desktop = false
	env.Cfg.Notify.Command = "notify-me.sh"
	l := lineOf(t, doctor(env), "notify")
	if l.Level != levelOK || !strings.Contains(l.Text, "notify-me.sh") || !strings.Contains(l.Text, "WAVEGO_RUN_ID") ||
		!strings.Contains(l.Text, "notify.desktop = false") {
		t.Errorf("command only: %+v", l)
	}
}

// TestDoctorPage: the page line names the address of `wavego serve` and both refresh periods of the config,
// and warns about an address serve would refuse.
func TestDoctorPage(t *testing.T) {
	env, _ := okEnv(t)
	l := lineOf(t, doctor(env), "page")
	for _, want := range []string{"http://127.0.0.1:7878/", "every 3s while something runs", "every 15s otherwise"} {
		if l.Level != levelOK || !strings.Contains(l.Text, want) {
			t.Errorf("defaults: no %q in %+v", want, l)
		}
	}
	env.Cfg.Serve.Addr = "localhost:9000"
	env.Cfg.Serve.RefreshLive = 2 * time.Second
	env.Cfg.Serve.RefreshIdle = time.Minute
	l = lineOf(t, doctor(env), "page")
	for _, want := range []string{"http://localhost:9000/", "every 2s while", "every 1m0s otherwise"} {
		if l.Level != levelOK || !strings.Contains(l.Text, want) {
			t.Errorf("changed: no %q in %+v", want, l)
		}
	}
	env.Cfg.Serve.Addr = "0.0.0.0:7878"
	if l := lineOf(t, doctor(env), "page"); l.Level != levelWarning || !strings.Contains(l.Text, "loopback") {
		t.Errorf("open address: %+v", l)
	}
}

func TestDoctorRepoPreconditions(t *testing.T) {
	env, _ := okEnv(t)
	env.Dir = doctorRepoDir(t, "main")
	if err := os.WriteFile(filepath.Join(env.Dir, "stray.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(env.Dir, "docs", "x", "INTEGRATE.md")); err != nil {
		t.Fatal(err)
	}
	lines := doctor(env)
	for item, want := range map[string]string{"branch": "on main", "clean": "uncommitted"} {
		if l := lineOf(t, lines, item); l.Level != levelFailed || !strings.Contains(l.Text, want) {
			t.Errorf("%s: %+v, want failed with %q", item, l, want)
		}
	}
	// v2.0: a plan without INTEGRATE.md gets the built-in prompt; doctor does not fail it.
	if l := lineOf(t, lines, "plan x"); l.Level == levelFailed || !strings.Contains(l.Text, "prompt built-in") {
		t.Errorf("plan x: %+v, want not failed with %q", l, "prompt built-in")
	}
	_, _, code := runDoctor(t, env)
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}

	env.Dir = t.TempDir()
	if l := lineOf(t, doctor(env), "repo"); l.Level != levelWarning {
		t.Errorf("not a repository: %+v, want a warning", l)
	}
}

func TestDoctorPlanWarnings(t *testing.T) {
	env, _ := okEnv(t)
	env.Dir = doctorRepoDir(t, "feat/other")
	tsv := "# prefix: x\n# batch: 1.1\n# batch: 2.1\n1.1\t-\tOne\thold\n2.1\t-\tTwo\t\n"
	if err := os.WriteFile(filepath.Join(env.Dir, "docs", "x", "RUN.tsv"), []byte(tsv), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qam", "hold")
	cmd.Dir = env.Dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	st, err := store.Open(env.Cfg.Home)
	if err != nil {
		t.Fatal(err)
	}
	r, err := st.CreateRun(core.RunMeta{Project: "p", Repo: env.Dir, PlanDir: "docs/x", Prefix: "x", Feature: "feat/other"})
	if err != nil {
		t.Fatal(err)
	}
	e := core.NewEvent(core.EvRunStarted, core.RunStartedData{ID: r.ID(), PID: os.Getpid(), Prefix: "x"})
	e.Time = time.Now()
	if err := r.Emit(e); err != nil {
		t.Fatal(err)
	}
	if err := st.SetActive(env.Dir, "x", r.ID()); err != nil {
		t.Fatal(err)
	}
	st.Close()

	l := lineOf(t, doctor(env), "plan x")
	for _, want := range []string{"not feat/x", "on hold: 1.1", "did not finish", "wavego resume " + r.ID()} {
		if l.Level != levelWarning || !strings.Contains(l.Text, want) {
			t.Errorf("plan line %+v, want a warning with %q", l, want)
		}
	}
	env.Alive = func(int, time.Time) bool { return true }
	if l := lineOf(t, doctor(env), "plan x"); !strings.Contains(l.Text, "is active") {
		t.Errorf("plan line %+v, want the active run", l)
	}
}

// readmeCommands returns the commands of docs/COMMANDS.md's command list and the flags each line names.
func readmeCommands(t *testing.T) map[string][]string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "COMMANDS.md"))
	if err != nil {
		t.Fatal(err)
	}
	_, rest, ok := strings.Cut(string(b), "# Commands\n")
	if !ok {
		t.Fatal("docs/COMMANDS.md has no # Commands heading")
	}
	_, rest, _ = strings.Cut(rest, "```\n")
	block, _, ok := strings.Cut(rest, "```")
	if !ok {
		t.Fatal("docs/COMMANDS.md has no command block")
	}
	flag := regexp.MustCompile(`[\s\[](--?[a-z][a-z-]*)`)
	out := map[string][]string{}
	for _, line := range strings.Split(strings.TrimSpace(block), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "wavego" {
			t.Fatalf("COMMANDS.md command line %q does not start with wavego <command>", line)
		}
		for _, m := range flag.FindAllStringSubmatch(line, -1) {
			out[f[1]] = append(out[f[1]], m[1])
		}
		if _, ok := out[f[1]]; !ok {
			out[f[1]] = nil
		}
	}
	return out
}

// TestReadmeCommandsMatchHelp: docs/COMMANDS.md's command list is the list `wavego --help` shows, and every flag a
// COMMANDS.md line names exists on that command.
func TestReadmeCommandsMatchHelp(t *testing.T) {
	readme := readmeCommands(t)
	root := NewRoot("test")
	var help []string
	for _, c := range root.Commands() {
		if !c.Hidden && c.Name() != "help" {
			help = append(help, c.Name())
		}
	}
	var listed []string
	for name := range readme {
		listed = append(listed, name)
	}
	sort.Strings(help)
	sort.Strings(listed)
	if strings.Join(help, " ") != strings.Join(listed, " ") {
		t.Fatalf("COMMANDS.md commands %q, wavego --help %q", listed, help)
	}
	out, _, _ := run(t, "--help")
	for _, name := range listed {
		if !strings.Contains(out, "\n  "+name+" ") {
			t.Errorf("wavego --help does not show %s", name)
		}
		cmd, _, err := root.Find([]string{name})
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range readme[name] {
			var found bool
			if strings.HasPrefix(f, "--") {
				found = cmd.Flags().Lookup(strings.TrimPrefix(f, "--")) != nil
			} else {
				found = cmd.Flags().ShorthandLookup(strings.TrimPrefix(f, "-")) != nil
			}
			if !found {
				t.Errorf("COMMANDS.md names %s for %s, which has no such flag", f, name)
			}
		}
	}
	var buf bytes.Buffer
	printDoctor(&buf, []doctorLine{{levelWarning, "x", "y"}})
	if buf.String() != "warning  x          y\n" {
		t.Errorf("printDoctor = %q", buf.String())
	}
}

// TestDoctorDatabaseFile: a *.db file anywhere in the store is a failed line, and doctor exits 1.
func TestDoctorDatabaseFile(t *testing.T) {
	env, _ := okEnv(t)
	if l := lineOf(t, doctor(env), "database"); l.Level != levelOK {
		t.Fatalf("empty store: %+v, want ok", l)
	}
	old := filepath.Join(env.Cfg.Home, "projects", "p", "old.db")
	if err := os.MkdirAll(filepath.Dir(old), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	l := lineOf(t, doctor(env), "database")
	if l.Level != levelFailed || !strings.Contains(l.Text, filepath.Join("projects", "p", "old.db")) {
		t.Fatalf("%+v, want failed naming the file", l)
	}
	if _, _, code := runDoctor(t, env); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
}

// TestDoctorStoredPlans: the store line counts the stored plans of every project and says retention.plans; in a
// repository, the stored line lists the plans of its project (v1.9 SPEC §2).
func TestDoctorStoredPlans(t *testing.T) {
	env, _ := okEnv(t)
	lines := doctor(env)
	if l := lineOf(t, lines, "store"); !strings.Contains(l.Text, "0 stored plan(s)") ||
		!strings.Contains(l.Text, "retention.plans = 30 day(s)") {
		t.Errorf("empty plan store: %+v", l)
	}
	if l := lineOf(t, lines, "stored"); l.Level != levelOK || !strings.Contains(l.Text, "no plan is stored") ||
		!strings.Contains(l.Text, "wavego plan put") {
		t.Errorf("no stored plan: %+v", l)
	}

	st, err := store.Open(env.Cfg.Home)
	if err != nil {
		t.Fatal(err)
	}
	project, err := projectOf(st, env.Dir)
	st.Close()
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"RUN.tsv":                []byte("# prefix: demo\n# batch: 1.1\n1.1\t-\tOne\t\n"),
		"IMPLEMENTATION_PLAN.md": []byte("### 1.1 One\n"),
	}
	ps := planstore.Open(env.Cfg.Home)
	for _, put := range []struct{ project, name string }{{project, "v2.0"}, {project, "v2.1"}, {"other-app", "v1.0"}} {
		if _, problems, err := ps.Put(put.project, put.name, files, nil); err != nil || len(problems) > 0 {
			t.Fatalf("put %s/%s: %v %v", put.project, put.name, err, problems)
		}
	}
	env.Cfg.Retention.Plans = 0
	lines = doctor(env)
	if l := lineOf(t, lines, "store"); !strings.Contains(l.Text, "3 stored plan(s)") || !strings.Contains(l.Text, "never removes") {
		t.Errorf("three stored plans, retention 0: %+v", l)
	}
	l := lineOf(t, lines, "stored")
	if l.Level != levelOK || !strings.Contains(l.Text, "2 stored plan(s) of project "+project) ||
		!strings.Contains(l.Text, "v2.0 (1 package(s), never run)") || !strings.Contains(l.Text, "v2.1") ||
		strings.Contains(l.Text, "v1.0") {
		t.Errorf("the repository's stored plans: %+v", l)
	}
}

// TestDoctorTriage: the triage line says whether a run that ends badly gets a session, and with which limits
// (v2.0 SPEC §4).
func TestDoctorTriage(t *testing.T) {
	env, _ := okEnv(t)
	l := lineOf(t, doctor(env), "triage")
	for _, want := range []string{`triage.mode = "on"`, "read-only", "triage.md", "10m (triage.timeout)", "25 turn(s) (triage.max_turns)", `"off" turns it off`} {
		if l.Level != levelOK || !strings.Contains(l.Text, want) {
			t.Errorf("default triage line lacks %q: %+v", want, l)
		}
	}
	env.Cfg.Triage.Timeout, env.Cfg.Triage.MaxTurns = 90*time.Second, 7
	if l := lineOf(t, doctor(env), "triage"); !strings.Contains(l.Text, "1m30s (triage.timeout)") || !strings.Contains(l.Text, "7 turn(s)") {
		t.Errorf("the line does not follow the settings: %+v", l)
	}
	env.Cfg.Triage.Mode = "off"
	if l := lineOf(t, doctor(env), "triage"); l.Level != levelOK || !strings.Contains(l.Text, `triage.mode = "off"`) || !strings.Contains(l.Text, "no diagnosis") {
		t.Errorf("triage off: %+v", l)
	}
}

// TestDoctorStoreRepair: a stored plan whose folder an interrupted put left missing, with its .prev there, is
// put back when doctor looks at the store, and the store line says so and counts it; a second doctor finds
// nothing to do (v2.0 SPEC §2).
func TestDoctorStoreRepair(t *testing.T) {
	env, _ := okEnv(t)
	ps := planstore.Open(env.Cfg.Home)
	env.Repair = ps.Repair
	files := map[string][]byte{
		"RUN.tsv":                []byte("# prefix: demo\n# batch: 1.1\n1.1\t-\tOne\t\n"),
		"IMPLEMENTATION_PLAN.md": []byte("### 1.1 One\n"),
	}
	if _, problems, err := ps.Put("example-app", "demo", files, nil); err != nil || len(problems) > 0 {
		t.Fatalf("put: %v %v", err, problems)
	}
	if l := lineOf(t, doctor(env), "store"); l.Level != levelOK || strings.Contains(l.Text, "put back") {
		t.Errorf("a healthy store: %+v", l)
	}
	dir := filepath.Join(env.Cfg.Home, "projects", "example-app", "plans")
	if err := os.Rename(filepath.Join(dir, "demo"), filepath.Join(dir, "demo.prev")); err != nil {
		t.Fatal(err)
	}
	l := lineOf(t, doctor(env), "store")
	if l.Level != levelWarning || !strings.Contains(l.Text, "put back 1 stored plan(s)") || !strings.Contains(l.Text, "example-app/demo") ||
		!strings.Contains(l.Text, "; 1 stored plan(s), ") {
		t.Errorf("after an interrupted put: %+v", l)
	}
	if _, err := os.Stat(filepath.Join(dir, "demo", "RUN.tsv")); err != nil {
		t.Errorf("the plan was not put back: %v", err)
	}
	if l := lineOf(t, doctor(env), "store"); l.Level != levelOK || strings.Contains(l.Text, "put back") {
		t.Errorf("a second doctor: %+v", l)
	}
}

// TestDoctorPurgeLine: the purge line names the three settings.
func TestDoctorPurgeLine(t *testing.T) {
	env, _ := okEnv(t)
	l := lineOf(t, doctor(env), "purge")
	if l.Level != levelOK || !strings.Contains(l.Text, "transcripts = finish, plan = finish, branches = true") {
		t.Errorf("defaults: %+v", l)
	}
	env.Cfg.Purge = config.Purge{Transcripts: "keep", Plan: "keep", Branches: false}
	l = lineOf(t, doctor(env), "purge")
	if !strings.Contains(l.Text, "transcripts = keep, plan = keep, branches = false") || !strings.Contains(l.Text, "kept") {
		t.Errorf("keep: %+v", l)
	}
}

// TestDoctorModel: the model line says where model and effort come from, and says when nothing sets a model; the
// plan line names the packages that have no model anywhere. No line names a person's path or a built-in model.
func TestDoctorModel(t *testing.T) {
	env, _ := okEnv(t)
	env.Cfg.Run.Model, env.Cfg.Run.Effort = "", ""
	l := lineOf(t, doctor(env), "model")
	if l.Level != levelOK || !strings.Contains(l.Text, "no run.model or run.effort") || !strings.Contains(l.Text, "own default") {
		t.Errorf("nothing set: %+v", l)
	}
	if p := lineOf(t, doctor(env), "plan x"); !strings.Contains(p.Text, "no model is set anywhere") {
		t.Errorf("plan line %+v, want that no model is set anywhere", p)
	}
	env.Cfg.Run.Model, env.Cfg.Run.Effort = "model-a", "high"
	if l := lineOf(t, doctor(env), "model"); !strings.Contains(l.Text, "run.model = model-a, run.effort = high") {
		t.Errorf("both set: %+v", l)
	}
	if p := lineOf(t, doctor(env), "plan x"); strings.Contains(p.Text, "no model") {
		t.Errorf("plan line %+v names a missing model although the config sets one", p)
	}
	env.Cfg.Run.Effort = ""
	if l := lineOf(t, doctor(env), "model"); !strings.Contains(l.Text, "chooses the effort") {
		t.Errorf("model only: %+v", l)
	}
	env.Cfg.Run.Model, env.Cfg.Run.Effort = "", "low"
	if l := lineOf(t, doctor(env), "model"); !strings.Contains(l.Text, "chooses the model") {
		t.Errorf("effort only: %+v", l)
	}

	// Some packages set a model in their row: only the others are named.
	cfg := config.Default()
	cfg.Run.Model = ""
	p := &core.Plan{Packages: []core.Package{{ID: "1.1", Settings: core.Settings{Model: "m"}}, {ID: "2.1"}}}
	if got := unsetModel(p, cfg, "/src/example-app"); strings.Join(got, " ") != "2.1" {
		t.Errorf("unsetModel = %q, want 2.1", got)
	}
	p.Defaults.Model = "m"
	if got := unsetModel(p, cfg, "/src/example-app"); len(got) != 0 {
		t.Errorf("with a plan default: %q, want none", got)
	}
}

// TestDoctorNoPersonalValues: doctor's wording names no home folder, no plan folder of this repository's own
// history and no built-in model.
func TestDoctorNoPersonalValues(t *testing.T) {
	src, err := os.ReadFile("doctor.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"/home/", "docs/v1/", "docs/v1.1/", "claude-opus", "claude-sonnet", "~/.local/bin/wave"} {
		if strings.Contains(string(src), bad) {
			t.Errorf("doctor.go contains %q", bad)
		}
	}
}

// TestDoctorLand: the land line names the remote, who gh is signed in as, the reviewers and the merge
// method; without a remote it is ok and says land has nothing to do; without a sign-in it is a warning.
func TestDoctorLand(t *testing.T) {
	withRemote := func(t *testing.T) (doctorEnv, *core.FakeRunner) {
		env, r := okEnv(t)
		cmd := exec.Command("git", "remote", "add", "origin", "https://example.com/octo-user/example-app.git")
		cmd.Dir = env.Dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		r.On("git remote", core.Response{Stdout: "origin\n"})
		r.On("gh api user", core.Response{Stdout: `{"login":"octo-user","type":"User"}`})
		return env, r
	}

	env, _ := okEnv(t)
	if l := lineOf(t, doctor(env), "land"); l.Level != levelOK || !strings.Contains(l.Text, "no remote") {
		t.Errorf("without a remote: %+v", l)
	}

	env, _ = withRemote(t)
	l := lineOf(t, doctor(env), "land")
	for _, want := range []string{"remote origin", "signed in as octo-user", "reviewer octo-user (the signed-in user", "merge with squash", "deleted"} {
		if l.Level != levelOK || !strings.Contains(l.Text, want) {
			t.Errorf("signed in: %+v lacks %q", l, want)
		}
	}

	env, _ = withRemote(t)
	env.Cfg.Land.Reviewers = []string{"octo-user", "octo-reviewer"}
	env.Cfg.Land.Merge = "rebase"
	env.Cfg.Land.DeleteBranch = false
	l = lineOf(t, doctor(env), "land")
	for _, want := range []string{"reviewers octo-user, octo-reviewer (land.reviewers)", "merge with rebase", "kept"} {
		if !strings.Contains(l.Text, want) {
			t.Errorf("configured: %+v lacks %q", l, want)
		}
	}

	env, r := withRemote(t)
	r.On("gh api user", core.Response{Stderr: "You are not logged into any GitHub hosts. To log in, run: gh auth login\n", Exit: 4})
	if l := lineOf(t, doctor(env), "land"); l.Level != levelWarning || !strings.Contains(l.Text, "gh auth login") {
		t.Errorf("signed out: %+v", l)
	}

	env, _ = withRemote(t)
	env.LookPath = func(name string) (string, error) {
		if name == "gh" {
			return "", errors.New("not found")
		}
		return "/usr/bin/" + name, nil
	}
	if l := lineOf(t, doctor(env), "land"); l.Level != levelWarning || !strings.Contains(l.Text, "gh is not on PATH") {
		t.Errorf("no gh: %+v", l)
	}
}

// TestDoctorChecks: the checks line names the slots and how many are held now, the niceness and the cores a
// check's Go commands get; slot files another holder has locked count as in use.
func TestDoctorChecks(t *testing.T) {
	env, _ := okEnv(t)
	env.Cores = 8
	env.Cfg.Check = config.Check{Max: 3, Nice: 10, Procs: 0}
	l := lineOf(t, doctor(env), "checks")
	for _, want := range []string{"at most 3 check(s) at once", "0 of the slots in use now", "niceness 10", "4 of 8 cores", "half the cores"} {
		if l.Level != levelOK || !strings.Contains(l.Text, want) {
			t.Errorf("checks line %+v lacks %q", l, want)
		}
	}

	dir := filepath.Join(env.Cfg.Home, "checks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, "slot-2.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "slot-1.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env.Cfg.Check = config.Check{Max: 3, Nice: 0, Procs: 6}
	l = lineOf(t, doctor(env), "checks")
	for _, want := range []string{"1 of the slots in use now", "usual priority", "6 of 8 cores", "check.procs = 6"} {
		if l.Level != levelOK || !strings.Contains(l.Text, want) {
			t.Errorf("checks line %+v lacks %q", l, want)
		}
	}

	if err := os.Chmod(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o755)
	if os.Getuid() != 0 {
		if l = lineOf(t, doctor(env), "checks"); l.Level != levelWarning || !strings.Contains(l.Text, "without a slot") {
			t.Errorf("unreadable slots give %+v, want a warning", l)
		}
	}
}

// toolDir makes a folder holding an executable file for each name.
func toolDir(t *testing.T, names ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestDoctorTools: in a repository with go.mod, package.json and a Makefile, a tool sessions find is ok; a
// tool found only on doctor's own PATH is a warning with the `wavego path add` command for its folder; a tool
// found nowhere is a warning that says to install it. After the folder is in run.path the tool is ok.
func TestDoctorTools(t *testing.T) {
	env, _ := okEnv(t)
	for name, text := range map[string]string{"go.mod": "module example\n", "package.json": "{}\n", "Makefile": "all:\n"} {
		if err := os.WriteFile(filepath.Join(env.Dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("git", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-am", "tools")
	cmd.Dir = env.Dir
	if out, err := exec.Command("git", "-C", env.Dir, "add", "-A").CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
	system := toolDir(t, "make")
	own := toolDir(t, "go", "node")
	notExec := filepath.Join(own, "npm") // a file that is not executable is not the tool
	if err := os.WriteFile(notExec, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	env.SessionBase = system
	env.OwnPath = own + string(os.PathListSeparator) + system

	lines := doctor(env)
	if l := lineOf(t, lines, "make"); l.Level != levelOK || !strings.Contains(l.Text, filepath.Join(system, "make")) || !strings.Contains(l.Text, "Makefile") {
		t.Errorf("make: %+v, want ok with where sessions find it", l)
	}
	for _, tool := range []string{"go", "node"} {
		l := lineOf(t, lines, tool)
		if want := "`wavego path add " + own + "`"; l.Level != levelWarning || !strings.Contains(l.Text, want) {
			t.Errorf("%s: %+v, want a warning with %s", tool, l, want)
		}
	}
	if l := lineOf(t, lines, "npm"); l.Level != levelWarning || !strings.Contains(l.Text, "found neither") ||
		!strings.Contains(l.Text, "install it") || strings.Contains(l.Text, "path add "+own) {
		t.Errorf("npm: %+v, want a warning that it is found nowhere", l)
	}
	if out, _, code := runDoctor(t, env); code != 0 || !strings.Contains(out, "warning  go ") {
		t.Errorf("doctor: exit %d, want 0 and a go warning line:\n%s", code, out)
	}

	env.Cfg.Run.Path = []string{own}
	lines = doctor(env)
	for _, tool := range []string{"go", "node", "make"} {
		if l := lineOf(t, lines, tool); l.Level != levelOK {
			t.Errorf("%s with its folder in run.path: %+v, want ok", tool, l)
		}
	}
	if l := lineOf(t, lines, "go"); !strings.Contains(l.Text, filepath.Join(own, "go")) {
		t.Errorf("go: %q, want the run.path folder", l.Text)
	}
}

// TestDoctorToolsNeeded: each marker file names its tool; a repository without them has no tool line.
func TestDoctorToolsNeeded(t *testing.T) {
	for _, c := range []struct {
		files map[string]string
		want  string
	}{
		{nil, ""},
		{map[string]string{"go.mod": "module x\n"}, "go"},
		{map[string]string{"package.json": "{}"}, "node npm"},
		{map[string]string{"pubspec.yaml": "name: x\ndependencies:\n  flutter:\n    sdk: flutter\n"}, "flutter"},
		{map[string]string{"pubspec.yaml": "name: x\n"}, "dart"},
		{map[string]string{"requirements.txt": "x\n", "pyproject.toml": ""}, "python3"},
		{map[string]string{"Makefile": "all:\n", "go.mod": "module x\n"}, "go make"},
	} {
		dir := t.TempDir()
		for name, text := range c.files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var got []string
		for _, tl := range repoTools(dir) {
			got = append(got, tl[0])
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%v: tools %q, want %q", c.files, got, c.want)
		}
	}
}

// TestDoctorCIBlocked: the ci line says what a land would run on this machine when CI cannot start, and from
// where: .wavego/checks on the base branch, else its Makefile's check target, else nothing (the pull request
// waits); and the land.keep_going_billing setting, which falls back to land.ci_blocked when unset.
func TestDoctorCIBlocked(t *testing.T) {
	git := func(t *testing.T, dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	// withBase is a repository whose origin's main holds files, fetched.
	withBase := func(t *testing.T, files map[string]string) doctorEnv {
		t.Helper()
		env, r := okEnv(t)
		r.On("git remote", core.Response{Stdout: "origin\n"})
		r.On("gh api user", core.Response{Stdout: `{"login":"octo-user","type":"User"}`})
		bare := filepath.Join(t.TempDir(), "remote.git")
		git(t, env.Dir, "init", "-q", "--bare", "-b", "main", bare)
		git(t, env.Dir, "remote", "add", "origin", bare)
		git(t, env.Dir, "push", "-q", "origin", "main")
		if len(files) > 0 {
			clone := filepath.Join(t.TempDir(), "clone")
			git(t, env.Dir, "clone", "-q", bare, clone)
			for name, text := range files {
				p := filepath.Join(clone, name)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			git(t, clone, "add", "-A")
			git(t, clone, "commit", "-q", "-m", "checks")
			git(t, clone, "push", "-q", "origin", "main")
		}
		git(t, env.Dir, "fetch", "-q", "origin")
		return env
	}

	env, _ := okEnv(t)
	for _, l := range doctor(env) {
		if l.Item == "ci" {
			t.Errorf("without a remote doctor has a ci line: %+v", l)
		}
	}

	env = withBase(t, map[string]string{
		".wavego/checks": "# what a land runs when CI cannot start\ngo vet ./...\n\ngo test ./...\n",
		"Makefile":       "check:\n\tgo test ./...\n",
	})
	l := lineOf(t, doctor(env), "ci")
	for _, want := range []string{"land.keep_going_billing = true", "2 command(s) from .wavego/checks on origin/main", "`go vet ./...`; `go test ./...`",
		"30m (land.local_timeout)"} {
		if l.Level != levelOK || !strings.Contains(l.Text, want) {
			t.Errorf("the file: %+v lacks %q", l, want)
		}
	}

	env = withBase(t, map[string]string{"Makefile": ".PHONY: check\ncheck: vet\n\tgo test ./...\n"})
	l = lineOf(t, doctor(env), "ci")
	for _, want := range []string{"`make check`, the check target of the Makefile on origin/main", "add .wavego/checks there"} {
		if l.Level != levelOK || !strings.Contains(l.Text, want) {
			t.Errorf("make check: %+v lacks %q", l, want)
		}
	}

	env = withBase(t, map[string]string{"Makefile": ".PHONY: check\ntest:\n\tgo test ./...\n"})
	l = lineOf(t, doctor(env), "ci")
	for _, want := range []string{"a land runs nothing", "origin/main has no .wavego/checks", "waits for you", "add .wavego/checks to origin/main"} {
		if !strings.Contains(l.Text, want) {
			t.Errorf("nothing: %+v lacks %q", l, want)
		}
	}

	env = withBase(t, map[string]string{".wavego/checks": "make test\n"})
	env.Cfg.Land.CIBlocked = "wait"
	l = lineOf(t, doctor(env), "ci")
	for _, want := range []string{"land.keep_going_billing = false", "waits for you", "with land.keep_going_billing = true a land would run 1 command(s)", "`make test`"} {
		if !strings.Contains(l.Text, want) {
			t.Errorf("wait: %+v lacks %q", l, want)
		}
	}

	// v2.14: land.keep_going_billing = false wins over land.ci_blocked = local.
	off := false
	env = withBase(t, map[string]string{".wavego/checks": "make test\n"})
	env.Cfg.Land.KeepGoingBilling = &off
	if l = lineOf(t, doctor(env), "ci"); !strings.Contains(l.Text, "land.keep_going_billing = false") {
		t.Errorf("keep_going_billing false: %+v", l)
	}

	// A remote that was never fetched: doctor says to fetch, it does not guess.
	env, r := okEnv(t)
	r.On("git remote", core.Response{Stdout: "origin\n"})
	git(t, env.Dir, "remote", "add", "origin", "https://example.com/octo-user/example-app.git")
	if l := lineOf(t, doctor(env), "ci"); l.Level != levelWarning || !strings.Contains(l.Text, "git fetch origin") {
		t.Errorf("not fetched: %+v", l)
	}
}

// TestDoctorTimeouts: the timeouts line gives the stall time and the ceiling of the config (v2.5 SPEC §2).
func TestDoctorTimeouts(t *testing.T) {
	env, _ := okEnv(t)
	env.Cfg.Run.StallTimeout, env.Cfg.Run.Timeout = 0, 0
	l := lineOf(t, doctor(env), "timeouts")
	for _, want := range []string{"stalled after 15m with no output, no CPU and no file change (run.stall_timeout)",
		"ceiling of 4h (run.timeout)", "warning at 80%", "checkpoint", "Settings page"} {
		if l.Level != levelOK || !strings.Contains(l.Text, want) {
			t.Errorf("default timeouts line lacks %q: %+v", want, l)
		}
	}
	env.Cfg.Run.StallTimeout, env.Cfg.Run.Timeout = 90*time.Second, 6*time.Hour
	if l := lineOf(t, doctor(env), "timeouts"); !strings.Contains(l.Text, "after 1m30s with") || !strings.Contains(l.Text, "ceiling of 6h (run.timeout)") {
		t.Errorf("the line does not follow the config: %+v", l)
	}
}

// TestDoctorMergeCheck: a graph plan without "# merge-check:" is a warning on its plan line (v2.33 SPEC G1).
func TestDoctorMergeCheck(t *testing.T) {
	env, _ := okEnv(t)
	env.Dir = doctorRepoDir(t, "feat/x")
	tsv := "# prefix: x\n# package\ttitle\tafter\n1.1\tOne\t-\n"
	if err := os.WriteFile(filepath.Join(env.Dir, "docs", "x", "RUN.tsv"), []byte(tsv), 0o644); err != nil {
		t.Fatal(err)
	}
	if l := lineOf(t, doctor(env), "plan x"); l.Level != levelWarning || !strings.Contains(l.Text, "merge-check") {
		t.Errorf("plan line %+v, want the missing merge check", l)
	}
}
