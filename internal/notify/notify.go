// Package notify tells a person that a run ended or needs them: a desktop notification and an optional
// command of the owner's (v1.3 G7).
package notify

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/mem"
)

// Message is what a notification says.
type Message struct {
	Kind                                             string // finished | stopped | interrupted | cancelled | pressure | rate_limit
	RunID, Project, Plan, Status, Reason, ReportPath string
	Done, Total                                      int
	Cost                                             float64
	Duration                                         time.Duration
	// Land holds a land's pull requests by what became of them (v1.8 SPEC §5); nil for a plan run. With any
	// waiting on the owner, the text counts them instead of the packages done.
	Land *core.LandCounts
	// Triage is the triage of the run's end (v2.0 SPEC §4), nil when it had none; a finished one adds the line
	// "<status>: <kind>; <next step>" to the text.
	Triage *core.TriageState
	// TitleText and BodyText, when set, are the title and the text as they are, in place of what Title and
	// Text make of the fields above (v2.14: flows and billing).
	TitleText, BodyText string
}

// Result is what happened to one kind of notification: "desktop" or "command".
type Result struct {
	Kind   string
	OK     bool
	Detail string
}

// Limit is how long the desktop notification or the owner's command may take before it is abandoned.
const Limit = 10 * time.Second

// Seams of the tests: nothing real is looked up or waited for in a test.
var (
	limit    = Limit
	lookPath = exec.LookPath
	environ  = os.Environ
	// sessionEnv adds the user's runtime dir and session bus to the environment when missing.
	sessionEnv = mem.SessionEnv
)

// Send shows the desktop notification and runs the command, as the config says. It never returns an error
// that should stop a run; it returns what happened for the log and for the notify.sent events.
// The two are independent: a failure of one does not stop the other.
func Send(ctx context.Context, cfg config.Notify, r core.Runner, m Message) []Result {
	var out []Result
	if cfg.Desktop {
		out = append(out, desktop(ctx, r, m))
	}
	if strings.TrimSpace(cfg.Command) != "" {
		out = append(out, command(ctx, r, cfg.Command, m))
	}
	return out
}

// Title is the notification's title: project, plan and status; TitleText when set.
func Title(m Message) string {
	if m.TitleText != "" {
		return m.TitleText
	}
	parts := []string{"wavego"}
	for _, s := range []string{m.Project, m.Plan, m.Status} {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " · ")
}

// Text is the notification's text: packages done of total, cost and duration, then the reason if any. A land
// with pull requests waiting on the owner counts its pull requests by what became of them (LandText) instead.
// BodyText, when set, is the text as it is.
func Text(m Message) string {
	if m.BodyText != "" {
		return m.BodyText
	}
	done := fmt.Sprintf("%d of %d packages done", m.Done, m.Total)
	if m.Land != nil && m.Land.Waiting > 0 {
		done = LandText(*m.Land)
	}
	s := fmt.Sprintf("%s · $%.2f · %s", done, m.Cost, m.Duration.Round(time.Second))
	if m.Reason != "" {
		s += "\n" + m.Reason
	}
	if t := TriageText(m.Status, m.Triage); t != "" {
		s += "\n" + t
	}
	return s
}

// TriageText is the notification's line for a run's triage (v2.0 SPEC §4): "stopped: code error; fix the
// failing test first" when it finished, "triage did not finish" when it failed or wrote nothing, "" when the
// run had none or it is still running.
func TriageText(status string, t *core.TriageState) string {
	switch {
	case t == nil || !t.Done:
		return ""
	case !t.Finished:
		return "triage did not finish"
	}
	if status == "" {
		status = "stopped"
	}
	kind := t.Kind
	if kind == "" {
		kind = "unknown"
	}
	s := status + ": " + kind
	if next := strings.Join(strings.Fields(t.Next), " "); next != "" {
		s += "; " + next
	}
	return s
}

// LandText counts a land's pull requests by what became of them, the ones waiting on the owner apart (v1.8
// SPEC §5): "4 pull requests: 2 merged, 1 waiting on you, 1 left". Counts of nought are left out.
func LandText(n core.LandCounts) string {
	var parts []string
	for _, c := range []struct {
		n    int
		what string
	}{{n.Merged, "merged"}, {n.Done, "done"}, {n.Waiting, "waiting on you"}, {n.Skipped, "skipped"}, {n.Left, "left"},
		{n.Failed, "failed"}, {n.Interrupted, "interrupted"}, {n.Open, "not ended yet"}} {
		if c.n > 0 {
			parts = append(parts, strconv.Itoa(c.n)+" "+c.what)
		}
	}
	noun := "pull requests"
	if n.Total == 1 {
		noun = "pull request"
	}
	if len(parts) == 0 {
		return "no " + noun
	}
	return fmt.Sprintf("%d %s: %s", n.Total, noun, strings.Join(parts, ", "))
}

// desktop shows the notification with notify-send, skipping it when the program is missing or no session bus
// can be reached.
func desktop(ctx context.Context, r core.Runner, m Message) Result {
	return desktopText(ctx, r, Title(m), Text(m))
}

// desktopText shows a notification of the given title and text, as desktop does.
func desktopText(ctx context.Context, r core.Runner, title, text string) Result {
	res := Result{Kind: "desktop"}
	if _, err := lookPath("notify-send"); err != nil {
		res.Detail = "skipped: notify-send is not installed"
		return res
	}
	env := sessionEnv(environ())
	bus := lookup(env, "DBUS_SESSION_BUS_ADDRESS")
	if bus == "" {
		res.Detail = "skipped: no session bus can be reached"
		return res
	}
	args := []string{"DBUS_SESSION_BUS_ADDRESS=" + bus}
	if rt := lookup(env, "XDG_RUNTIME_DIR"); rt != "" {
		args = append(args, "XDG_RUNTIME_DIR="+rt)
	}
	args = append(args, "notify-send", "--app-name=wavego", title, text)
	return run(ctx, r, res, args)
}

// command runs the owner's command through the shell with the six WAVEGO_ variables set.
func command(ctx context.Context, r core.Runner, cmd string, m Message) Result {
	args := []string{
		"WAVEGO_RUN_ID=" + m.RunID,
		"WAVEGO_STATUS=" + m.Status,
		"WAVEGO_PROJECT=" + m.Project,
		"WAVEGO_REASON=" + m.Reason,
		"WAVEGO_COST=" + strconv.FormatFloat(m.Cost, 'f', 2, 64),
		"WAVEGO_REPORT=" + m.ReportPath,
		"sh", "-c", cmd,
	}
	return run(ctx, r, Result{Kind: "command"}, args)
}

// run runs env with args through r and abandons it after the limit, even when the tool does not stop.
func run(ctx context.Context, r core.Runner, res Result, args []string) Result {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	type outcome struct {
		stderr string
		exit   int
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		_, stderr, exit, err := r.Run(ctx, "", "env", args...)
		done <- outcome{stderr, exit, err}
	}()
	select {
	case <-ctx.Done():
		res.Detail = "abandoned after " + limit.String()
		return res
	case o := <-done:
		switch {
		case ctx.Err() != nil:
			res.Detail = "abandoned after " + limit.String()
		case o.err != nil:
			res.Detail = o.err.Error()
		case o.exit != 0:
			res.Detail = "exit " + strconv.Itoa(o.exit)
			if s := firstLine(o.stderr); s != "" {
				res.Detail += ": " + s
			}
		default:
			res.OK = true
			res.Detail = "sent"
		}
		return res
	}
}

// lookup returns the last value of key in env, or "".
func lookup(env []string, key string) string {
	v := ""
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == key {
			v = val
		}
	}
	return v
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}
