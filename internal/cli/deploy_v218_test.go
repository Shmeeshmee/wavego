package cli

import (
	"strings"
	"testing"
)

// TestDeployCommandStub: wavego deploy exists with --commit and --detach, hidden until it is built and
// documented, and says it is not built yet.
func TestDeployCommandStub(t *testing.T) {
	cmd, _, err := NewRoot("test").Find([]string{"deploy"})
	if err != nil || cmd.Name() != "deploy" {
		t.Fatalf("%v %v", cmd, err)
	}
	if !cmd.Hidden || cmd.Flags().Lookup("commit") == nil || cmd.Flags().Lookup("detach") == nil {
		t.Errorf("hidden %v, flags %v", cmd.Hidden, cmd.Flags())
	}
	_, errOut, code := run(t, "deploy", "--commit", "abc")
	if code == 0 || !strings.Contains(errOut, "not built yet") {
		t.Errorf("code %d: %q", code, errOut)
	}
	if _, errOut, code := run(t, "deploy", "extra"); code == 0 || errOut == "" {
		t.Errorf("an argument: code %d %q", code, errOut)
	}
}
