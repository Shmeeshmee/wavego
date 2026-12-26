package check

import (
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// A supervisor starts sessions that get a signal when the thread that started them ends (Pdeathsig), and runs the
// checks of its merges niced: these must end no thread.
func TestStartNicedEndsNoThread(t *testing.T) {
	child := exec.Command("sleep", "60")
	child.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- child.Wait() }()
	for range 100 {
		c := exec.Command("true")
		if _, err := startNiced(c, 1); err != nil {
			t.Fatal(err)
		}
		if err := c.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case err := <-ended:
		t.Fatalf("the child of another thread ended with the niced starts: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	_ = child.Process.Kill()
	<-ended
}
