package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// run is one run's folder. Emit is safe for several goroutines and several processes (an flock on
// events.jsonl serializes the appends; seq is recomputed from what others appended).
type run struct {
	s       *Store
	id      string
	project string
	dir     string

	mu     sync.Mutex
	size   int64 // events.jsonl size this handle last saw
	seq    int64 // the last seq in the file up to size
	endsNL bool  // the file up to size ends with a newline (or is empty)
}

// ID returns the run id.
func (r *run) ID() string { return r.id }

// Dir returns the run folder.
func (r *run) Dir() string { return r.dir }

// PkgDir returns packages/<pkg> of the run, created on first call.
func (r *run) PkgDir(id core.PackageID) string {
	d := filepath.Join(r.dir, "packages", string(id))
	if err := os.MkdirAll(d, 0o755); err != nil {
		r.s.opt.Logger.Warn("create a package folder failed", "run", r.id, "dir", d, "err", err)
	}
	return d
}

// BatchDir returns batches/<n> of the run, created on first call.
func (r *run) BatchDir(n int) string {
	d := filepath.Join(r.dir, "batches", strconv.Itoa(n))
	if err := os.MkdirAll(d, 0o755); err != nil {
		r.s.opt.Logger.Warn("create a batch folder failed", "run", r.id, "dir", d, "err", err)
	}
	return d
}

func (r *run) eventsPath() string { return filepath.Join(r.dir, "events.jsonl") }

// Emit sets the event's Seq and Time, appends it to events.jsonl and syncs. A run.finished also appends the
// run's line to history.jsonl; a failure there is logged and does not fail the emit (`wavego gc --reindex`
// writes the line again).
func (r *run) Emit(e core.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, err := os.OpenFile(r.eventsPath(), os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return fmt.Errorf("emit %s: open events.jsonl: %w; check the run folder %s", e.Type, err, r.dir)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("emit %s: lock events.jsonl: %w", e.Type, err)
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN) //nolint:errcheck
	if err := r.catchUpFile(f); err != nil {
		return fmt.Errorf("emit %s: read events.jsonl: %w", e.Type, err)
	}
	e.Seq = r.seq + 1
	e.Time = r.s.opt.Clock.Now().UTC().Truncate(time.Millisecond)
	line, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("emit %s: encode: %w", e.Type, err)
	}
	var buf []byte
	if !r.endsNL {
		buf = append(buf, '\n') // isolate a torn last line left by a crash
	}
	buf = append(append(buf, line...), '\n')
	if _, err := f.Write(buf); err != nil {
		return fmt.Errorf("emit %s: append to events.jsonl: %w; is the disk full?", e.Type, err)
	}
	if !r.s.opt.NoSync {
		if err := f.Sync(); err != nil {
			return fmt.Errorf("emit %s: sync events.jsonl: %w", e.Type, err)
		}
	}
	r.size += int64(len(buf))
	r.seq, r.endsNL = e.Seq, true
	if e.Type == core.EvLandMerged {
		// The plan run that opened the pull request learns at once that it is merged (INTERFACES §7).
		var d core.LandMergedData
		if rf, err := readRunFile(r.dir); err == nil && e.Decode(&d) == nil {
			if err := r.s.recordLandMerge(rf.Repo, d.Number); err != nil {
				r.s.opt.Logger.Warn("mark the merged pull request in the history failed; `wavego gc --reindex` marks it",
					"run", r.id, "pr", d.Number, "err", err)
			}
		}
	}
	if e.Type == core.EvRunFinished {
		if err := r.s.recordRun(r.dir); err != nil {
			r.s.opt.Logger.Warn("write the history line failed; the event file keeps the run and `wavego gc --reindex` writes it",
				"run", r.id, "err", err)
		}
	}
	return nil
}

// catchUpFile reads what was appended to f since this handle last looked, to learn the last seq.
func (r *run) catchUpFile(f *os.File) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() == r.size {
		return nil
	}
	from := r.size
	if st.Size() < r.size {
		from, r.seq, r.endsNL = 0, 0, true
	}
	b := make([]byte, st.Size()-from)
	if _, err := f.ReadAt(b, from); err != nil && err != io.EOF {
		return err
	}
	for _, line := range bytes.Split(b, []byte{'\n'}) {
		var h struct {
			Seq int64 `json:"seq"`
		}
		if len(bytes.TrimSpace(line)) > 0 && json.Unmarshal(line, &h) == nil && h.Seq > r.seq {
			r.seq = h.Seq
		}
	}
	r.size = st.Size()
	if len(b) > 0 {
		r.endsNL = b[len(b)-1] == '\n'
	}
	return nil
}

// Events reads the run's events in file order. A line that does not decode (a torn last line after a crash)
// is skipped with a warning.
func (r *run) Events() ([]core.Event, error) {
	ev, _, _, err := r.read()
	return ev, err
}

// read returns the events, the size read and whether the data ends with a newline.
func (r *run) read() ([]core.Event, int64, bool, error) {
	b, err := os.ReadFile(r.eventsPath())
	if os.IsNotExist(err) {
		return nil, 0, true, nil
	}
	if err != nil {
		return nil, 0, false, fmt.Errorf("read the events of run %s: %w", r.id, err)
	}
	return r.parse(b), int64(len(b)), len(b) == 0 || b[len(b)-1] == '\n', nil
}

func (r *run) parse(b []byte) []core.Event {
	var out []core.Event
	lines := bytes.Split(b, []byte{'\n'})
	for i, line := range lines {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var e core.Event
		if err := json.Unmarshal(line, &e); err != nil {
			what := "a bad line"
			if i == len(lines)-1 {
				what = "a truncated last line"
			}
			r.s.opt.Logger.Warn("skipping "+what+" of events.jsonl", "run", r.id, "line", i+1, "err", err)
			continue
		}
		out = append(out, e)
	}
	return out
}

// State folds the run's events (core.Fold).
func (r *run) State() (core.RunState, error) {
	ev, err := r.Events()
	if err != nil {
		return core.RunState{}, err
	}
	return core.Fold(ev), nil
}
