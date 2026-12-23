package session

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// feed gives lines to a new parser and returns it.
func feed(lines ...[]byte) *parser {
	p := newParser(func(core.Event) {}, time.Now, func(string, string) {})
	for _, l := range lines {
		p.Line(l)
	}
	return p
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// TestFullStreamUsageUnchanged: with its result line, a session's usage is the result's, not partial.
func TestFullStreamUsageUnchanged(t *testing.T) {
	_, p, _ := parseSample(t, "stream-sample.jsonl")
	u := p.res.Usage
	if !p.res.Seen || u.Partial || p.res.Turns != 3 {
		t.Fatalf("res = %+v, want the result's, not partial, 3 turns", p.res)
	}
	if u.Input != 8 || u.Output != 414 || u.CacheRead != 58894 || u.CacheWrite != 50199 || !near(u.CostUSD, 0.2871904) {
		t.Fatalf("usage = %+v, want the modelUsage of the result", u)
	}
	if m := u.ByModel["claude-opus-5-5"]; m.Partial || m.CacheWrite != 50199 {
		t.Fatalf("by model = %+v", u.ByModel)
	}
}

// cutAfter returns the lines of a sample up to the last line of its n-th distinct assistant message.
func cutAfter(t *testing.T, name string, n int) [][]byte {
	t.Helper()
	lines := sampleLines(t, name)
	ids := map[string]bool{}
	last := -1
	for i, l := range lines {
		var v line
		if err := json.Unmarshal(l, &v); err != nil || v.Type != "assistant" || v.Message == nil {
			continue
		}
		if !ids[v.Message.ID] && len(ids) == n {
			break
		}
		ids[v.Message.ID] = true
		last = i
	}
	if len(ids) < n {
		t.Fatalf("%s has %d assistant messages, want %d", name, len(ids), n)
	}
	return lines[:last+1]
}

// TestCutSampleSumsMessagesSeen: the recorded sample cut after three assistant messages (one of the main
// thread, two of a subagent) sums the three, each once though the CLI repeats a message's line, and prices
// them; only the main-thread message is a turn.
func TestCutSampleSumsMessagesSeen(t *testing.T) {
	p := feed(cutAfter(t, "stream-sample.jsonl", 3)...)
	u := p.res.Usage
	if p.res.Seen || !u.Partial || p.res.Turns != 1 {
		t.Fatalf("res = %+v, want no result, partial, 1 turn", p.res)
	}
	if u.Input != 6 || u.Output != 56 || u.CacheRead != 11721+22888 || u.CacheWrite != 12564+22888+3230 {
		t.Fatalf("usage = %+v", u)
	}
	// claude-opus-5-5 at $4/$20, cache read $0.20, writes $5 (5 minutes) and $8 (1 hour) per million:
	// the first message wrote for 1 hour, the subagent's for 5 minutes.
	want := (2*4 + 16*20 + 11721*0.2 + 12564*8.0 + 2*4 + 16*20 + 22888*5.0 + 2*4 + 24*20 + 22888*0.2 + 3230*5.0) / 1e6
	if !near(u.CostUSD, want) {
		t.Fatalf("cost = %v, want %v", u.CostUSD, want)
	}
	if m := u.ByModel["claude-opus-5-5"]; !m.Partial || !near(m.CostUSD, want) || len(u.ByModel) != 1 {
		t.Fatalf("by model = %+v", u.ByModel)
	}
}

// assistant is a main-thread assistant line of the sample's shape.
func assistant(id, model string, in, out, read, write int64) []byte {
	return fmt.Appendf(nil, `{"type":"assistant","message":{"model":%q,"id":%q,"type":"message","role":"assistant",`+
		`"content":[{"type":"text","text":"working"}],"usage":{"input_tokens":%d,"output_tokens":%d,`+
		`"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d,"cache_creation":{"ephemeral_5m_input_tokens":%d,`+
		`"ephemeral_1h_input_tokens":0}}},"parent_tool_use_id":null,"session_id":"s1"}`, model, id, in, out, read, write, write)
}

// TestCutAfterThreeMessages: a stream cut after three main-thread messages gives their usage, three turns, a
// cost and partial; a message seen again counts once, with its last usage.
func TestCutAfterThreeMessages(t *testing.T) {
	init := sampleLine(t, "stream-sample.jsonl", "system")
	p := feed(init,
		assistant("m1", "claude-sonnet-5-5", 10, 100, 1000, 0),
		assistant("m2", "claude-sonnet-5-5", 10, 100, 1000, 0),
		assistant("m2", "claude-sonnet-5-5", 10, 200, 1000, 0),
		assistant("m3", "claude-sonnet-5-5", 10, 100, 1000, 400))
	u := p.res.Usage
	if !u.Partial || p.res.Turns != 3 || u.Input != 30 || u.Output != 400 || u.CacheRead != 3000 || u.CacheWrite != 400 {
		t.Fatalf("res = %+v, want 3 turns, partial, the three messages' sum", p.res)
	}
	// claude-sonnet-5-5: $2 in, $10 out, $0.10 cache read, $2.50 5-minute write per million.
	want := (30*2 + 400*10 + 3000*0.1 + 400*2.5) / 1e6
	if !near(u.CostUSD, want) {
		t.Fatalf("cost = %v, want %v", u.CostUSD, want)
	}
	// The result, when it comes, replaces the sum.
	res := sampleLine(t, "stream-sample.jsonl", "result")
	p.Line(res)
	if p.res.Usage.Partial || p.res.Turns != 3 || !near(p.res.Usage.CostUSD, 0.2871904) {
		t.Fatalf("after the result: %+v", p.res)
	}
}

// TestNoAssistantMessageNoUsage: a session with no assistant message stays at $0 and is not partial.
func TestNoAssistantMessageNoUsage(t *testing.T) {
	synthetic := []byte(`{"type":"assistant","message":{"model":"<synthetic>","id":"x","content":[{"type":"text","text":"failed"}],"usage":{"input_tokens":0,"output_tokens":0}},"parent_tool_use_id":null}`)
	p := feed(sampleLine(t, "stream-sample.jsonl", "system"), synthetic)
	if u := p.res.Usage; u.Partial || u.CostUSD != 0 || u.Total() != 0 || u.ByModel != nil || p.res.Turns != 0 {
		t.Fatalf("res = %+v, want no usage", p.res)
	}
}

func TestPriceOf(t *testing.T) {
	cases := []struct {
		model string
		in    float64
		ok    bool
	}{
		{"claude-opus-5-5", 4, true},
		{"claude-opus-5-5[1m]", 4, true},
		{"claude-opus-5", 5, true},
		{"claude-opus-4-1-20250805", 15, true},
		{"claude-sonnet-4-6", 3, true},
		{"claude-haiku-5-5", 0.10, true},
		{"claude-fable-5-2", 8, true},
		{"claude-opus-5-20270101", 5, true}, // a date is not a further version
		{"claude-opus-4-20250514", 15, true},
		{"claude-opus-4@20250514", 15, true},
		{"claude-opus-4-8", 5, true},
		{"claude-sonnet-4-20250514", 3, true},
		{"claude-haiku-4-5-20251001", 1, true},
		{"claude-opus-5[1m]", 5, true},
		{"claude-opus-5-6", 4, true}, // not listed: the family's newest price
		{"claude-opus-5-6-20270101", 4, true},
		{"claude-sonnet-5-7", 2, true},
		{"claude-haiku-6", 0.10, true},
		{"opus", 4, true},
		{"other-model", 0, false},
	}
	for _, c := range cases {
		p, ok := priceOf(c.model)
		if ok != c.ok || p.in != c.in {
			t.Errorf("priceOf(%q) = %v %v, want input %v %v", c.model, p, ok, c.in, c.ok)
		}
	}
	for model, alias := range map[string]string{"claude-opus-5-6": "opus", "claude-sonnet-5-7": "sonnet"} {
		got, _ := priceOf(model)
		if want, _ := priceOf(alias); got != want {
			t.Errorf("priceOf(%q) = %v, want the family's %v", model, got, want)
		}
	}
	if c := price("other-model", &messageUsage{InputTokens: 1000}); c != 0 {
		t.Errorf("unknown model cost = %v, want 0", c)
	}
}

// TestLaunchCutSessionPartial: a session killed after three messages says partial in session.exited.
func TestLaunchCutSessionPartial(t *testing.T) {
	f := newFixture(t, "")
	lines := [][]byte{sampleLine(t, "stream-sample.jsonl", "system"),
		assistant("m1", "claude-opus-5-5", 1, 10, 100, 0),
		assistant("m2", "claude-opus-5-5", 1, 10, 100, 0),
		assistant("m3", "claude-opus-5-5", 1, 10, 100, 0)}
	p := f.writeLines("cut.jsonl", lines...)
	f.newStub(`cat ` + p + `; exit 1`)
	r := f.wait(f.start(core.SessionSpec{}))
	if !r.Usage.Partial || r.Turns != 3 || r.Usage.Output != 30 || r.Usage.CostUSD <= 0 {
		t.Fatalf("result = %+v, want partial usage of 3 turns", r)
	}
	var d core.SessionExitedData
	if ex := f.rec.of(core.EvSessionExited); len(ex) != 1 || ex[0].Decode(&d) != nil || !d.Usage.Partial || d.Turns != 3 {
		t.Fatalf("session.exited = %+v, want partial, 3 turns", d)
	}
}
