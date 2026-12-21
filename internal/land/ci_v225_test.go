package land

import (
	"reflect"
	"strings"
	"testing"
)

// TestV225FirstFailuresGoLog: a Go test log with a nested --- FAIL gives the failure lines in order, each
// once, without their indentation.
func TestV225FirstFailuresGoLog(t *testing.T) {
	log := strings.Join([]string{
		"=== RUN   TestOuter",
		"=== RUN   TestOuter/inner",
		"    outer_test.go:12: got 1, want 2",
		"--- FAIL: TestOuter (0.01s)",
		"    --- FAIL: TestOuter/inner (0.00s)",
		"FAIL",
		"FAIL\tgithub.com/example/mod/pkg\t0.123s",
		"FAILED to do something else",
		"ok  \tgithub.com/example/mod/other\t0.050s",
		"FAIL",
	}, "\n")
	want := []string{
		"--- FAIL: TestOuter (0.01s)",
		"--- FAIL: TestOuter/inner (0.00s)",
		"FAIL",
		"FAIL\tgithub.com/example/mod/pkg\t0.123s",
	}
	if got := FirstFailures(log, 10); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if got := FirstFailures(log, 2); !reflect.DeepEqual(got, want[:2]) {
		t.Errorf("max 2: %q", got)
	}
	if got := FirstFailures(log, 0); got != nil {
		t.Errorf("max 0: %q", got)
	}
}

// TestV225FirstFailuresActionsLog: the job, step and timestamp of gh run view --log-failed are dropped; a
// panic line counts.
func TestV225FirstFailuresActionsLog(t *testing.T) {
	log := "test\tRun tests\t2026-12-21T08:00:00.1234567Z === RUN   TestA\r\n" +
		"test\tRun tests\t2026-12-21T08:00:01.0000000Z panic: runtime error: index out of range [3] with length 3\r\n" +
		"test\tRun tests\t2026-12-21T08:00:01.1000000Z     --- FAIL: TestA/sub (0.00s)\r\n" +
		"test\tRun tests\t2026-12-21T08:00:02.0000000Z\r\n" +
		"test\tRun tests\t2026-12-21T08:00:03.0000000Z ##[error]Process completed with exit code 1.\r\n"
	want := []string{"panic: runtime error: index out of range [3] with length 3", "--- FAIL: TestA/sub (0.00s)"}
	if got := FirstFailures(log, 10); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	if got := FirstFailures("all good\nok", 10); len(got) != 0 {
		t.Errorf("a passing log: %q", got)
	}
}
