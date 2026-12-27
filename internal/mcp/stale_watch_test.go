package mcp

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// staleSlowRunner is a command that does not end, even when its context does.
type staleSlowRunner struct{ end chan struct{} }

func (r staleSlowRunner) Run(context.Context, string, string, ...string) (string, string, int, error) {
	<-r.end
	return "wavego version v9\n", "", 0, nil
}

// staleFile is a stat function of one file with size bytes; a negative size is a missing file.
func staleFile(size *int) func(string) (fs.FileInfo, error) {
	return func(string) (fs.FileInfo, error) {
		if *size < 0 {
			return nil, fs.ErrNotExist
		}
		return fs.Stat(fstest.MapFS{"wavego": {Data: make([]byte, *size)}}, "wavego")
	}
}

func TestStaleWatchSlowCommand(t *testing.T) {
	r := staleSlowRunner{end: make(chan struct{})}
	defer close(r.end)
	size := 1
	w := &staleWatch{path: "/bin/wavego", version: "v1", now: time.Now, stat: staleFile(&size), runner: r,
		timeout: 10 * time.Millisecond}
	w.own = w.identity()
	size = 2
	if got := w.installed(context.Background()); got != "" {
		t.Fatalf("found %q", got)
	}
}

// TestStaleWatchMissingAtStart: a file that was away when the server started is asked once it is there.
func TestStaleWatchMissingAtStart(t *testing.T) {
	r := &core.FakeRunner{}
	r.On("/bin/wavego --version", core.Response{Stdout: "wavego version v2\n"})
	at, size := time.Unix(1000, 0), -1
	w := &staleWatch{path: "/bin/wavego", version: "v1", now: func() time.Time { return at }, stat: staleFile(&size),
		runner: r, timeout: time.Second}
	w.own = w.identity()
	if got := w.installed(context.Background()); got != "" || len(r.Calls()) != 0 {
		t.Fatalf("missing: %q %v", got, r.Lines())
	}
	at, size = at.Add(staleEvery), 1
	if got := w.installed(context.Background()); got != "v2" {
		t.Fatalf("found %q", got)
	}
}

// TestStaleWatchNothingToCompare: without a version, or with a bare command name, no command is run.
func TestStaleWatchNothingToCompare(t *testing.T) {
	for _, c := range [][2]string{{"/bin/wavego", ""}, {"wavego", "v1"}} {
		r := &core.FakeRunner{}
		size := 1
		w := &staleWatch{path: c[0], version: c[1], now: time.Now, stat: staleFile(&size), runner: r, timeout: time.Second}
		w.own = w.identity()
		size = 2
		if got := w.installed(context.Background()); got != "" || len(r.Calls()) != 0 {
			t.Errorf("%q: %q %v", c, got, r.Lines())
		}
	}
}
