// Package nodetest starts node for the Go tests that drive the web scripts (SPEC §2 of v2.7). Only _test.go
// files import it, so nothing of it ships in the binary.
//
// Path finds node: on PATH, then in $NVM_DIR/versions/node/*/bin, then in ~/.nvm/versions/node/*/bin (the
// highest version of each), then in /usr/local/bin and /opt/homebrew/bin. When node is not found the test
// fails with Missing, or skips with it when WAVEGO_SKIP_NODE=1.
//
// Run starts node with --max-old-space-size=256 (the stack size left alone), stops it after 30 seconds, and
// caps it at 1G of memory in a user systemd scope when one can be made: node's assert has used gigabytes
// outside the V8 heap limit, so the scope's cap is the guard that matters.
//
// Scripts compare DOM elements with === inside assert.ok, never with assert.strictEqual or deepStrictEqual on
// an element: a failing one prints the whole circular fake DOM. A test of this package greps the
// repository's test scripts for such a comparison and fails when it finds one.
package nodetest

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/mem"
)

// Missing is why a test fails, or skips with WAVEGO_SKIP_NODE=1, when node is not found.
const Missing = "node not found on PATH or under nvm; install node or set WAVEGO_SKIP_NODE=1 to skip the script tests"

// SkipEnv names the variable that turns a missing node into a skip.
const SkipEnv = "WAVEGO_SKIP_NODE"

// The bounds of every node Run starts.
const (
	HeapMB  = 256
	Timeout = 30 * time.Second
	MemCap  = int64(1 << 30)
)

// fixedDirs are looked in last, after PATH and nvm; a test replaces them.
var fixedDirs = []string{"/usr/local/bin", "/opt/homebrew/bin"}

// Path returns node's path for the test t, and fails or skips t when there is none (N2).
func Path(t testing.TB) string {
	t.Helper()
	if os.Getenv(SkipEnv) == "1" {
		t.Skip(Missing)
	}
	if p := find(); p != "" {
		return p
	}
	t.Fatal(Missing)
	return ""
}

// find returns node's path in the order of N1, or "".
func find() string {
	if p, err := exec.LookPath("node"); err == nil {
		return p
	}
	var roots []string
	if d := os.Getenv("NVM_DIR"); d != "" {
		roots = append(roots, d)
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		roots = append(roots, filepath.Join(h, ".nvm"))
	}
	for _, r := range roots {
		if p := highest(filepath.Join(r, "versions", "node")); p != "" {
			return p
		}
	}
	for _, d := range fixedDirs {
		if p := filepath.Join(d, "node"); executable(p) {
			return p
		}
	}
	return ""
}

// highest returns bin/node of the highest version under dir (folders named like v22.1.0), or "".
func highest(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	best, bestV := "", []int(nil)
	for _, e := range entries {
		v, ok := version(e.Name())
		p := filepath.Join(dir, e.Name(), "bin", "node")
		if !ok || !executable(p) {
			continue
		}
		if bestV == nil || less(bestV, v) {
			best, bestV = p, v
		}
	}
	return best
}

// version parses v22.1.0 into its numbers.
func version(name string) ([]int, bool) {
	s, ok := strings.CutPrefix(name, "v")
	if !ok {
		return nil, false
	}
	var out []int
	for _, part := range strings.Split(s, ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

func less(a, b []int) bool {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return len(a) < len(b)
}

func executable(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir() && st.Mode()&0o111 != 0
}

var scope struct {
	once sync.Once
	ok   bool
}

// scopeOK tells, once per process, whether a user systemd scope with a memory cap starts here.
func scopeOK() bool {
	scope.once.Do(func() {
		if _, err := exec.LookPath("systemd-run"); err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "systemd-run", "--user", "--scope", "--quiet", "-p", "MemoryMax=1G", "true")
		cmd.Env = mem.SessionEnv(os.Environ())
		scope.ok = cmd.Run() == nil
	})
	return scope.ok
}

// argv is the command that runs node with args under the bounds of N3.
func argv(node string, capped bool, args []string) []string {
	cmd := append([]string{node, "--max-old-space-size=" + strconv.Itoa(HeapMB)}, args...)
	if !capped {
		return cmd
	}
	return append([]string{"systemd-run", "--user", "--scope", "--quiet", "--collect",
		"-p", "MemoryMax=" + strconv.FormatInt(MemCap, 10), "-p", "MemorySwapMax=0", "--"}, cmd...)
}

// Run runs node with args in dir ("" for the test's own folder) and returns what it printed on stdout. The
// error, when node fails or runs past Timeout, carries what it printed on stderr. It fails or skips t when
// node is not found.
func Run(t testing.TB, dir string, args ...string) (stdout string, err error) {
	t.Helper()
	return run(Path(t), dir, scopeOK(), args)
}

func run(node, dir string, capped bool, args []string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	a := argv(node, capped, args)
	cmd := exec.CommandContext(ctx, a[0], a[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "NODE_OPTIONS=")
	if capped {
		cmd.Env = mem.SessionEnv(cmd.Env)
	}
	cmd.WaitDelay = 5 * time.Second
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if ctx.Err() != nil {
		return out.String(), fmt.Errorf("node did not finish in %s\n%s", Timeout, tail(errb.String()))
	}
	if err != nil {
		return out.String(), fmt.Errorf("%v\n%s", err, tail(errb.String()))
	}
	return out.String(), nil
}

// tail keeps the last 4000 bytes of s: enough to read a failure, never a whole fake DOM.
func tail(s string) string {
	if len(s) > 4000 {
		return "…" + s[len(s)-4000:]
	}
	return s
}
