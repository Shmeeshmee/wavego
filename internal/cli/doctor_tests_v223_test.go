package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/testrun"
)

// writeTests writes the repository's .wavego/TESTS.md.
func writeTests(t *testing.T, root, text string) {
	t.Helper()
	p := filepath.Join(root, testrun.FileName)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestDoctorTests: no tests line without a TESTS.md; an ok line with its areas for a good one; a warning with
// each problem, never a credential value, for a broken one.
func TestDoctorTests(t *testing.T) {
	env, _ := okEnv(t)
	for _, l := range doctor(env) {
		if l.Item == "tests" {
			t.Fatalf("without a TESTS.md doctor has a tests line: %+v", l)
		}
	}

	writeTests(t, env.Dir, "staging: https://staging.example.test\nbrowser: npx playwright\naccounts: APP_USER, APP_PASSWORD\n"+
		"## api\nkind: api\n## ui\nkind: browser\n")
	l := lineOf(t, doctor(env), "tests")
	for _, want := range []string{".wavego/TESTS.md: 1 api and 1 browser area(s), 2 account variable(s)", "staging https://staging.example.test",
		"after every staging deploy"} {
		if l.Level != levelOK || !strings.Contains(l.Text, want) {
			t.Errorf("good file: %+v lacks %q", l, want)
		}
	}

	writeTests(t, env.Dir, "staging: https://staging.example.test\ncolour: blue\naccounts: password: hunter2\n## ui\nkind: browser\n## x\nflows\n")
	l = lineOf(t, doctor(env), "tests")
	for _, want := range []string{"problem(s)", `unknown key "colour"`, "looks like a credential value", "no browser: command",
		`the area "x" has no kind`, "wavego test --check"} {
		if l.Level != levelWarning || !strings.Contains(l.Text, want) {
			t.Errorf("broken file: %+v lacks %q", l, want)
		}
	}
	if strings.Contains(l.Text, "hunter2") {
		t.Errorf("the line repeats a credential: %s", l.Text)
	}
}
