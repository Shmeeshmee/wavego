package mcp

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// The tool schemas checked against their inputs (v2.5 SPEC §5): the properties of every tool's input schema
// are the json names of the struct its handler decodes into, no more and no less, with matching types.

// toolInputs is the struct each tool's handler decodes its arguments into (server.call).
var toolInputs = map[string]any{
	ToolProjects: ProjectsIn{},
	ToolStart:    StartIn{},
	ToolPlan:     PlanIn{},
	ToolStatus:   StatusIn{},
	ToolReport:   ReportIn{},
	ToolStop:     StopIn{},
	ToolResume:   ResumeIn{},
	ToolQueue:    QueueIn{},
	ToolLand:     LandIn{},
	ToolAnswer:   AnswerIn{},
	ToolFlow:     FlowIn{},
	ToolSync:     SyncIn{},
	ToolTickets:  TicketsIn{},
	ToolTest:     TestIn{},
	ToolLook:     LookIn{},
	ToolTidy:     TidyIn{},
	ToolProgress: ProgressIn{},
}

// schemaProp is the part of a property of an input schema the check reads.
type schemaProp struct {
	Type  string      `json:"type"`
	Items *schemaProp `json:"items"`
}

// jsonType is the JSON schema type of a Go type, "array of <items>" for a slice.
func jsonType(t reflect.Type) string {
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Bool:
		return "boolean"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "integer"
	case reflect.Float32, reflect.Float64:
		return "number"
	case reflect.Slice, reflect.Array:
		return "array of " + jsonType(t.Elem())
	case reflect.Map, reflect.Struct:
		return "object"
	case reflect.Pointer:
		return jsonType(t.Elem())
	}
	return t.Kind().String()
}

// propType is the type a schema property declares, in the words of jsonType.
func propType(p schemaProp) string {
	if p.Type == "array" && p.Items != nil {
		return "array of " + propType(*p.Items)
	}
	return p.Type
}

// structProps are the json names of in's fields with their types.
func structProps(in any) map[string]string {
	out := map[string]string{}
	t := reflect.TypeOf(in)
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out[name] = jsonType(f.Type)
	}
	return out
}

// schemaDiff compares a tool's input schema with the struct its handler decodes into; "" when they agree,
// else both lists and what differs.
func schemaDiff(schema json.RawMessage, in any) string {
	var s struct {
		Type       string                `json:"type"`
		Properties map[string]schemaProp `json:"properties"`
		Required   []string              `json:"required"`
	}
	if err := json.Unmarshal(schema, &s); err != nil {
		return "the schema is not JSON: " + err.Error()
	}
	want := structProps(in)
	got := map[string]string{}
	for name, p := range s.Properties {
		got[name] = propType(p)
	}
	var diffs []string
	if s.Type != "object" {
		diffs = append(diffs, fmt.Sprintf("the schema's type is %q, not object", s.Type))
	}
	for name, typ := range want {
		if g, ok := got[name]; !ok {
			diffs = append(diffs, "missing in the schema: "+name)
		} else if g != typ {
			diffs = append(diffs, fmt.Sprintf("%s is %s in the schema, %s in the struct", name, g, typ))
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			diffs = append(diffs, "extra in the schema: "+name)
		}
	}
	for _, name := range s.Required {
		if _, ok := want[name]; !ok {
			diffs = append(diffs, "required but not in the struct: "+name)
		}
	}
	if len(diffs) == 0 {
		return ""
	}
	slices.Sort(diffs)
	return fmt.Sprintf("%s\n  schema: %s\n  struct: %s", strings.Join(diffs, "; "), list(got), list(want))
}

// list is the names and types of a property map, sorted by name.
func list(m map[string]string) string {
	var l []string
	for name, typ := range m {
		l = append(l, name+" "+typ)
	}
	slices.Sort(l)
	return strings.Join(l, ", ")
}

// TestToolSchemas walks every tool of wavego mcp and checks its input schema against its input struct.
func TestToolSchemas(t *testing.T) {
	var names []string
	for _, d := range toolDefs {
		names = append(names, d.Name)
		in, ok := toolInputs[d.Name]
		if !ok {
			t.Errorf("%s: no input struct known to the test; add it to toolInputs", d.Name)
			continue
		}
		if diff := schemaDiff(d.InputSchema, in); diff != "" {
			t.Errorf("%s: the input schema differs from %T: %s", d.Name, in, diff)
		}
	}
	if !slices.Equal(names, Tools) {
		t.Errorf("tools/list gives %v, Tools is %v", names, Tools)
	}
	if len(toolInputs) != len(Tools) {
		t.Errorf("toolInputs has %d tools, Tools %d", len(toolInputs), len(Tools))
	}
}

// TestToolSchemaDiff shows the check failing, with both lists, on a broken copy of a schema: a property
// missing, a property extra, a type wrong.
func TestToolSchemaDiff(t *testing.T) {
	type in struct {
		Run  string   `json:"run"`
		Now  bool     `json:"now,omitempty"`
		Pkgs []string `json:"pkgs,omitempty"`
		Max  int      `json:"max,omitempty"`
	}
	good := `{"type":"object","properties":{"run":{"type":"string"},"now":{"type":"boolean"},` +
		`"pkgs":{"type":"array","items":{"type":"string"}},"max":{"type":"integer"}},"required":["run"]}`
	if d := schemaDiff(json.RawMessage(good), in{}); d != "" {
		t.Fatalf("a matching schema differs: %s", d)
	}
	for _, c := range []struct{ name, schema, want string }{
		{"missing", `{"type":"object","properties":{"run":{"type":"string"},"now":{"type":"boolean"},` +
			`"pkgs":{"type":"array","items":{"type":"string"}}}}`, "missing in the schema: max"},
		{"extra", strings.Replace(good, `"max":{"type":"integer"}`, `"max":{"type":"integer"},"full":{"type":"boolean"}`, 1),
			"extra in the schema: full"},
		{"type", strings.Replace(good, `"now":{"type":"boolean"}`, `"now":{"type":"string"}`, 1),
			"now is string in the schema, boolean in the struct"},
		{"items", strings.Replace(good, `"items":{"type":"string"}`, `"items":{"type":"integer"}`, 1),
			"pkgs is array of integer in the schema, array of string in the struct"},
		{"required", strings.Replace(good, `"required":["run"]`, `"required":["run","plan"]`, 1),
			"required but not in the struct: plan"},
	} {
		d := schemaDiff(json.RawMessage(c.schema), in{})
		if !strings.Contains(d, c.want) || !strings.Contains(d, "schema: ") || !strings.Contains(d, "struct: max integer, now boolean, pkgs array of string, run string") {
			t.Errorf("%s: got %q, want it to contain %q and both lists", c.name, d, c.want)
		}
	}
}
