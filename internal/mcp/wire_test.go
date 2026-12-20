package mcp

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

func TestInitializeVersions(t *testing.T) {
	e := setup(t, 0) // asked for 2025-06-18
	for _, v := range ProtocolVersions {
		if got := e.initialize(v); got != v {
			t.Errorf("asked for %s, answered %s", v, got)
		}
	}
	if got := e.initialize("1999-01-01"); got != ProtocolVersions[0] {
		t.Errorf("unknown version answered %s, want the newest %s", got, ProtocolVersions[0])
	}
}

func TestNotificationsGetNoAnswer(t *testing.T) {
	e := setup(t, 0)
	e.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	e.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":7}}`)
	e.send(`{"jsonrpc":"2.0","method":"no/such/notification"}`)
	e.send(``)
	// The next line on the wire is the answer to this ping, so nothing answered the notifications.
	m := e.request("ping", nil)
	if m.Error != nil || strings.TrimSpace(string(m.Result)) != "{}" {
		t.Fatalf("ping: %s", m.raw)
	}
}

func TestUnknownMethodAndTool(t *testing.T) {
	e := setup(t, 0)
	if m := e.request("resources/list", nil); m.Error == nil || m.Error.Code != -32601 {
		t.Fatalf("unknown method: %s", m.raw)
	}
	if m := e.request("tools/call", map[string]any{"name": "wave_rollback"}); m.Error == nil || m.Error.Code != -32602 {
		t.Fatalf("unknown tool: %s", m.raw)
	}
	// A string id comes back as the same string.
	e.send(`{"jsonrpc":"2.0","id":"abc","method":"ping"}`)
	if m := e.recv(); string(m.ID) != `"abc"` || m.Error != nil {
		t.Fatalf("string id: %s", m.raw)
	}
}

func TestMalformedLineThenNextRequestWorks(t *testing.T) {
	e := setup(t, 0)
	for _, bad := range []string{`{"jsonrpc":"2.0","id":5,"method":`, `not json at all`, "{\x00}"} {
		e.send(bad)
		m := e.recv()
		if m.Error == nil || m.Error.Code != -32700 || string(m.ID) != "null" {
			t.Fatalf("%q: %s", bad, m.raw)
		}
		if p := e.request("ping", nil); p.Error != nil {
			t.Fatalf("after %q: %s", bad, p.raw)
		}
	}
	// A line longer than the server reads is a parse error too, and the server keeps going.
	e.send(`{"x":"` + strings.Repeat("a", maxLine+10) + `"}`)
	if m := e.recv(); m.Error == nil || m.Error.Code != -32700 {
		t.Fatalf("long line: %.200s", m.raw)
	}
	if out, isErr := e.call(ToolStatus, map[string]any{"run": e.ids[3]}); isErr {
		t.Fatalf("after a long line: %s", out)
	}
}

func TestRefusalAndBadArgumentsAreToolErrors(t *testing.T) {
	e := setup(t, 0)
	out, isErr := e.call(ToolStart, map[string]any{"repo": t.TempDir(), "plan": "docs/p1"})
	if !isErr || !strings.Contains(out, "refused") {
		t.Fatalf("refusal: %v %s", isErr, out)
	}
	out, isErr = e.call(ToolStatus, map[string]any{"bogus": 1})
	if !isErr || !strings.Contains(out, "invalid arguments") {
		t.Fatalf("unknown argument: %v %s", isErr, out)
	}
	out, isErr = e.call(ToolStart, map[string]any{"repo": e.repo, "plan": "docs/p1", "max": "two"})
	if !isErr || !strings.Contains(out, "invalid arguments") {
		t.Fatalf("wrong type: %v %s", isErr, out)
	}
	if len(e.runner.Calls()) != 0 {
		t.Fatalf("ran %v", e.runner.Lines())
	}
}

func TestResultWithNewlinesStaysOneLine(t *testing.T) {
	e := setup(t, 0)
	id := e.ids[2]
	r, err := e.st.OpenRun(id)
	if err != nil {
		t.Fatal(err)
	}
	body := "# Run report\nline two\r\nline three  <&> \"quoted\"\n"
	if err := os.WriteFile(filepath.Join(r.Dir(), "RUN-REPORT.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	e.nextID++
	e.send(`{"jsonrpc":"2.0","id":` + itoa(e.nextID) + `,"method":"tools/call","params":{"name":"wave_report","arguments":{"run":"` + id + `","full":true}}}`)
	m := e.recv() // reads exactly one line
	if strings.Count(m.raw, "\n") != 1 || !strings.HasSuffix(m.raw, "\n") {
		t.Fatalf("answer is not one line: %q", m.raw)
	}
	var res callResult
	if err := json.Unmarshal(m.Result, &res); err != nil || res.IsError || len(res.Content) != 1 || res.Content[0].Text != body {
		t.Fatalf("report text changed on the wire: %v %+v", err, res)
	}
	// The next request is answered on its own line.
	if p := e.request("ping", nil); p.Error != nil {
		t.Fatal(p.raw)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// TestOnlyProtocolLinesReachStdout runs a session with os.Stdout pointed at a file: the tools write nothing
// there, and every line on the server's output is a JSON-RPC 2.0 message.
func TestOnlyProtocolLinesReachStdout(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = f
	defer func() { os.Stdout = old }()

	e := setup(t, 0)
	e.send(`garbage`)
	e.recv()
	e.request("tools/list", nil)
	for _, name := range Tools {
		args := map[string]any{}
		switch name {
		case ToolStart:
			args = map[string]any{"repo": e.repo, "plan": "docs/p1"}
		case ToolReport, ToolStop, ToolResume:
			args = map[string]any{"run": e.ids[2]}
		}
		e.call(name, args) // recv checks each answer is one protocol line
	}
	os.Stdout = old
	b, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 0 {
		t.Fatalf("written to stdout outside the protocol: %q", b)
	}
}

func TestServeEndsWithInputAndContext(t *testing.T) {
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	storetest.Seed(t, home)
	st, err := store.OpenWith(home, store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	d := Deps{Store: st, Version: "test"}

	var out strings.Builder
	if err := Serve(context.Background(), d, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`), &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != `{"jsonrpc":"2.0","id":1,"result":{}}`+"\n" {
		t.Fatalf("last line without a newline: %q", out.String())
	}

	ctx, cancel := context.WithCancel(context.Background())
	r, w := io.Pipe()
	defer w.Close()
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, d, r, io.Discard) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(150 * time.Millisecond):
		t.Fatal("Serve did not end with its context")
	}

	if err := Serve(context.Background(), Deps{}, strings.NewReader(""), io.Discard); err == nil {
		t.Fatal("no store accepted")
	}
}
