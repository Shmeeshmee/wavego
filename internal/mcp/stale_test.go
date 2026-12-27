package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// staleEnv is a server started from a binary file that a test can replace, with a clock it can move.
type staleEnv struct {
	*env
	bin   string
	clock atomic.Int64
}

func staleSetup(t *testing.T) *staleEnv {
	t.Helper()
	se := &staleEnv{bin: filepath.Join(t.TempDir(), "wavego")}
	se.clock.Store(time.Date(2026, 12, 9, 9, 50, 0, 0, time.UTC).UnixNano())
	se.write(t, "the first build")
	se.env = setupWith(t, 0, func(d *Deps) {
		d.Self, d.Version, d.Build, d.Plans = se.bin, "test", mcpBuild, newFakePlans()
		d.Now = func() time.Time { return time.Unix(0, se.clock.Load()) }
	})
	se.runner.On(se.bin+" run", core.Response{Stdout: "started p1-20261204-101500 in the background\n"})
	return se
}

// write puts a new file in place of the binary, as an install does.
func (se *staleEnv) write(t *testing.T, body string) {
	t.Helper()
	tmp := se.bin + ".new"
	if err := os.WriteFile(tmp, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, se.bin); err != nil {
		t.Fatal(err)
	}
}

func (se *staleEnv) installs(version string) {
	se.runner.On(se.bin+" --version", core.Response{Stdout: "wavego version " + version + "\n"})
}

func (se *staleEnv) later(d time.Duration) { se.clock.Add(int64(d)) }

// asked is how often the version of the file was asked for.
func (se *staleEnv) asked() int {
	n := 0
	for _, l := range se.runner.Lines() {
		if l == se.bin+" --version" {
			n++
		}
	}
	return n
}

// blocks calls a tool and returns the text of each block of its answer.
func (se *staleEnv) blocks(name string, args map[string]any) ([]string, bool) {
	se.t.Helper()
	m := se.request("tools/call", map[string]any{"name": name, "arguments": args})
	var res struct {
		Content []struct{ Text string } `json:"content"`
		IsError bool                    `json:"isError"`
	}
	if err := json.Unmarshal(m.Result, &res); err != nil {
		se.t.Fatalf("%s: %v %s", name, err, m.raw)
	}
	var out []string
	for _, c := range res.Content {
		out = append(out, c.Text)
	}
	return out, res.IsError
}

func staleNoteText(installed string) string {
	return "note: this chat still uses wavego test; " + installed + " is installed. " +
		"Quit the Claude app completely and open it again to use it. Runs are not affected."
}

// notedCalls are the four tools that carry the note, each with a call that succeeds.
func (se *staleEnv) notedCalls() map[string]map[string]any {
	return map[string]map[string]any{
		ToolProjects: {"repo": se.repo},
		ToolStatus:   {"run": se.ids[2]},
		ToolStart:    {"repo": se.repo, "plan": "docs/p1"},
		ToolPlan:     {"action": "list", "repo": se.repo},
	}
}

func TestStaleSameFile(t *testing.T) {
	se := staleSetup(t)
	for range 2 {
		for name, args := range se.notedCalls() {
			if got, isErr := se.blocks(name, args); isErr || len(got) != 1 {
				t.Errorf("%s: %v %q", name, isErr, got)
			}
		}
		se.later(time.Minute)
	}
	if out, _ := se.call(ToolProjects, nil); strings.Contains(out, "wavego_installed") {
		t.Errorf("projects: %s", out)
	}
	if se.asked() != 0 {
		t.Errorf("ran %q", se.runner.Lines())
	}
}

func TestStaleNoteOnFourTools(t *testing.T) {
	se := staleSetup(t)
	calls := se.notedCalls()
	before := map[string]string{}
	for name, args := range calls {
		got, _ := se.blocks(name, args)
		before[name] = got[0]
	}
	tools := string(se.request("tools/list", nil).Result)

	se.write(t, "the second build")
	se.installs("v9")
	se.later(time.Minute)
	for name, args := range calls {
		got, isErr := se.blocks(name, args)
		if isErr || len(got) != 2 || got[1] != staleNoteText("v9") {
			t.Errorf("%s: %v %q", name, isErr, got)
			continue
		}
		first := got[0]
		if name == ToolProjects {
			const field = `,"wavego_installed":"v9"`
			if strings.Count(first, field) != 1 {
				t.Errorf("projects: %s", first)
			}
			first = strings.Replace(first, field, "", 1)
		}
		if first != before[name] {
			t.Errorf("%s: the answer changed\n%s\n%s", name, first, before[name])
		}
	}
	for _, name := range Tools {
		if _, noted := calls[name]; noted {
			continue
		}
		args := map[string]any{}
		if name == ToolReport {
			args["run"] = se.ids[2]
		}
		got, _ := se.blocks(name, args)
		if strings.Contains(strings.Join(got, "\n"), "this chat still uses") {
			t.Errorf("%s has the note: %q", name, got)
		}
	}
	// An error stays as it is.
	if got, isErr := se.blocks(ToolStatus, map[string]any{"run": "none"}); !isErr || len(got) != 1 {
		t.Errorf("error: %v %q", isErr, got)
	}
	if now := string(se.request("tools/list", nil).Result); now != tools {
		t.Errorf("tools/list changed: %s", now)
	}
	if se.asked() != 1 {
		t.Errorf("asked %d times", se.asked())
	}
}

func TestStaleAsksOncePerFile(t *testing.T) {
	se := staleSetup(t)
	status := func() string {
		got, _ := se.blocks(ToolStatus, map[string]any{"run": se.ids[2]})
		return strings.Join(got[1:], "\n")
	}
	se.write(t, "the second build")
	se.installs("v9")
	for range 3 {
		if got := status(); got != staleNoteText("v9") {
			t.Fatalf("note %q", got)
		}
		se.later(time.Minute)
	}
	if se.asked() != 1 {
		t.Fatalf("asked %d times", se.asked())
	}
	status() // looks, and the next look is due in 30 seconds
	se.write(t, "the third build, longer")
	se.installs("v10")
	se.later(29 * time.Second)
	if got := status(); got != staleNoteText("v9") {
		t.Fatalf("looked again too early: %q", got)
	}
	se.later(time.Second)
	if got := status(); got != staleNoteText("v10") {
		t.Fatalf("note %q", got)
	}
	if se.asked() != 2 {
		t.Fatalf("asked %d times", se.asked())
	}
	// Missing for a moment: no note. Back: the answer is still known.
	if err := os.Rename(se.bin, se.bin+".away"); err != nil {
		t.Fatal(err)
	}
	se.later(time.Minute)
	if got := status(); got != "" {
		t.Fatalf("missing file: %q", got)
	}
	if err := os.Rename(se.bin+".away", se.bin); err != nil {
		t.Fatal(err)
	}
	se.later(time.Minute)
	if got := status(); got != staleNoteText("v10") || se.asked() != 2 {
		t.Fatalf("back again: %q, asked %d times", got, se.asked())
	}
}

func TestStaleNoNoteWithoutAnotherVersion(t *testing.T) {
	for name, resp := range map[string]core.Response{
		"the same version": {Stdout: "wavego version test\n"},
		"a failing binary": {Stdout: "wavego version v9\n", Exit: 1},
		"not runnable":     {Exit: -1, Err: os.ErrPermission},
		"no version":       {Stdout: "wavego version \n"},
		"other output":     {Stdout: "hello\n"},
		"more output":      {Stdout: "wavego version v9\nmore\n"},
	} {
		t.Run(name, func(t *testing.T) {
			se := staleSetup(t)
			se.write(t, "the second build")
			se.runner.On(se.bin+" --version", resp)
			for range 2 {
				got, isErr := se.blocks(ToolProjects, map[string]any{"repo": se.repo})
				if isErr || len(got) != 1 || strings.Contains(got[0], "wavego_installed") {
					t.Errorf("%v %q", isErr, got)
				}
				se.later(time.Minute)
			}
			if se.asked() != 1 {
				t.Errorf("asked %d times", se.asked())
			}
		})
	}
}
