package session

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// line is the part of a stream-JSON line wavego reads (CLAUDE_CLI.md, "The stream").
type line struct {
	Type            string  `json:"type"`
	Subtype         string  `json:"subtype"`
	SessionID       string  `json:"session_id"`
	Model           string  `json:"model"`
	ParentToolUseID *string `json:"parent_tool_use_id"`
	AgentID         string  `json:"agent_id"`
	Message         *struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *messageUsage   `json:"usage"`
	} `json:"message"`
	// result
	IsError        bool                      `json:"is_error"`
	Result         string                    `json:"result"`
	NumTurns       int                       `json:"num_turns"`
	TotalCostUSD   float64                   `json:"total_cost_usd"`
	TerminalReason string                    `json:"terminal_reason"`
	ModelUsage     map[string]modelUsageJSON `json:"modelUsage"`
}

type modelUsageJSON struct {
	InputTokens              int64   `json:"inputTokens"`
	OutputTokens             int64   `json:"outputTokens"`
	CacheReadInputTokens     int64   `json:"cacheReadInputTokens"`
	CacheCreationInputTokens int64   `json:"cacheCreationInputTokens"`
	CostUSD                  float64 `json:"costUSD"`
}

// messageUsage is the usage an assistant message carries (CLAUDE_CLI.md, "Token usage": per message,
// assistant.message.usage). cache_creation splits the cache writes by how long they are kept.
type messageUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
	CacheCreation            *struct {
		Ephemeral5m int64 `json:"ephemeral_5m_input_tokens"`
		Ephemeral1h int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

type contentItem struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	IsError   *bool           `json:"is_error"`
}

// streamResult is what the stream said about the end of the session.
type streamResult struct {
	Seen           bool // a result line arrived
	IsError        bool
	Text           string
	TerminalReason string
	SessionID      string
	Turns          int
	Usage          core.Usage
}

// parser turns stream lines into events. It is used by one goroutine.
type parser struct {
	emit    func(core.Event)
	now     func() time.Time
	started func(model, sessionID string) // called once, on init
	tools   map[string]time.Time
	init    bool
	sid     string
	res     streamResult

	rateLimited func(resetsAt time.Time, message string) // called once, on the first sign of a hit limit
	limited     bool                                     // the stream said a rate limit was hit
	resetsAt    time.Time                                // when it resets; zero when the stream did not say

	seen seenMessages // the assistant messages so far, for the usage of a session that ends without a result

	// turn, when set, is told the main-thread turns so far and whether the session is at a turn boundary
	// (v2.20 SPEC B2) after every assistant line and every tool result of the main thread.
	turn     func(turns int, boundary bool)
	command  func(id, c string, background bool) // when set, is told every shell command, whole, with its tool call
	returned func(id string, failed bool)        // when set, is told every tool call that returned
	open     map[string]bool                     // the main-thread tool calls of the last assistant message not yet returned
	boundary bool                                // the last main-thread assistant message's tool calls have all returned
}

func newParser(emit func(core.Event), now func() time.Time, started func(model, sessionID string)) *parser {
	return &parser{emit: emit, now: now, started: started, tools: map[string]time.Time{}}
}

// Line handles one line of the stream; a line that is not JSON or of an unknown type is ignored.
func (p *parser) Line(b []byte) {
	var l line
	if err := json.Unmarshal(b, &l); err != nil {
		return
	}
	if l.SessionID != "" && p.sid == "" {
		p.sid = l.SessionID
	}
	if at, ok := RateLimit(b); ok {
		if p.resetsAt.IsZero() {
			p.resetsAt = at
		}
		if !p.limited {
			p.limited = true
			if p.rateLimited != nil {
				p.rateLimited(at, rateLimitMessage(l, b))
			}
		}
	}
	switch l.Type {
	case "system":
		if l.Subtype == "init" && !p.init {
			p.init = true
			if l.SessionID != "" {
				p.sid = l.SessionID
			}
			p.started(l.Model, l.SessionID)
		}
	case "assistant":
		p.seen.add(l)
		if !p.res.Seen {
			// Until a result arrives, the result is what the messages so far add up to (SPEC §4).
			p.res.Usage, p.res.Turns = p.seen.usage(), p.seen.turns
		}
		main := l.ParentToolUseID == nil && l.Message != nil
		if main {
			p.boundary = false
		}
		for _, c := range p.content(l) {
			if c.Type != "tool_use" || c.ID == "" {
				continue
			}
			if main {
				if p.open == nil {
					p.open = map[string]bool{}
				}
				p.open[c.ID] = true
			}
			p.tools[c.ID] = p.now()
			parent := ""
			if l.ParentToolUseID != nil {
				parent = *l.ParentToolUseID
			}
			if p.command != nil {
				var in struct {
					Command    string `json:"command"`
					Background bool   `json:"run_in_background"`
				}
				if json.Unmarshal(c.Input, &in) == nil {
					p.command(c.ID, in.Command, in.Background)
				}
			}
			p.emit(core.NewEvent(core.EvToolStarted, core.ToolStartedData{
				ID: c.ID, Name: c.Name, Summary: Summary(c.Name, c.Input), ParentTool: parent, AgentID: l.AgentID,
			}))
		}
		if main {
			p.tellTurn()
		}
	case "user":
		for _, c := range p.content(l) {
			if c.Type != "tool_result" || c.ToolUseID == "" {
				continue
			}
			var ms int64
			if t, ok := p.tools[c.ToolUseID]; ok {
				ms = p.now().Sub(t).Milliseconds()
				delete(p.tools, c.ToolUseID)
			}
			if p.returned != nil {
				p.returned(c.ToolUseID, c.IsError != nil && *c.IsError)
			}
			p.emit(core.NewEvent(core.EvToolFinished, core.ToolFinishedData{
				ID: c.ToolUseID, OK: c.IsError == nil || !*c.IsError, DurationMS: ms,
			}))
			if p.open[c.ToolUseID] {
				delete(p.open, c.ToolUseID)
				if len(p.open) == 0 {
					p.boundary = true
					p.tellTurn()
				}
			}
		}
	case "result":
		r := streamResult{Seen: true, IsError: l.IsError, Text: l.Result, TerminalReason: l.TerminalReason,
			SessionID: l.SessionID, Turns: l.NumTurns}
		for m, u := range l.ModelUsage {
			mu := core.Usage{Input: u.InputTokens, Output: u.OutputTokens, CacheRead: u.CacheReadInputTokens,
				CacheWrite: u.CacheCreationInputTokens, CostUSD: u.CostUSD}
			if r.Usage.ByModel == nil {
				r.Usage.ByModel = map[string]core.Usage{}
			}
			r.Usage.ByModel[m] = mu
			r.Usage.Input += mu.Input
			r.Usage.Output += mu.Output
			r.Usage.CacheRead += mu.CacheRead
			r.Usage.CacheWrite += mu.CacheWrite
		}
		r.Usage.CostUSD = l.TotalCostUSD
		p.res = r
	}
}

// tellTurn tells turn the main-thread turns so far and whether the session is at a turn boundary.
func (p *parser) tellTurn() {
	if p.turn != nil {
		p.turn(p.seen.turns, p.boundary)
	}
}

func (p *parser) content(l line) []contentItem {
	if l.Message == nil || len(l.Message.Content) == 0 || l.Message.Content[0] != '[' {
		return nil
	}
	var items []contentItem
	if json.Unmarshal(l.Message.Content, &items) != nil {
		return nil
	}
	return items
}

// summaryKeys are the input fields that describe a call, by preference.
var summaryKeys = []string{"command", "description", "file_path", "path", "pattern", "url", "query", "prompt", "subject", "message"}

// Summary returns one line of at most 120 characters describing a tool call.
func Summary(name string, input json.RawMessage) string {
	var in map[string]any
	_ = json.Unmarshal(input, &in)
	keys := summaryKeys
	if name == "Agent" || name == "Task" {
		keys = append([]string{"description", "subagent_type"}, summaryKeys...)
	}
	s := ""
	for _, k := range keys {
		if v, ok := in[k].(string); ok && strings.TrimSpace(v) != "" {
			s = v
			break
		}
	}
	return clip(strings.Join(strings.Fields(s), " "), 120)
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// rateLimitLine is the part of a line RateLimit reads: the rate_limit_event line of
// testdata/claude-cli/stream-sample.jsonl, and the failed assistant and result lines of error-sample.jsonl.
type rateLimitLine struct {
	Type          string `json:"type"`
	RateLimitInfo *struct {
		Status        string `json:"status"`
		ResetsAt      int64  `json:"resetsAt"` // Unix seconds
		RateLimitType string `json:"rateLimitType"`
	} `json:"rate_limit_info"`
	IsError           bool   `json:"is_error"`
	Error             string `json:"error"`
	IsAPIErrorMessage bool   `json:"is_api_error_message"`
	APIErrorStatus    int    `json:"api_error_status"`
	APIErrorType      string `json:"api_error_type"`
}

// RateLimit reports whether a stream line says the session hit its rate limit, and when the limit resets
// (zero when the line does not say). A rate_limit_event line counts only with status "rejected": the CLI
// writes one with status "allowed" in every session. A failed result, or the CLI's synthetic error message,
// counts when its API error is a rate limit (status 429 or type rate_limit_error).
func RateLimit(b []byte) (resetsAt time.Time, limited bool) {
	var l rateLimitLine
	if json.Unmarshal(b, &l) != nil {
		return time.Time{}, false
	}
	switch l.Type {
	case "rate_limit_event":
		if l.RateLimitInfo == nil || l.RateLimitInfo.Status != "rejected" {
			return time.Time{}, false
		}
		if l.RateLimitInfo.ResetsAt > 0 {
			resetsAt = time.Unix(l.RateLimitInfo.ResetsAt, 0).UTC()
		}
		return resetsAt, true
	case "result":
		return time.Time{}, l.IsError && apiRateLimit(l)
	case "assistant":
		return time.Time{}, l.IsAPIErrorMessage && (l.Error == "rate_limit" || apiRateLimit(l))
	}
	return time.Time{}, false
}

func apiRateLimit(l rateLimitLine) bool {
	return l.APIErrorStatus == 429 || l.APIErrorType == "rate_limit_error"
}

// rateLimitMessage is the message of session.rate_limited for the line that showed the limit.
func rateLimitMessage(l line, b []byte) string {
	if l.Type == "result" && l.Result != "" {
		return clip(l.Result, 200)
	}
	if l.Type == "assistant" {
		for _, c := range textContent(l) {
			return clip(c, 200)
		}
	}
	var rl rateLimitLine
	if json.Unmarshal(b, &rl) == nil && rl.RateLimitInfo != nil && rl.RateLimitInfo.RateLimitType != "" {
		return "rate limit reached: " + rl.RateLimitInfo.RateLimitType
	}
	return "rate limit reached"
}

// textContent returns the text items of an assistant message.
func textContent(l line) []string {
	if l.Message == nil || len(l.Message.Content) == 0 || l.Message.Content[0] != '[' {
		return nil
	}
	var items []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(l.Message.Content, &items) != nil {
		return nil
	}
	var out []string
	for _, it := range items {
		if it.Type == "text" && it.Text != "" {
			out = append(out, it.Text)
		}
	}
	return out
}

// seenMessages adds up the usage of the assistant messages of a stream, for a session that ends without its
// result line (SPEC §4). The CLI writes one line per content block of a message, each with the message's
// usage so far, so a message counts once, with the last usage it was seen with.
type seenMessages struct {
	byID  map[string]seenMessage
	total core.Usage
	turns int // main-thread messages (parent_tool_use_id null); a subagent's messages are not turns
}

type seenMessage struct {
	model string
	usage core.Usage
}

func (s *seenMessages) add(l line) {
	if l.Message == nil || l.Message.Usage == nil {
		return
	}
	model := l.Message.Model
	if model == "" {
		model = l.Model
	}
	if model == "<synthetic>" { // the CLI's own error message: no model ran
		return
	}
	if model == "" {
		model = "unknown"
	}
	mu := l.Message.Usage
	u := core.Usage{Input: mu.InputTokens, Output: mu.OutputTokens, CacheRead: mu.CacheReadInputTokens,
		CacheWrite: mu.CacheCreationInputTokens}
	u.CostUSD = price(model, mu)
	id := l.Message.ID
	if s.byID == nil {
		s.byID = map[string]seenMessage{}
	}
	old, again := s.byID[id]
	if id == "" || !again {
		if l.ParentToolUseID == nil {
			s.turns++
		}
	} else {
		s.sub(old)
	}
	m := seenMessage{model: model, usage: u}
	if id != "" {
		s.byID[id] = m
	}
	s.addUsage(m)
}

func (s *seenMessages) addUsage(m seenMessage) {
	s.total.Input += m.usage.Input
	s.total.Output += m.usage.Output
	s.total.CacheRead += m.usage.CacheRead
	s.total.CacheWrite += m.usage.CacheWrite
	s.total.CostUSD += m.usage.CostUSD
	if s.total.ByModel == nil {
		s.total.ByModel = map[string]core.Usage{}
	}
	s.total.ByModel[m.model] = s.total.ByModel[m.model].Add(m.usage)
}

func (s *seenMessages) sub(m seenMessage) {
	neg := core.Usage{Input: -m.usage.Input, Output: -m.usage.Output, CacheRead: -m.usage.CacheRead,
		CacheWrite: -m.usage.CacheWrite, CostUSD: -m.usage.CostUSD}
	s.addUsage(seenMessage{model: m.model, usage: neg})
}

// usage is the sum so far, marked partial; zero, and not partial, when no message carried any usage.
func (s *seenMessages) usage() core.Usage {
	if s.total.Total() == 0 && s.total.CostUSD == 0 {
		return core.Usage{}
	}
	u := s.total
	u.Partial = true
	u.ByModel = make(map[string]core.Usage, len(s.total.ByModel))
	for k, mu := range s.total.ByModel {
		if mu.Total() == 0 && mu.CostUSD == 0 {
			continue
		}
		mu.Partial = true
		u.ByModel[k] = mu
	}
	return u
}

// modelPrice is a model's list price in dollars per million tokens: input, output, cache read, and cache
// writes kept 5 minutes and 1 hour.
type modelPrice struct {
	in, out, read, write5m, write1h float64
}

// prices are the first-party list prices, by model id without its date. They price only the usage of a session
// that gave no result: a full result carries its own cost.
var prices = map[string]modelPrice{
	"claude-fable-5-2":  {8, 40, 0.20, 10, 16},
	"claude-mythos-5-2": {8, 40, 0.20, 10, 16},
	"claude-fable-5-1":  {10, 50, 0.25, 12.5, 20},
	"claude-mythos-5-1": {10, 50, 0.25, 12.5, 20},
	"claude-fable-5":    {10, 50, 1, 12.5, 20},
	"claude-mythos-5":   {10, 50, 1, 12.5, 20},
	"claude-opus-5-5":   {4, 20, 0.20, 5, 8},
	"claude-opus-5":     {5, 25, 0.50, 6.25, 10},
	"claude-opus-4-8":   {5, 25, 0.50, 6.25, 10},
	"claude-opus-4-7":   {5, 25, 0.50, 6.25, 10},
	"claude-opus-4-6":   {5, 25, 0.50, 6.25, 10},
	"claude-opus-4-5":   {5, 25, 0.50, 6.25, 10},
	"claude-opus-4-1":   {15, 75, 1.50, 18.75, 30},
	"claude-opus-4-0":   {15, 75, 1.50, 18.75, 30},
	"claude-opus-4":     {15, 75, 1.50, 18.75, 30},
	"claude-sonnet-5-5": {2, 10, 0.10, 2.5, 4},
	"claude-sonnet-5":   {2, 10, 0.20, 2.5, 4},
	"claude-sonnet-4-6": {3, 15, 0.30, 3.75, 6},
	"claude-sonnet-4-5": {3, 15, 0.30, 3.75, 6},
	"claude-sonnet-4-0": {3, 15, 0.30, 3.75, 6},
	"claude-sonnet-4":   {3, 15, 0.30, 3.75, 6},
	"claude-haiku-5-5":  {0.10, 0.50, 0.01, 0.125, 0.20},
	"claude-haiku-4-5":  {1, 5, 0.10, 1.25, 2},
	"claude-haiku-4":    {1, 5, 0.10, 1.25, 2},
}

// familyPrices price a model id that prices does not list (a newer release, an alias such as "opus") at the newest
// model of its family.
var familyPrices = []struct {
	family string
	p      modelPrice
}{
	{"fable", modelPrice{8, 40, 0.20, 10, 16}},
	{"mythos", modelPrice{8, 40, 0.20, 10, 16}},
	{"opus", modelPrice{4, 20, 0.20, 5, 8}},
	{"sonnet", modelPrice{2, 10, 0.10, 2.5, 4}},
	{"haiku", modelPrice{0.10, 0.50, 0.01, 0.125, 0.20}},
}

// modelDate is the release date at the end of a model id: "claude-opus-4-20250514".
var modelDate = regexp.MustCompile(`[-@][0-9]{8}$`)

// priceOf returns the price of a model, and false for a model of no known family. A listed id stands for
// itself and itself with a date, never for a further version: "claude-opus-5" does not price "claude-opus-5-6".
func priceOf(model string) (modelPrice, bool) {
	m := strings.ToLower(model)
	id, _, _ := strings.Cut(m, "[") // a context mark: "claude-opus-5-5[1m]"
	if p, ok := prices[modelDate.ReplaceAllString(id, "")]; ok {
		return p, true
	}
	for _, e := range familyPrices {
		if strings.Contains(m, e.family) {
			return e.p, true
		}
	}
	return modelPrice{}, false
}

// price is the cost in dollars of one message's usage. Cache writes the message does not split by how long
// they are kept are priced as 5-minute writes, the CLI's default.
func price(model string, u *messageUsage) float64 {
	p, ok := priceOf(model)
	if !ok {
		return 0
	}
	w1h := int64(0)
	if u.CacheCreation != nil {
		w1h = min(u.CacheCreation.Ephemeral1h, u.CacheCreationInputTokens)
	}
	w5m := u.CacheCreationInputTokens - w1h
	return (float64(u.InputTokens)*p.in + float64(u.OutputTokens)*p.out + float64(u.CacheReadInputTokens)*p.read +
		float64(w5m)*p.write5m + float64(w1h)*p.write1h) / 1e6
}
