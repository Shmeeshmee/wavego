package setup

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// reply is what the scripted Execer answers to one command.
type reply struct {
	out, errOut string
	code        int
	err         error
}

// scriptExec answers commands by their arguments ("mcp get wavego"); a command it has no reply for exits 0
// with no output. It records every command it was asked to run.
type scriptExec struct {
	replies map[string]reply
	calls   []string
}

func (s *scriptExec) Run(_ context.Context, name string, args ...string) ([]byte, []byte, int, error) {
	line := strings.Join(args, " ")
	s.calls = append(s.calls, name+" "+line)
	r := s.replies[line]
	return []byte(r.out), []byte(r.errOut), r.code, r.err
}

const exe = "/opt/wavego/bin/wavego"

func codeOpts(ex Execer) Options {
	return Options{Exe: exe, Exec: ex, LookPath: lookAll, Now: fixedNow}
}

func getOutput(command string) string {
	return "wavego:\n  Scope: user\n  Type: stdio\n  Command: " + command + "\n  Args: mcp\n"
}

// TestCodeMissing: not registered → add in the user scope → changed.
func TestCodeMissing(t *testing.T) {
	ex := &scriptExec{replies: map[string]reply{"mcp get wavego": {errOut: "No MCP server found with name: wavego\n", code: 1}}}
	s := stepCode(context.Background(), codeOpts(ex))
	if s.Status != Changed || s.Fix != "" {
		t.Errorf("step %+v", s)
	}
	want := "/usr/bin/claude mcp get wavego;/usr/bin/claude mcp add --scope user wavego -- " + exe + " mcp"
	if got := strings.Join(ex.calls, ";"); got != want {
		t.Errorf("commands\n%s\nwant\n%s", got, want)
	}
}

// TestCodeSamePath: registered with this binary → ok, and nothing but the get runs.
func TestCodeSamePath(t *testing.T) {
	ex := &scriptExec{replies: map[string]reply{"mcp get wavego": {out: getOutput(exe)}}}
	s := stepCode(context.Background(), codeOpts(ex))
	if s.Status != OK || !strings.Contains(s.Detail, "already registered") {
		t.Errorf("step %+v", s)
	}
	if len(ex.calls) != 1 {
		t.Errorf("commands %v", ex.calls)
	}
	// Output without a Command line that still names the binary is ok too.
	ex = &scriptExec{replies: map[string]reply{"mcp get wavego": {out: "wavego: " + exe + " mcp - connected\n"}}}
	if s := stepCode(context.Background(), codeOpts(ex)); s.Status != OK {
		t.Errorf("free-form get: %+v", s)
	}
}

// TestCodeOtherPath: registered with another binary → remove, then add → changed "was <old>, now <path>".
func TestCodeOtherPath(t *testing.T) {
	ex := &scriptExec{replies: map[string]reply{"mcp get wavego": {out: getOutput("/old/wavego")}}}
	s := stepCode(context.Background(), codeOpts(ex))
	if s.Status != Changed || s.Detail != "was /old/wavego, now "+exe {
		t.Errorf("step %+v", s)
	}
	want := "/usr/bin/claude mcp get wavego;/usr/bin/claude mcp remove --scope user wavego;" +
		"/usr/bin/claude mcp add --scope user wavego -- " + exe + " mcp"
	if got := strings.Join(ex.calls, ";"); got != want {
		t.Errorf("commands\n%s\nwant\n%s", got, want)
	}
	// An old path it cannot read is "another path".
	ex = &scriptExec{replies: map[string]reply{"mcp get wavego": {out: "wavego: something else\n"}}}
	if s := stepCode(context.Background(), codeOpts(ex)); s.Status != Changed || s.Detail != "was another path, now "+exe {
		t.Errorf("unreadable get: %+v", s)
	}
}

// TestCodeFailing: a failing claude command → failed with its last stderr line and the manual command.
func TestCodeFailing(t *testing.T) {
	add := "claude mcp add --scope user wavego -- " + exe + " mcp"
	for _, c := range []struct {
		name    string
		replies map[string]reply
		detail  string
		fix     string
	}{
		{"add fails", map[string]reply{
			"mcp get wavego": {code: 1},
			"mcp add --scope user wavego -- " + exe + " mcp": {errOut: "starting\nconfig is read-only\n", code: 1},
		}, "config is read-only", add},
		{"remove fails", map[string]reply{
			"mcp get wavego":                 {out: getOutput("/old/wavego")},
			"mcp remove --scope user wavego": {errOut: "cannot remove\n", code: 2},
		}, "cannot remove", "claude mcp remove --scope user wavego && " + add},
		{"claude cannot run", map[string]reply{
			"mcp get wavego": {err: errors.New("exec format error"), code: -1},
		}, "exec format error", add},
	} {
		s := stepCode(context.Background(), codeOpts(&scriptExec{replies: c.replies}))
		if s.Status != Failed || !strings.HasSuffix(s.Detail, c.detail) || s.Fix != c.fix {
			t.Errorf("%s: step %+v", c.name, s)
		}
	}
	// A path with a space is quoted in the manual command.
	o := codeOpts(&scriptExec{replies: map[string]reply{"mcp get wavego": {code: 1},
		"mcp add --scope user wavego -- /a b/wavego mcp": {code: 1}}})
	o.Exe = "/a b/wavego"
	if s := stepCode(context.Background(), o); s.Fix != "claude mcp add --scope user wavego -- '/a b/wavego' mcp" {
		t.Errorf("fix %q", s.Fix)
	}
}

// TestCodeSkipped: --no-code, or no claude on PATH, runs nothing.
func TestCodeSkipped(t *testing.T) {
	ex := &scriptExec{}
	o := codeOpts(ex)
	o.NoCode = true
	if s := stepCode(context.Background(), o); s.Status != Skipped || s.Detail != "--no-code" {
		t.Errorf("--no-code: %+v", s)
	}
	o = codeOpts(ex)
	o.LookPath = func(string) (string, error) { return "", errors.New("no") }
	if s := stepCode(context.Background(), o); s.Status != Skipped || !strings.Contains(s.Detail, "not on PATH") {
		t.Errorf("no claude: %+v", s)
	}
	if len(ex.calls) != 0 {
		t.Errorf("commands %v", ex.calls)
	}
}

// TestCodeDryRun: a dry run runs only the get and says what it would change.
func TestCodeDryRun(t *testing.T) {
	for _, get := range []reply{{code: 1}, {out: getOutput("/old/wavego")}} {
		ex := &scriptExec{replies: map[string]reply{"mcp get wavego": get}}
		o := codeOpts(ex)
		o.DryRun = true
		s := stepCode(context.Background(), o)
		if s.Status != Changed || !strings.HasPrefix(s.Detail, "would change: claude mcp ") {
			t.Errorf("step %+v", s)
		}
		if strings.Join(ex.calls, ";") != "/usr/bin/claude mcp get wavego" {
			t.Errorf("commands %v", ex.calls)
		}
	}
}
