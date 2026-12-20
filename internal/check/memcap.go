package check

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/mem"
	"github.com/Shmeeshmee/wavego/internal/session"
)

// MemEnv is the environment variable that gives a check's memory cap when the flag does not (SPEC v2.7 §1).
const MemEnv = "WAVEGO_CHECK_MEM"

// MemLimit returns the memory cap of a check in bytes, 0 for none: the flag when it is set, else env (the
// value of WAVEGO_CHECK_MEM) when it is not empty, else cfg (check.memory). A flag that does not read is an
// error; a variable that does not read gives a warning and cfg.
func MemLimit(flag string, flagSet bool, env string, cfg int64) (limit int64, warning string, err error) {
	if flagSet {
		v, err := config.ParseCheckMemory(flag)
		if err != nil {
			return 0, "", fmt.Errorf("--mem %q: %w", flag, err)
		}
		return v, "", nil
	}
	if strings.TrimSpace(env) != "" {
		v, err := config.ParseCheckMemory(env)
		if err == nil {
			return v, "", nil
		}
		warning = fmt.Sprintf("wavego check: warning: %s=%q: %v; the check uses check.memory (%s)", MemEnv, env, err,
			config.FormatCheckMemory(cfg))
	}
	return cfg, warning, nil
}

// scopeRunner makes the systemd user scope a capped check runs in and reads how it ended. It is a variable
// so tests fake it.
type scopeRunner struct {
	// check says whether a memory-capped user scope can be made here, and if not, why.
	check func() (bool, string)
	// argv wraps argv to run in the scope named unit with the memory limit.
	argv func(unit string, limit int64, argv []string) []string
	// result returns the unit's result after its command ended ("oom-kill" when the kernel killed it for
	// memory) and clears a failed unit away.
	result func(unit string) string
}

var scopes = scopeRunner{check: scopeCheck, argv: scopeArgv, result: scopeResult}

// scopeCheck is session.ScopeCheck on Linux; other systems have no systemd scopes.
func scopeCheck() (bool, string) {
	if runtime.GOOS != "linux" {
		return false, "not Linux"
	}
	return session.ScopeCheck()
}

// scopeArgv runs argv in its own transient user scope with MemoryMax and no swap. The unit is not collected
// at once, so its result can be read after the command ended.
func scopeArgv(unit string, limit int64, argv []string) []string {
	out := []string{"systemd-run", "--user", "--scope", "--quiet", "--unit=" + unit,
		"-p", "MemoryMax=" + strconv.FormatInt(limit, 10), "-p", "MemorySwapMax=0", "--"}
	return append(out, argv...)
}

// scopeResult reads the Result of unit with systemctl, waiting up to two seconds while the unit is still
// stopping, then resets a failed unit so it does not stay listed.
func scopeResult(unit string) string {
	env := mem.SessionEnv(os.Environ())
	systemctl := func(args ...string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, args...)...)
		cmd.Env = env
		out, _ := cmd.Output()
		return string(out)
	}
	result := ""
	for deadline := time.Now().Add(2 * time.Second); ; {
		state, res := "", ""
		for _, l := range strings.Split(systemctl("show", "-p", "ActiveState", "-p", "Result", unit), "\n") {
			if v, ok := strings.CutPrefix(l, "ActiveState="); ok {
				state = v
			} else if v, ok := strings.CutPrefix(l, "Result="); ok {
				res = v
			}
		}
		result = res
		if (state != "active" && state != "deactivating") || !time.Now().Before(deadline) {
			if state == "failed" {
				systemctl("reset-failed", unit)
			}
			return result
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// scopeUnit returns a unit name no other check uses.
func scopeUnit() string {
	return fmt.Sprintf("wavego-check-%d-%d.scope", os.Getpid(), time.Now().UnixNano())
}

// oomLine is the status line of a check killed at its memory cap (SPEC v2.7 §1 C4).
func oomLine(name string, limit, secs int64) string {
	return fmt.Sprintf("FAIL %s: killed by the memory cap of %s after %ds; the command used more memory than that. "+
		"Run the failing test alone to find it, or raise the cap with --mem.", name, config.FormatSize(limit), secs)
}
