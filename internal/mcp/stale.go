package mcp

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The chat's app keeps one `wavego mcp` until the app is restarted, so after an install the old server goes on
// answering. It says so in a note after the answers of a few tools (v2.36 SPEC S4); it never restarts itself.

const (
	// staleEvery is the least time between two looks at the binary's file.
	staleEvery = 30 * time.Second
	// staleTimeout bounds the question for the new binary's version.
	staleTimeout = 5 * time.Second
)

// staleID is the identity of a binary's file; the zero value is a file that could not be read.
type staleID struct {
	dev, ino    uint64
	size, mtime int64
}

// staleWatch tells whether the file this server was started from is another version by now.
type staleWatch struct {
	path    string // the binary; os.Executable gives it without the " (deleted)" of a replaced file
	version string // of this server, as `wavego --version` writes it
	now     func() time.Time
	stat    func(string) (fs.FileInfo, error)
	runner  core.Runner
	timeout time.Duration

	mu     sync.Mutex
	own    staleID   // the file at the start
	looked time.Time // the last look; zero: none yet
	found  string    // what the last look found: the other version installed, or empty
	asked  staleID   // the last file asked for its version
	answer string    // its version; empty when it could not be read
}

// newStaleWatch notes the file at path as this server's own. Without an absolute path or a version there is
// nothing to compare, and it never finds anything.
func newStaleWatch(path, version string, now func() time.Time, runner core.Runner) *staleWatch {
	w := &staleWatch{path: path, version: version, now: now, stat: os.Stat, runner: runner, timeout: staleTimeout}
	w.own = w.identity()
	return w
}

// identity reads the identity of the file as it is now.
func (w *staleWatch) identity() staleID {
	if !filepath.IsAbs(w.path) {
		return staleID{}
	}
	st, err := w.stat(w.path)
	if err != nil {
		return staleID{}
	}
	id := staleID{size: st.Size(), mtime: st.ModTime().UnixNano()}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		id.dev, id.ino = uint64(sys.Dev), sys.Ino
	}
	return id
}

// installed is the version of the binary installed since the start when it is another one than this server's,
// else empty. It looks at the file at most once every staleEvery and asks each new file once.
func (w *staleWatch) installed(ctx context.Context) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.version == "" {
		return ""
	}
	if now := w.now(); w.looked.IsZero() || now.Sub(w.looked) >= staleEvery {
		w.looked, w.found = now, w.look(ctx)
	}
	return w.found
}

func (w *staleWatch) look(ctx context.Context) string {
	id := w.identity()
	if id == (staleID{}) || id == w.own {
		return ""
	}
	if id != w.asked {
		w.asked, w.answer = id, w.ask(ctx)
	}
	if w.answer == w.version {
		return ""
	}
	return w.answer
}

// ask runs the binary for its version and returns it, or empty when it cannot be read in time. It does not
// wait for the command past the timeout, even when the command leaves its output open.
func (w *staleWatch) ask(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	answer := make(chan string, 1)
	go func() {
		out, _, exit, err := w.runner.Run(ctx, "", w.path, "--version")
		if err != nil || exit != 0 {
			out = ""
		}
		answer <- staleVersion(out)
	}()
	select {
	case v := <-answer:
		return v
	case <-ctx.Done():
		return ""
	}
}

// staleVersion reads the version out of the one line of `wavego --version`; empty when it is anything else.
func staleVersion(out string) string {
	v, ok := strings.CutPrefix(strings.TrimSpace(out), "wavego version ")
	if !ok || strings.ContainsAny(v, "\r\n") {
		return ""
	}
	return v
}

// staleNote is the block after the answer of the tool name, or empty: only the tools a chat starts its work
// with carry it.
func (s *server) staleNote(ctx context.Context, name string) string {
	switch name {
	case ToolProjects, ToolStatus, ToolStart, ToolPlan:
	default:
		return ""
	}
	v := s.stale.installed(ctx)
	if v == "" {
		return ""
	}
	return "note: this chat still uses wavego " + s.d.Version + "; " + v + " is installed. " +
		"Quit the Claude app completely and open it again to use it. Runs are not affected."
}
