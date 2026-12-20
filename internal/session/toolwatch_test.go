package session

import (
	"reflect"
	"sync"
	"testing"
)

// fakeToolWatch records what a ToolWatch is told, for the tests of the stream reader and the idle watcher.
type fakeToolWatch struct {
	mu     sync.Mutex
	events []string // "start <id> <name> <summary>" | "end <id>"
}

var _ ToolWatch = (*fakeToolWatch)(nil)

func (f *fakeToolWatch) Started(id, name, summary string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, "start "+id+" "+name+" "+summary)
}

func (f *fakeToolWatch) Ended(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, "end "+id)
}

func (f *fakeToolWatch) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.events...)
}

func TestFakeToolWatchRecords(t *testing.T) {
	var w fakeToolWatch
	w.Started("toolu_1", "Bash", "make test")
	w.Ended("toolu_1")
	if got, want := w.seen(), []string{"start toolu_1 Bash make test", "end toolu_1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
