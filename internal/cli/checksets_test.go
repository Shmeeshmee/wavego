package cli

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// makeDryRun returns the commands `make -n <args>` would run in the repository, one per line.
func makeDryRun(t *testing.T, args ...string) []string {
	t.Helper()
	cmd := exec.Command("make", append([]string{"-n"}, args...)...)
	cmd.Dir = repoRoot(t)
	// Under `make check PKG=...` the outer make hands PKG down, in MAKEFLAGS and in the environment; drop it so the
	// dry run sees the Makefile's own defaults.
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); k != "MAKEFLAGS" && k != "MFLAGS" && k != "MAKELEVEL" && k != "PKG" {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

// goCommands returns the go commands of a dry run, from "go" on, such as "go test -short ./...".
func goCommands(lines []string) []string {
	var out []string
	for _, l := range lines {
		if i := strings.Index(l, " go "); i >= 0 {
			out = append(out, strings.TrimSpace(l[i:]))
		}
	}
	return out
}

// TestMakeCheckSets: `make check` is the fast set (gofmt, go vet, go test -short) and `make check-full` the full
// set (gofmt, go vet, go test); neither has a separate build step, and both take PKG= (SPEC §2).
func TestMakeCheckSets(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make is not on PATH")
	}
	for _, c := range []struct {
		args     []string
		gofmtDir string
		want     []string
	}{
		{[]string{"check"}, "gofmt -l .", []string{"go vet ./...", "go test -short ./..."}},
		{[]string{"check", "PKG=./internal/plan/..."}, "gofmt -l ./internal/plan",
			[]string{"go vet ./internal/plan/...", "go test -short ./internal/plan/..."}},
		{[]string{"check-full"}, "gofmt -l .", []string{"go vet ./...", "go test ./..."}},
		{[]string{"check-full", "PKG=./internal/plan/..."}, "gofmt -l ./internal/plan",
			[]string{"go vet ./internal/plan/...", "go test ./internal/plan/..."}},
	} {
		name := "make " + strings.Join(c.args, " ")
		lines := makeDryRun(t, c.args...)
		all := strings.Join(lines, "\n")
		if !strings.Contains(all, c.gofmtDir) {
			t.Errorf("%s does not run %q:\n%s", name, c.gofmtDir, all)
		}
		if got := strings.Join(goCommands(lines), "\n"); got != strings.Join(c.want, "\n") {
			t.Errorf("%s runs\n%s\nwant\n%s", name, got, strings.Join(c.want, "\n"))
		}
	}
	// build-check stays for whoever calls it.
	if got := goCommands(makeDryRun(t, "build-check", "PKG=./internal/plan/...")); len(got) != 1 || got[0] != "go build ./internal/plan/..." {
		t.Errorf("make build-check runs %q", got)
	}
}
