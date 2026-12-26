// Package hidden keeps what the owner removed from the board, in Home/hidden.json. It is a mark and nothing
// else: no file, branch or history line goes, and every number still counts what is marked (v2.28 SPEC S1).
package hidden

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"
)

const (
	fileName = "hidden.json"
	lockName = "hidden.lock"
)

// Kind is what sort of thing an item is.
type Kind string

// The kinds of things that can be removed from the board.
const (
	Run      Kind = "run"
	Flow     Kind = "flow"
	Plan     Kind = "plan"
	Ticket   Kind = "ticket"
	Question Kind = "question"
)

// Item names one thing. ID is a run id, a flow id, a plan name, a ticket's source and number ("github:19",
// "jira:APP-12") or a question id. Project is needed for a plan and a ticket; for the others it may be empty
// and does not tell two items apart.
type Item struct {
	Kind    Kind   `json:"kind"`
	Project string `json:"project,omitempty"`
	ID      string `json:"id"`
}

// key is what the item is found by.
func (it Item) key() Item {
	if it.Kind != Plan && it.Kind != Ticket {
		it.Project = ""
	}
	return it
}

// check says why the item names nothing, or nil.
func (it Item) check() error {
	switch it.Kind {
	case Run, Flow, Question:
	case Plan, Ticket:
		if it.Project == "" {
			return fmt.Errorf("%s %q needs its project", it.Kind, it.ID)
		}
	default:
		return fmt.Errorf("%q is not a kind of thing that can be removed; it is run, flow, plan, ticket or question", it.Kind)
	}
	if it.ID == "" {
		return fmt.Errorf("a %s needs an id", it.Kind)
	}
	return nil
}

// Entry is one removed item: its title when it was removed, when, and from where ("page" or "chat").
type Entry struct {
	Item
	Title string    `json:"title,omitempty"`
	At    time.Time `json:"at"`
	By    string    `json:"by,omitempty"`
}

// Store reads and writes hidden.json in Home. It is safe for several goroutines and processes.
type Store struct{ Home string }

func (s Store) path() string { return filepath.Join(s.Home, fileName) }

// lock takes hidden.lock, which serializes the writes between processes.
func (s Store) lock() (func(), error) {
	f, err := os.OpenFile(filepath.Join(s.Home, lockName), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w; check the permissions of %s", lockName, err, s.Home)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, fmt.Errorf("lock %s: %w", lockName, err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// errBroken is a hidden.json that does not parse.
var errBroken = errors.New("does not parse")

// read reads the file; a missing one holds nothing.
func (s Store) read() ([]Entry, error) {
	b, err := os.ReadFile(s.path())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", fileName, err)
	}
	var list []Entry
	if err := json.Unmarshal(b, &list); err != nil {
		return nil, fmt.Errorf("%s %w: %v", fileName, errBroken, err)
	}
	return list, nil
}

// readLocked is read for a holder of the lock: a file that does not parse is moved aside with a warning and
// read as empty.
func (s Store) readLocked() ([]Entry, error) {
	list, err := s.read()
	if !errors.Is(err, errBroken) {
		return list, err
	}
	aside := s.path() + ".broken"
	for n := 2; ; n++ {
		if _, serr := os.Lstat(aside); errors.Is(serr, fs.ErrNotExist) {
			break
		}
		aside = fmt.Sprintf("%s.broken-%d", s.path(), n)
	}
	if rerr := os.Rename(s.path(), aside); rerr != nil {
		return nil, fmt.Errorf("%w; moving it aside failed: %v", err, rerr)
	}
	slog.Default().Warn("the list of removed things did not parse and was moved aside; everything shows again",
		"file", aside, "err", err)
	return nil, nil
}

// Load reads what is removed. A missing file is an empty Set.
func (s Store) Load() (Set, error) {
	list, err := s.read()
	if errors.Is(err, errBroken) {
		unlock, lerr := s.lock()
		if lerr != nil {
			return Set{}, lerr
		}
		defer unlock()
		list, err = s.readLocked() // read again: another process may have replaced it by now
	}
	if err != nil {
		return Set{}, err
	}
	return newSet(list), nil
}

// Hide marks the items as removed at now; the At and By of the entries given are not used. An item removed
// already keeps its entry. Nothing is written when one of the items names nothing.
func (s Store) Hide(now time.Time, by string, items ...Entry) error {
	for _, e := range items {
		if err := e.check(); err != nil {
			return err
		}
	}
	return s.change(func(set Set) bool {
		changed := false
		for _, e := range items {
			if set.Has(e.Item) {
				continue
			}
			e.At, e.By = now, by
			set.m[e.key()] = e
			changed = true
		}
		return changed
	})
}

// Restore takes the mark off the items; an item without one is no error.
func (s Store) Restore(items ...Item) error {
	return s.change(func(set Set) bool {
		before := len(set.m)
		for _, it := range items {
			delete(set.m, it.key())
		}
		return len(set.m) != before
	})
}

// change reads the file, lets f change the set and writes it when f says it changed, all under the lock.
func (s Store) change(f func(Set) bool) error {
	if err := os.MkdirAll(s.Home, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", s.Home, err)
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	list, err := s.readLocked()
	if err != nil {
		return err
	}
	set := newSet(list)
	if !f(set) {
		return nil
	}
	b, err := json.MarshalIndent(set.List(), "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", fileName, err)
	}
	return s.replace(append(b, '\n'))
}

// replace writes the file through a synced temporary file and a rename.
func (s Store) replace(b []byte) error {
	tmp := s.path() + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("write %s: %w", fileName, err)
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, s.path())
	}
	if err != nil {
		return fmt.Errorf("write %s: %w; is the disk full?", fileName, err)
	}
	return nil
}

// Set is what is removed. The zero Set is empty and usable.
type Set struct{ m map[Item]Entry }

func newSet(list []Entry) Set {
	s := Set{m: make(map[Item]Entry, len(list))}
	for _, e := range list {
		if _, ok := s.m[e.key()]; !ok {
			s.m[e.key()] = e
		}
	}
	return s
}

// Has reports whether the item is removed.
func (s Set) Has(it Item) bool {
	_, ok := s.m[it.key()]
	return ok
}

// At is when the item was removed; false when it is not.
func (s Set) At(it Item) (time.Time, bool) {
	e, ok := s.m[it.key()]
	return e.At, ok
}

// List is every removed item, newest first.
func (s Set) List() []Entry {
	out := make([]Entry, 0, len(s.m))
	for _, e := range s.m {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case !a.At.Equal(b.At):
			return a.At.After(b.At)
		case a.Kind != b.Kind:
			return a.Kind < b.Kind
		case a.Project != b.Project:
			return a.Project < b.Project
		}
		return a.ID < b.ID
	})
	return out
}
