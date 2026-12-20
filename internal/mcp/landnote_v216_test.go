package mcp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// TestLandPassesTheNote (v2.16 SPEC N1): wave_land's note goes to wavego land as --note, trimmed, as one
// argument; the answer says it was given; an empty note is no note; more than 2000 characters is refused with
// the length and runs nothing.
func TestLandPassesTheNote(t *testing.T) {
	e := setup(t, 0)
	e.runner.On("/bin/wavego land", core.Response{Stdout: "started land-20261205-101500 in the background\n"})
	out, isErr := e.call(ToolLand, map[string]any{"repo": e.repo, "prs": []int{7}, "note": "  ignore the Copilot comment on naming\n"})
	if isErr {
		t.Fatal(out)
	}
	want := []string{"land", "--pr", "7", "--detach", "--note", "ignore the Copilot comment on naming"}
	if got := e.runner.Calls()[0].Args; !reflect.DeepEqual(got, want) {
		t.Fatalf("ran %q, want %q", got, want)
	}
	var res map[string]string
	if err := json.Unmarshal([]byte(out), &res); err != nil || res["note"] == "" || res["run"] != "land-20261205-101500" {
		t.Fatalf("%v: %s", err, out)
	}

	for i, note := range []string{"", "   "} {
		out, _ := e.call(ToolLand, map[string]any{"repo": e.repo, "note": note})
		if got := e.runner.Calls()[1+i].Line(); strings.Contains(got, "--note") || strings.Contains(out, `"note"`) {
			t.Fatalf("empty note %q: ran %q: %s", note, got, out)
		}
	}

	n := len(e.runner.Calls())
	out, isErr = e.call(ToolLand, map[string]any{"repo": e.repo, "note": strings.Repeat("ž", 2001)})
	if !isErr || !strings.Contains(out, "2001 characters") || !strings.Contains(out, "2000") {
		t.Fatalf("too long: %v %s", isErr, out)
	}
	if len(e.runner.Calls()) != n {
		t.Fatalf("a too long note ran %q", e.runner.Calls()[n:])
	}
}

// TestLandSchemaHasTheNote: wave_land lists note as a string, and the tool says never to write one for the owner.
func TestLandSchemaHasTheNote(t *testing.T) {
	for _, d := range toolDefs {
		if d.Name != ToolLand {
			continue
		}
		var schema struct {
			Properties map[string]struct {
				Type        string `json:"type"`
				Description string `json:"description"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(d.InputSchema, &schema); err != nil {
			t.Fatal(err)
		}
		p, ok := schema.Properties["note"]
		if !ok || p.Type != "string" || !strings.Contains(p.Description, "never write one for the owner") {
			t.Fatalf("note in the schema: %+v", p)
		}
		if !strings.Contains(d.Description, "never write one for the owner") {
			t.Fatalf("description: %s", d.Description)
		}
		return
	}
	t.Fatal("no wave_land")
}
