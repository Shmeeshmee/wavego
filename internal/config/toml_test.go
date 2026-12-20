package config

import (
	"strings"
	"testing"
)

func parse(t *testing.T, text string) (Config, error) {
	t.Helper()
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	err := Parse(&c, text)
	return c, err
}

func TestTOMLCommentsAndBlankLines(t *testing.T) {
	text := "# top comment\n\n   \n[run]   # the run table\n\t# indented comment\nmax = 7 # seven\n\r\nmodel = \"a#b\" # hash inside a string\n\n"
	c, err := parse(t, text)
	if err != nil {
		t.Fatal(err)
	}
	if c.Run.Max != 7 || c.Run.Model != "a#b" {
		t.Fatalf("run %+v", c.Run)
	}
	if _, err := parse(t, ""); err != nil {
		t.Fatalf("empty file: %v", err)
	}
	if _, err := parse(t, "\uFEFF[run]\r\nmax = 2\r\n"); err != nil {
		t.Fatalf("BOM and CRLF: %v", err)
	}
}

func TestTOMLStrings(t *testing.T) {
	cases := map[string]string{
		`"plain"`:                  "plain",
		`"q\"uote"`:                `q"uote`,
		`"back\\slash"`:            `back\slash`,
		`"tab\tnl\ncr\rb\bf\f"`:    "tab\tnl\ncr\rb\bf\f",
		`"\u00e9\U0001F600"`:       "\u00e9\U0001F600",
		`'C:\path\no escapes'`:     `C:\path\no escapes`,
		`""`:                       "",
		`"with # hash and = sign"`: "with # hash and = sign",
	}
	for in, want := range cases {
		c, err := parse(t, "[run]\nmodel = "+in+"\n")
		if want == "" {
			if err == nil || !strings.Contains(err.Error(), "run.model is empty") {
				t.Errorf("%s: %v", in, err)
			}
			continue
		}
		if err != nil || c.Run.Model != want {
			t.Errorf("%s: got %q, %v; want %q", in, c.Run.Model, err, want)
		}
	}
	for _, in := range []string{`"open`, `"bad \q escape"`, `"\u12"`, `"\uD800"`, `'open`, `"""multi"""`, `'''multi'''`} {
		_, err := parse(t, "[run]\nmodel = "+in+"\n")
		if err == nil || !strings.Contains(err.Error(), "line 2:") {
			t.Errorf("%s: want an error on line 2, got %v", in, err)
		}
	}
}

func TestTOMLIntegers(t *testing.T) {
	for in, want := range map[string]int{"5": 5, "+6": 6, "1_0": 10, "0": 0} {
		c, err := parse(t, "[retention]\nread_days = "+in+"\n")
		if err != nil || c.Retention.ReadDays != want {
			t.Errorf("%s: got %d, %v", in, c.Retention.ReadDays, err)
		}
	}
	c, err := parse(t, "[retention]\nread_days = -1\n")
	if err == nil || !strings.Contains(err.Error(), "retention.read_days = -1") {
		t.Errorf("-1: %v %+v", err, c.Retention)
	}
	for _, in := range []string{"07", "1__0", "_1", "1_", "--1", "99999999999999999999", "0x10", "1e3", "1.5", "inf", "3abc"} {
		_, err := parse(t, "[retention]\nread_days = "+in+"\n")
		if err == nil || !strings.Contains(err.Error(), "line 2:") {
			t.Errorf("%s: want an error on line 2, got %v", in, err)
		}
	}
}

func TestTOMLBooleans(t *testing.T) {
	c, err := parse(t, "[memory]\ncap = false\n[purge]\nbranches = true\n")
	if err != nil || c.Memory.Cap || !c.Purge.Branches {
		t.Fatalf("%v %+v %+v", err, c.Memory, c.Purge)
	}
	for _, in := range []string{"True", "yes", "falsey"} {
		if _, err := parse(t, "[memory]\ncap = "+in+"\n"); err == nil || !strings.Contains(err.Error(), "line 2:") {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestTOMLArrays(t *testing.T) {
	cases := map[string][]string{
		`["/a", "/b"]`:                        {"/a", "/b"},
		`[]`:                                  {},
		`[ '/lit' ,"/q\"x", ]`:                {"/lit", `/q"x`},
		"[\n  \"/a\", # first\n\n  \"/b\"\n]": {"/a", "/b"},
		"[ # opens\n\"/a\",\n\"/b\",\n]":      {"/a", "/b"},
		"[\"/a\"\n,\"/b\"]":                   {"/a", "/b"},
	}
	for in, want := range cases {
		c, err := parse(t, "[mcp]\nallow_repos = "+in+"\n[run]\nmax = 4\n")
		if err != nil || strings.Join(c.MCP.AllowRepos, "|") != strings.Join(want, "|") || c.MCP.AllowRepos == nil {
			t.Errorf("%q: got %q, %v", in, c.MCP.AllowRepos, err)
		}
		if c.Run.Max != 4 {
			t.Errorf("%q: the line after the array was lost: %+v", in, c.Run)
		}
	}
	// Lines are still counted right after a multi-line array.
	_, err := parse(t, "[mcp]\nallow_repos = [\n\"/a\",\n\"/b\",\n]\nnope = 1\n")
	if err == nil || !strings.Contains(err.Error(), "line 6: unknown key mcp.nope") {
		t.Errorf("line after array: %v", err)
	}
	bad := map[string]string{
		`["/a", 1]`:         "line 2: an array may hold only strings",
		`["/a" "/b"]`:       "line 2: want , or ]",
		`[["/a"]]`:          "line 2: an array inside an array",
		"[\n\"/a\",\n":      "line 2: array not closed",
		`["/a", {x = "y"}]`: "line 2: an inline table",
		`[,]`:               "line 2: bad value",
	}
	for in, want := range bad {
		_, err := parse(t, "[mcp]\nallow_repos = "+in+"\n")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v; want %q", in, err, want)
		}
	}
}

func TestTOMLUnknownNamesTheLine(t *testing.T) {
	cases := map[string]string{
		"[run]\nmax = 2\nmaxx = 3\n":  "line 3: unknown key run.maxx",
		"\n\n[other]\na = 1\n":        "line 3: unknown section [other]",
		"top = 1\n":                   "line 1: unknown key top",
		"[run]\n[run]\n":              "line 2: section [run] appears twice",
		"[run]\nmax = 1\nmax = 2\n":   "line 3: key run.max already set on line 2",
		"[run\n":                      "line 1: bad section line",
		"[]\n":                        "line 1: bad section line",
		"[run] max = 1\n":             "line 1: unexpected \"max = 1\" after [run]",
		"[run]\nmax = 1 2\n":          "line 2: unexpected \"2\" after the value of run.max",
		"[run]\nmax\n":                "line 2: want = after key max",
		"[run]\nmax =\n":              "line 2: missing value",
		"[run]\n= 3\n":                "line 2: unexpected \"= 3\"; want key = value",
		"[run]\nmodel = unquoted\n":   "line 2: bad value \"unquoted\"",
		"[run]\nmaxx = 3\nmaxy = 4\n": "line 3: unknown key run.maxy",
		"[run]\r\nmax = 1\r\nfoo = 1": "line 3: unknown key run.foo",
	}
	for text, want := range cases {
		_, err := parse(t, text)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v; want %q", text, err, want)
		}
	}
}

func TestTOMLWrongTypeNamesLineAndKey(t *testing.T) {
	cases := map[string]string{
		"[run]\nmax = \"3\"\n":                      "line 2: run.max takes an integer, not a string",
		"[run]\n\ntimeout = 90\n":                   "line 3: run.timeout takes a string, not an integer",
		"[memory]\ncap = \"yes\"\n":                 "line 2: memory.cap takes a boolean, not a string",
		"[mcp]\nallow_repos = \"/a\"\n":             "line 2: mcp.allow_repos takes an array of strings, not a string",
		"[run]\nmodel = [\"m\"]\n":                  "line 2: run.model takes a string, not an array of strings",
		"[purge]\nbranches = 1\n":                   "line 2: purge.branches takes a boolean, not an integer",
		"[retention]\nread_days = true\n":           "line 2: retention.read_days takes an integer, not a boolean",
		"[memory]\nmax_sessions = \"2\"\ncap = 0\n": "line 3: memory.cap takes a boolean",
	}
	for text, want := range cases {
		_, err := parse(t, text)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v; want %q", text, err, want)
		}
	}
}

func TestTOMLUnsupportedNamesTheLine(t *testing.T) {
	cases := map[string]string{
		"[run.sub]\nx = 1\n":                    "line 1: a nested table is not supported",
		"[run]\n[run.sub]\n":                    "line 2: a nested table is not supported",
		"[[run]]\n":                             "line 1: an array of tables",
		"[\"run\"]\n":                           "line 1: a quoted table name",
		"[run]\nsub.max = 1\n":                  "line 2: a dotted key (nested table) is not supported",
		"[run]\n\"max\" = 1\n":                  "line 2: a quoted key",
		"[run]\nmodel = { name = \"x\" }\n":     "line 2: an inline table is not supported",
		"[run]\nmodel = 1979-05-27\n":           "line 2: a date or time (1979-05-27) is not supported",
		"[run]\nmodel = 1979-05-27T07:32:00Z\n": "line 2: a date or time",
		"[run]\nmodel = 07:32:00\n":             "line 2: a date or time",
		"[run]\n\nmax = 1.5\n":                  "line 3: a float (1.5) is not supported",
	}
	for text, want := range cases {
		_, err := parse(t, text)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v; want %q", text, err, want)
		}
	}
}
