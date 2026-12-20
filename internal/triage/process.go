package triage

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// stopGrace is how long the session has between SIGTERM and SIGKILL once its context ends.
const stopGrace = 10 * time.Second

// stderrMax is how much of the session's standard error Process keeps: the tail.
const stderrMax = 64 << 10

// Process is the Exec of production: it starts argv with stdin closed in its own process group, reads its
// standard output line by line, and when ctx ends sends the group SIGTERM, then SIGKILL after a grace.
func Process(ctx context.Context, dir string, argv, env []string, line func([]byte)) (int, string, error) {
	if len(argv) == 0 {
		return -1, "", errors.New("triage: no command to run")
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Stdin = nil
	cmd.Env = append(os.Environ(), env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	var stderr tailBuffer
	cmd.Stderr = &stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		return -1, "", err
	}
	if err := cmd.Start(); err != nil {
		return -1, "", err
	}
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
			select {
			case <-time.After(stopGrace):
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			case <-stopped:
			}
		case <-stopped:
		}
	}()
	br := bufio.NewReaderSize(out, 64<<10)
	for {
		l, rerr := br.ReadBytes('\n')
		if len(strings.TrimSpace(string(l))) > 0 {
			line(l)
		}
		if rerr != nil {
			if !errors.Is(rerr, io.EOF) {
				_, _ = io.Copy(io.Discard, br)
			}
			break
		}
	}
	werr := cmd.Wait()
	close(stopped)
	var ee *exec.ExitError
	if errors.As(werr, &ee) {
		return ee.ExitCode(), stderr.String(), nil
	}
	if werr != nil {
		return -1, stderr.String(), werr
	}
	return 0, stderr.String(), nil
}

// tailBuffer keeps the last stderrMax bytes written to it.
type tailBuffer struct{ b []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > stderrMax {
		t.b = append([]byte(nil), t.b[len(t.b)-stderrMax:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.b) }
