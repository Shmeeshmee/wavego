//go:build !linux && !darwin

package term

import "os"

// IsTerminal reports whether f is a terminal; never on this system, so watch prints snapshots.
func IsTerminal(*os.File) bool { return false }

// Size returns 80 by 24: the size of a terminal is not learned on this system.
func Size(*os.File) (cols, rows int) { return DefaultCols, DefaultRows }

// Raw changes nothing on this system; restore does nothing.
func Raw(*os.File) (restore func(), err error) { return func() {}, nil }
