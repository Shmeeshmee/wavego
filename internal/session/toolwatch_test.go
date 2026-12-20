package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

// TestToolCalls: every tool_use of every assistant line, main thread and subagent, of two sessions appended to
// one stream file, with its whole input; other lines, results and broken lines give nothing; no file, none.
func TestToolCalls(t *testing.T) {
	long := strings.Repeat("x", 200<<10) // a line far over a scanner's default buffer
	stream := strings.Join([]string{
		`{"type":"system","subtype":"init","session_id":"s1","model":"m"}`,
		`{"type":"assistant","session_id":"s1","message":{"content":[{"type":"text","text":"tool_use"},` +
			`{"type":"tool_use","id":"t1","name":"Read","input":{"file_path":"/w/internal/a.go"}}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"tool_use"}]}}`,
		`not json "tool_use"`,
		`{"type":"assistant","parent_tool_use_id":"t9","message":{"content":[` +
			`{"type":"tool_use","id":"t2","name":"Grep","input":{"pattern":"x","path":"internal/b.go"}},` +
			`{"type":"tool_use","id":"t3","name":"Write","input":{"file_path":"c.go","content":"` + long + `"}}]}}`,
		`{"type":"result","session_id":"s1","result":"done"}`,
		`{"type":"system","subtype":"init","session_id":"s1","model":"m"}`,
		`{"type":"assistant","session_id":"s1","message":{"content":[{"type":"tool_use","id":"t4","name":"Bash","input":{"command":"make check"}}]}}`,
	}, "\n") // no newline at the end: the last line still counts
	path := filepath.Join(t.TempDir(), "stream.jsonl")
	if err := os.WriteFile(path, []byte(stream), 0o644); err != nil {
		t.Fatal(err)
	}
	calls, err := ToolCalls(path)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range calls {
		names = append(names, c.Name)
	}
	if want := []string{"Read", "Grep", "Write", "Bash"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("names = %q, want %q", names, want)
	}
	var in struct {
		FilePath string `json:"file_path"`
		Content  string `json:"content"`
	}
	if err := json.Unmarshal(calls[0].Input, &in); err != nil || in.FilePath != "/w/internal/a.go" {
		t.Errorf("Read input = %s (%v)", calls[0].Input, err)
	}
	if err := json.Unmarshal(calls[2].Input, &in); err != nil || len(in.Content) != len(long) {
		t.Errorf("Write input lost its content: %d bytes (%v)", len(in.Content), err)
	}
	if calls, err := ToolCalls(filepath.Join(t.TempDir(), "none.jsonl")); calls != nil || err != nil {
		t.Errorf("no file: %v, %v", calls, err)
	}
}
