package cli

import (
	"strings"
	"testing"
)

// TestFlowAndSyncRegistered: flow (with its subcommands) and sync are commands shown in --help, and the root
// takes the hidden --_flow flag.
func TestFlowAndSyncRegistered(t *testing.T) {
	root := NewRoot("test")
	subs := map[string]bool{}
	for _, c := range root.Commands() {
		switch c.Name() {
		case "flow":
			for _, s := range c.Commands() {
				subs[s.Name()] = true
			}
			if c.Hidden {
				t.Error("flow is hidden from --help")
			}
		case "sync":
			subs["sync"] = true
			if c.Hidden {
				t.Error("sync is hidden from --help")
			}
			if c.Flags().Lookup("branch") == nil {
				t.Error("sync has no --branch")
			}
		}
	}
	for _, want := range []string{"create", "status", "list", "stop", "resume", "answer", "sync"} {
		if !subs[want] {
			t.Errorf("no %s", want)
		}
	}
	f := root.Flags().Lookup("_flow")
	if f == nil || !f.Hidden {
		t.Fatalf("--_flow: %+v", f)
	}
	newFakeFlowCLI(t)
	var out strings.Builder
	root.SetOut(&out)
	root.SetArgs([]string{"flow", "list", "--all"})
	if err := root.Execute(); err != nil || !strings.Contains(out.String(), "no flows") {
		t.Fatalf("flow list: %v %s", err, out.String())
	}
}
