package shot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// run runs the browser in a process group of its own and waits for it. When ctx is done, and also once the
// browser has ended, the whole group is killed: a browser leaves helpers behind.
func run(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	var errb bytes.Buffer
	cmd.Stderr = &errb
	group := func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.Cancel = group
	cmd.WaitDelay = 2 * time.Second // a helper may hold standard error open
	if err := cmd.Start(); err != nil {
		return err
	}
	err := cmd.Wait()
	_ = group()
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return nil
	}
	if line := lastLine(errb.String()); line != "" {
		return fmt.Errorf("%w: %s", err, line)
	}
	return err
}

// lastLine returns the last line of s that is not blank, cut to 200 characters.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	r := []rune(strings.TrimSpace(lines[len(lines)-1]))
	if len(r) > 200 {
		r = append(r[:200], '…')
	}
	return string(r)
}
