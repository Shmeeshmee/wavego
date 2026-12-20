package brief

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/plan"
)

func TestIntegratePromptReadsPlanFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "v1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	text, builtin, err := IntegratePrompt(plan.Dir(dir), 1)
	if err != nil || !builtin || text != BuiltinIntegrate() || text == "" {
		t.Fatalf("no INTEGRATE.md should give the built-in prompt: %v %v", builtin, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "INTEGRATE.md"), []byte("Integrate {{BATCH}}.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	text, builtin, err = IntegratePrompt(plan.Dir(dir), 1)
	if err != nil || builtin || text != "Integrate {{BATCH}}.\n" {
		t.Fatalf("%q %v %v", text, builtin, err)
	}
}

// TestWithCheckout (v2.11 SPEC R4): the run checkout is named in the header, before the run folder, as the
// folder to work in; the built-in prompt sends the session there and no longer to the main checkout.
func TestWithCheckout(t *testing.T) {
	head := "# wavego: integration of batch 1\n\nThese paths count.\n\n- Run folder: `/runs/r1`\n"
	got := WithCheckout(head, "/src/app-px-run")
	want := "# wavego: integration of batch 1\n\nThese paths count.\n\n" +
		"- Run checkout, the folder to work in (on the feature branch): `/src/app-px-run`\n- Run folder: `/runs/r1`\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := WithCheckout("Integrate.\n", "/w"); !strings.HasPrefix(got, "- Run checkout, the folder to work in") ||
		!strings.HasSuffix(got, "\n\nIntegrate.\n") {
		t.Errorf("without a run folder line: %q", got)
	}
	if got := WithCheckout(head, ""); got != head {
		t.Errorf("an empty folder changed the prompt: %q", got)
	}
	b := BuiltinIntegrate()
	if strings.Contains(b, "main checkout") || !strings.Contains(b, "run checkout") {
		t.Errorf("the built-in prompt does not send the session to the run checkout:\n%s", b)
	}
}
