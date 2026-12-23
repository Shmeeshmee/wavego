package e2e

// The end-to-end test of v2.30's models by project (SPEC S2), with the real binary: the command line of each
// session, its session.started event and its page agree on the model and on where it came from.

import (
	"fmt"
	"html"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// aliasModels are the versions the aliases stand for in this test.
var aliasModels = map[string]string{
	"opus": "claude-opus-5-5", "sonnet": "claude-sonnet-5", "haiku": "claude-haiku-5", "fable": "claude-fable-5",
}

// resolveAliases makes the sessions name a version in their stream when they were given an alias, as claude
// does; fakeclaude repeats the name it was given. The exit status stays fakeclaude's.
func resolveAliases(h *Harness) {
	h.T.Helper()
	var edits strings.Builder
	for alias, model := range aliasModels {
		fmt.Fprintf(&edits, " -e 's/\"model\":\"%s\"/\"model\":\"%s\"/g' -e 's/\"%s\":{/\"%s\":{/g'", alias, model, alias, model)
	}
	path := filepath.Join(h.Root, "alias-claude", "claude")
	h.WriteExecutable(path, []byte(fmt.Sprintf("#!/usr/bin/env bash\n%q \"$@\" | sed -u%s\nexit \"${PIPESTATUS[0]}\"\n", h.Fakeclaude, edits.String())))
	for i, kv := range h.Env {
		if strings.HasPrefix(kv, "WAVE_CLAUDE=") {
			h.Env[i] = "WAVE_CLAUDE=" + path
		}
	}
}

// TestE2EV230ModelsByProject: the project sets opus/high for every use and sonnet/low for integrations, over
// the machine's fable/medium. A plan that names no model gets the project's, but for the row with its own; a
// plan with a "# model:" header gets the header's, and still the project's effort.
func TestE2EV230ModelsByProject(t *testing.T) {
	fullSet(t)
	t.Parallel()
	type want struct{ asked, effort, modelFrom, effortFrom, note string }
	row := want{"claude-sonnet-5", "high", core.FromRow, core.FromProject, "from the package's row"}
	for _, c := range []struct {
		name, header string
		want         map[string]want // by package id; batch-1 is the integration
	}{
		{"no header", "", map[string]want{
			"1.1":     {"opus", "high", core.FromProject, core.FromProject, "asked for opus, from the project's setting"},
			"1.2":     row,
			"batch-1": {"sonnet", "low", core.FromProject, core.FromProject, "asked for sonnet, from the project's setting"},
		}},
		{"header", "# model: haiku\n", map[string]want{
			"1.1":     {"haiku", "high", core.FromPlan, core.FromProject, "asked for haiku, from the plan's header"},
			"1.2":     row,
			"batch-1": {"haiku", "low", core.FromPlan, core.FromProject, "asked for haiku, from the plan's header"},
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := New(t)
			resolveAliases(h)
			repo := h.Git("rev-parse", "--show-toplevel")
			h.EditConfig("[run]\n", fmt.Sprintf("[models]\nby_repo = [%q, %q]\n\n[run]\nmodel = \"fable\"\neffort = \"medium\"\n",
				repo+":all=opus/high", repo+":integration=sonnet/low"))
			h.SetPlan([][]string{{"1.1", "1.2"}})
			tsv := "# prefix: " + Prefix + "\n# title: e2e test plan\n# base: " + Base + "\n# stack: no\n" + c.header +
				"# batch: 1.1 1.2\n# package\ttickets\ttitle\thold\tmodel\n" +
				"1.1\t-\tPackage 1.1\t\t-\n1.2\t-\tPackage 1.2\t\tclaude-sonnet-5\n"
			if err := os.WriteFile(filepath.Join(h.Repo, Plan, "RUN.tsv"), []byte(tsv), 0o644); err != nil {
				t.Fatal(err)
			}
			h.Git("commit", "-q", "-am", "e2e: models")
			mustRun(t, h, 0, "run", Plan, "--all")
			st, evs := state(t, h)
			if st.Status != core.RunFinished {
				t.Fatalf("run %s (%s), want finished\n%s", st.Status, st.Reason, dump(t, h))
			}
			base := h.Serve()
			for id, w := range c.want {
				ran, asked := w.asked, "" // what the event says: Asked only when it is not the model that ran
				if m := aliasModels[w.asked]; m != "" {
					ran, asked = m, w.asked
				}

				script := id
				if id == "batch-1" {
					script = "integrate-1"
				}
				calls := callsOf(h, script)
				if len(calls) != 1 || calls[0].Model != w.asked || calls[0].Effort != w.effort {
					t.Errorf("%s: calls %+v, want one with --model %s --effort %s", id, calls, w.asked, w.effort)
				}

				n := 0
				for _, e := range evs {
					if e.Type != core.EvSessionStarted || string(e.Pkg) != id {
						continue
					}
					n++
					var d core.SessionStartedData
					if err := e.Decode(&d); err != nil {
						t.Fatal(err)
					}
					if d.Model != ran || d.Asked != asked || d.ModelFrom != w.modelFrom || d.Effort != w.effort || d.EffortFrom != w.effortFrom {
						t.Errorf("%s: session.started has model %q (asked %q, from %q), effort %q (from %q), want %+v and model %q",
							id, d.Model, d.Asked, d.ModelFrom, d.Effort, d.EffortFrom, w, ran)
					}
					if i := slices.Index(d.Argv, "--model"); i < 0 || i+1 >= len(d.Argv) || d.Argv[i+1] != w.asked {
						t.Errorf("%s: session.started has argv %q, want --model %s", id, d.Argv, w.asked)
					}
				}
				if n != 1 {
					t.Errorf("%s: %d session.started events, want 1", id, n)
				}

				code, _, body := Get(t, base+"/runs/"+st.ID+"/"+id)
				line := `<dd class="model">` + ran + ` <small class="why">` + w.note + `</small></dd>`
				if code != 200 || !strings.Contains(html.UnescapeString(body), line) {
					t.Errorf("%s: the page (status %d) lacks %q", id, code, line)
				}
			}
		})
	}
}
