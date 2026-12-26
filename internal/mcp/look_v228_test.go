package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/flow"
	"github.com/Shmeeshmee/wavego/internal/shot"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

const lookBase = "http://127.0.0.1:45678/"

// fakeLook stands for the page server and the browser.
type fakeLook struct {
	pages           []shot.Page
	started, ended  int
	pageErr, shotEr error
}

var jpegBytes = []byte{0xff, 0xd8, 0xff, 0x00, '<', '>'}

func setupLook(t *testing.T) (*env, *fakeLook) {
	t.Helper()
	f := &fakeLook{}
	e := setupWith(t, 0, func(d *Deps) {
		d.Page = func(context.Context) (string, func(), error) {
			if f.pageErr != nil {
				return "", nil, f.pageErr
			}
			f.started++
			return lookBase, func() { f.ended++ }, nil
		}
		d.Shoot = func(_ context.Context, base string, p shot.Page) ([]byte, error) {
			if base != lookBase || f.started != f.ended+1 {
				t.Errorf("shot of %s with %d started, %d ended", base, f.started, f.ended)
			}
			f.pages = append(f.pages, p)
			return jpegBytes, f.shotEr
		}
	})
	return e, f
}

// TestLookAnswersAnImage: the answer is one image part and one line that names it, and the page server ends.
func TestLookAnswersAnImage(t *testing.T) {
	e, f := setupLook(t)
	m := e.request("tools/call", map[string]any{"name": ToolLook, "arguments": map[string]any{"page": "overview", "repo": storetest.RepoB, "range": "30d"}})
	var res struct {
		Content []map[string]any `json:"content"`
		IsError bool             `json:"isError"`
	}
	if err := json.Unmarshal(m.Result, &res); err != nil || res.IsError || len(res.Content) != 2 {
		t.Fatalf("%v %s", err, m.raw)
	}
	var img struct {
		Content []struct {
			Type, MimeType string
			Data           []byte
		} `json:"content"`
	}
	if err := json.Unmarshal(m.Result, &img); err != nil {
		t.Fatal(err)
	}
	if c := img.Content[0]; c.Type != "image" || c.MimeType != "image/jpeg" || !bytes.Equal(c.Data, jpegBytes) || len(res.Content[0]) != 3 {
		t.Errorf("image part %v", res.Content[0])
	}
	if c := res.Content[1]; c["type"] != "text" || c["text"] != "A picture of the Overview of beta, the last 30 days." || len(c) != 2 {
		t.Errorf("text part %v", c)
	}
	if strings.Contains(m.raw, "45678") {
		t.Errorf("the address is in the answer: %s", m.raw)
	}
	if f.started != 1 || f.ended != 1 {
		t.Errorf("started %d, ended %d", f.started, f.ended)
	}
	if p := f.pages[0]; p.Path != "/overview?q=project%3Abeta&range=30d" || p.Selector != "ov-body" || len(p.Leave) != 1 {
		t.Errorf("page %+v", p)
	}
}

func TestLookPages(t *testing.T) {
	e, f := setupLook(t)
	ff := newFakeFlows(t)
	ff.states["flow-20261220-120000"] = flow.State{Meta: flow.Meta{ID: "flow-20261220-120000", Name: "Tidy board", Project: "beta",
		Repo: storetest.RepoB, Plans: []string{"a"}}, Status: flow.FlowFinished}
	for _, c := range []struct {
		args map[string]any
		path string
		sel  string
		text string
	}{
		// The overview of every allowed repository has beta alone: alpha is not allowed.
		{map[string]any{"page": "overview"}, "/overview?q=project%3Abeta&range=7d", "ov-body", "the Overview of beta, the last 7 days"},
		{map[string]any{"page": "run", "id": e.ids[2]}, "/runs/" + e.ids[2], "", "the run beta: "},
		{map[string]any{"page": "timeline", "id": e.ids[3], "repo": storetest.RepoB}, "/runs/" + e.ids[3], "timeline", "the timeline of the run beta: "},
		{map[string]any{"page": "flow", "id": "flow-20261220-120000"}, "/flows?flow=flow-20261220-120000&tab=finished",
			"flow-flow-20261220-120000", "the flow beta: Tidy board (flow-20261220-120000), finished"},
	} {
		f.pages = nil
		out, isErr := e.call(ToolLook, c.args)
		if isErr || len(f.pages) != 1 || !strings.Contains(out, c.text) {
			t.Errorf("%v: %v %s", c.args, isErr, out)
			continue
		}
		if p := f.pages[0]; p.Path != c.path || p.Selector != c.sel {
			t.Errorf("%v: page %+v", c.args, p)
		}
	}
}

// TestLookRefuses: what is not allowed or not given starts neither a page server nor a browser.
func TestLookRefuses(t *testing.T) {
	e, f := setupLook(t)
	ff := newFakeFlows(t)
	ff.states["flow-20261220-120000"] = flow.State{Meta: flow.Meta{ID: "flow-20261220-120000", Project: "alpha", Repo: "/seed/alpha"}, Status: flow.FlowRunning}
	for want, args := range map[string]map[string]any{
		"is in no allowed repository":     {"page": "run", "id": e.ids[0]},
		"run " + e.ids[1] + " is in no":   {"page": "timeline", "id": e.ids[1]},
		"refused: /seed/alpha":            {"page": "overview", "repo": "/seed/alpha"},
		"refused: /seed/alpha is not":     {"page": "flow", "id": "flow-20261220-120000"},
		"is not a test run":               {"page": "test", "id": e.ids[2]},
		"needs id":                        {"page": "run"},
		"takes no id":                     {"page": "overview", "id": e.ids[2]},
		`page "queue"`:                    {"page": "queue"},
		`range "2y"`:                      {"page": "overview", "range": "2y"},
		"range is for the overview":       {"page": "run", "id": e.ids[2], "range": "7d"},
		"is a run of /seed/beta, not of ": {"page": "run", "id": e.ids[2], "repo": e.repo},
	} {
		if out, isErr := e.call(ToolLook, args); !isErr || !strings.Contains(out, want) {
			t.Errorf("%v: %v %q, want %q", args, isErr, out, want)
		}
	}
	if f.started != 0 || len(f.pages) != 0 {
		t.Errorf("started %d, pages %v", f.started, f.pages)
	}
}

// TestLookFails: the page server ends also when there is no picture, and no answer has its address.
func TestLookFails(t *testing.T) {
	e, f := setupLook(t)
	args := map[string]any{"page": "run", "id": e.ids[2]}
	f.shotEr = errors.New("the browser took longer than 30s to draw the page")
	if out, isErr := e.call(ToolLook, args); !isErr || !strings.Contains(out, "took longer than 30s") || strings.Contains(out, "45678") {
		t.Errorf("%v %q", isErr, out)
	}
	if f.started != 1 || f.ended != 1 {
		t.Errorf("started %d, ended %d", f.started, f.ended)
	}
	f.pageErr = errors.New("no port")
	if out, isErr := e.call(ToolLook, args); !isErr || !strings.Contains(out, "no port") {
		t.Errorf("%v %q", isErr, out)
	}
}

func TestLookWithoutBrowserOrPage(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	started := false
	e := setupWith(t, 0, func(d *Deps) {
		d.Page = func(context.Context) (string, func(), error) { started = true; return lookBase, func() {}, nil }
	})
	out, isErr := e.call(ToolLook, map[string]any{"page": "overview"})
	if !isErr || out != "wave_look: "+shot.ErrNoBrowser.Error() || started {
		t.Errorf("%v %q, page started %v", isErr, out, started)
	}
	e = setup(t, 0)
	if out, isErr := e.call(ToolLook, map[string]any{"page": "overview"}); !isErr || !strings.Contains(out, "not available") {
		t.Errorf("%v %q", isErr, out)
	}
}

// TestLookOverviewQuotes: a filter value with a space stays one value.
func TestLookOverviewQuotes(t *testing.T) {
	s := newServer(Deps{AllowRepos: []string{storetest.RepoB}, Project: func(string) (string, error) { return "example app", nil }})
	p, _, err := s.lookPage(LookIn{Page: "overview", Repo: storetest.RepoB})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(p.Path)
	if q := u.Query().Get("q"); q != `project:"example app"` {
		t.Errorf("q = %s", q)
	}
}

// TestTextToolsAnswerAsBefore: a text answer is byte for byte what it was before tools had pictures.
func TestTextToolsAnswerAsBefore(t *testing.T) {
	b, err := json.Marshal(callResult{Content: []content{{Text: `a "b" <c>`}}})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"content":[{"type":"text","text":"a \"b\" \u003cc\u003e"}],"isError":false}`; string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
	if b, _ = json.Marshal(content{}); string(b) != `{"type":"text","text":""}` {
		t.Errorf("empty text: %s", b)
	}
}
