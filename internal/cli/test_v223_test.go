package cli

import (
	"reflect"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/testrun"
)

// TestTestCommand: wavego test takes --local or --staging, --area again and again, --commit and --detach, no
// argument, and hands them to the test run; --check goes to the check.
func TestTestCommand(t *testing.T) {
	cmd, _, err := NewRoot("test").Find([]string{"test"})
	if err != nil || cmd.Name() != "test" {
		t.Fatalf("%v %v", cmd, err)
	}
	for _, f := range []string{"local", "staging", "area", "commit", "detach", "check"} {
		if cmd.Flags().Lookup(f) == nil {
			t.Errorf("no --%s", f)
		}
	}
	var got []testrun.Options
	checked := 0
	oldStart, oldCheck := startTest, checkTests
	startTest = func(_ *cobra.Command, o testrun.Options) error { got = append(got, o); return nil }
	checkTests = func(*cobra.Command) error { checked++; return nil }
	t.Cleanup(func() { startTest, checkTests = oldStart, oldCheck })
	for _, args := range [][]string{
		{"test", "--local", "--area", "auth", "--area", " ", "--area", " api ", "--commit", " abc ", "--detach"},
		{"test", "--staging"},
		{"test"},
		{"test", "--check"},
	} {
		if _, errOut, code := run(t, args...); code != 0 {
			t.Fatalf("%v: code %d: %q", args, code, errOut)
		}
	}
	want := []testrun.Options{
		{Where: testrun.WhereLocal, Areas: []string{"auth", "api"}, Commit: "abc", Detach: true},
		{Where: testrun.WhereStaging},
		{},
	}
	if !reflect.DeepEqual(got, want) || checked != 1 {
		t.Errorf("options %+v, want %+v; checked %d", got, want, checked)
	}
	for _, args := range [][]string{{"test", "--local", "--staging"}, {"test", "extra"}} {
		if _, errOut, code := run(t, args...); code == 0 || errOut == "" {
			t.Errorf("%v: code %d %q", args, code, errOut)
		}
	}
}

// TestTestCommandStub: until the test run is built, wavego test says so and fails.
func TestTestCommandStub(t *testing.T) {
	if _, errOut, code := run(t, "test", "--staging"); code == 0 || errOut == "" {
		t.Errorf("code %d %q", code, errOut)
	}
}
