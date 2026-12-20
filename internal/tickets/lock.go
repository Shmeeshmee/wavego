package tickets

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// PollLockFile is the lock file under $WAVEGO_HOME that keeps two polls from running at once (SPEC P2).
const PollLockFile = "tickets-poll.lock"

// ErrPollRunning is what LockPoll returns while another poll holds the lock.
var ErrPollRunning = errors.New("another poll is running")

// LockPoll takes the machine's poll lock without waiting: ErrPollRunning when another poll holds it. The lock
// goes with the process, so a poll that crashes leaves none behind; release gives it back.
func LockPoll(home string) (release func(), err error) {
	if err := os.MkdirAll(home, 0o755); err != nil {
		return nil, fmt.Errorf("tickets: lock the poll: %w", err)
	}
	p := filepath.Join(home, PollLockFile)
	f, err := os.OpenFile(p, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, fmt.Errorf("tickets: lock the poll: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrPollRunning
		}
		return nil, fmt.Errorf("tickets: lock the poll %s: %w", p, err)
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}
