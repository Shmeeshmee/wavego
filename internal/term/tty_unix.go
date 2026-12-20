//go:build linux || darwin

package term

import (
	"os"
	"syscall"
	"unsafe"
)

// IsTerminal reports whether f is a terminal.
func IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	_, err := getState(f.Fd())
	return err == nil
}

// Size returns the columns and rows of the terminal f; 80 by 24 when f is not one or its size is unknown.
func Size(f *os.File) (cols, rows int) {
	if f == nil {
		return DefaultCols, DefaultRows
	}
	var ws struct{ Row, Col, X, Y uint16 }
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws))); e != 0 ||
		ws.Col == 0 || ws.Row == 0 {
		return DefaultCols, DefaultRows
	}
	return int(ws.Col), int(ws.Row)
}

// Raw puts the terminal f in a mode that hands over each key as it is typed, without echo, so that a "q" is
// read at once; Ctrl-C still interrupts. restore puts the terminal back as it was. When f is not a terminal
// it changes nothing and restore does nothing.
func Raw(f *os.File) (restore func(), err error) {
	none := func() {}
	if f == nil {
		return none, nil
	}
	old, err := getState(f.Fd())
	if err != nil {
		return none, nil
	}
	t := *old
	t.Lflag &^= syscall.ICANON | syscall.ECHO
	t.Cc[syscall.VMIN] = 1
	t.Cc[syscall.VTIME] = 0
	if err := setState(f.Fd(), &t); err != nil {
		return none, err
	}
	return func() { _ = setState(f.Fd(), old) }, nil
}

func getState(fd uintptr) (*syscall.Termios, error) {
	var t syscall.Termios
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlGet, uintptr(unsafe.Pointer(&t))); e != 0 {
		return nil, e
	}
	return &t, nil
}

func setState(fd uintptr, t *syscall.Termios) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlSet, uintptr(unsafe.Pointer(t))); e != 0 {
		return e
	}
	return nil
}
