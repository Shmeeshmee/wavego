package core

import (
	"context"
	"errors"
	"fmt"
)

// ErrNotImplemented is returned by every stub until its package replaces it.
var ErrNotImplemented = errors.New("not implemented yet in this build of wavego; use the shell script wave until it is")

// ErrStopped means a package or an integration failed and the run stopped; resume it after a fix.
var ErrStopped = errors.New("run stopped: a package or integration failed; see `wavego report`, fix, then `wavego resume`")

// ErrReportUnreadable means a package's report was found but no STATUS could be read from it, however it is
// wrapped (v2.5 SPEC U7).
var ErrReportUnreadable = errors.New("the report has no STATUS line that can be read")

// ErrInterrupted means the run was interrupted by a signal or `wavego stop`; continue it with `wavego resume`.
var ErrInterrupted = errors.New("run interrupted; continue it with `wavego resume`")

// The exit codes of the binary (INTERFACES §8).
const (
	ExitOK          = 0   // finished
	ExitStopped     = 1   // a package or integration failed, or another error
	ExitUsage       = 2   // usage or precondition
	ExitInterrupted = 130 // interrupted
)

// UsageError marks an error in the command line or a failed precondition (exit 2).
type UsageError struct{ Err error }

// Error returns the wrapped message.
func (e *UsageError) Error() string { return e.Err.Error() }

// Unwrap returns the wrapped error.
func (e *UsageError) Unwrap() error { return e.Err }

// UsageErr wraps err as a usage or precondition error; nil stays nil.
func UsageErr(err error) error {
	if err == nil {
		return nil
	}
	return &UsageError{Err: err}
}

// ExitError ends the binary with a given exit code, such as the exit status of the command `wavego check` ran.
// A nil Err prints nothing.
type ExitError struct {
	Code int
	Err  error
}

// Error returns the wrapped message, or the code.
func (e *ExitError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit status %d", e.Code)
	}
	return e.Err.Error()
}

// Unwrap returns the wrapped error.
func (e *ExitError) Unwrap() error { return e.Err }

// ExitCode maps an error returned by a command to the binary's exit code.
func ExitCode(err error) int {
	var ue *UsageError
	var xe *ExitError
	switch {
	case err == nil:
		return ExitOK
	case errors.As(err, &xe):
		return xe.Code
	case errors.As(err, &ue):
		return ExitUsage
	case errors.Is(err, ErrInterrupted), errors.Is(err, context.Canceled):
		return ExitInterrupted
	default:
		return ExitStopped
	}
}
