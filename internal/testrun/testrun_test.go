package testrun

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), FindingsFile)
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestReadFindings: a findings file is read, the severity in lower case.
func TestReadFindings(t *testing.T) {
	p := write(t, `[{"title": "Login fails", "area": "auth", "severity": " High ", "steps": ["open /login", "sign in"],
		"expected": "the dashboard", "actual": "a 500", "evidence": ["shots/login.png", "logs/server.log"]},
		{"title": "Slow list", "area": "api", "severity": "low"}]`)
	fs, err := ReadFindings(p)
	if err != nil {
		t.Fatal(err)
	}
	want := []Finding{
		{Title: "Login fails", Area: "auth", Severity: SeverityHigh, Steps: []string{"open /login", "sign in"},
			Expected: "the dashboard", Actual: "a 500", Evidence: []string{"shots/login.png", "logs/server.log"}},
		{Title: "Slow list", Area: "api", Severity: SeverityLow},
	}
	if !reflect.DeepEqual(fs, want) {
		t.Fatalf("%+v\nwant %+v", fs, want)
	}
}

// TestReadFindingsNone: an empty array, null or an empty file is no findings, a valid result.
func TestReadFindingsNone(t *testing.T) {
	for _, text := range []string{"[]", " null\n", "", "\n"} {
		fs, err := ReadFindings(write(t, text))
		if err != nil || fs == nil || len(fs) != 0 {
			t.Errorf("%q: %v %v", text, fs, err)
		}
	}
}

// TestReadFindingsRefused: a broken file is refused with the file named.
func TestReadFindingsRefused(t *testing.T) {
	for text, why := range map[string]string{
		`[{"title": "x", "severity": "low"`:                                 "not a JSON array",
		`{"title": "x", "severity": "low"}`:                                 "not a JSON array",
		`[{"title": 3, "severity": "low"}]`:                                 "not a JSON array",
		`[] []`:                                                             "text after",
		`[{"title": " ", "severity": "low"}]`:                               "no title",
		`[{"title": "x", "severity": "urgent"}]`:                            "severity",
		`[{"title": "x", "severity": "low", "evidence": ["/etc/passwd"]}]`:  "evidence",
		`[{"title": "x", "severity": "low", "evidence": ["../up.png"]}]`:    "evidence",
		`[{"title": "x", "severity": "low", "evidence": ["a/../../b"]}]`:    "evidence",
		`[{"title": "x", "severity": "low", "evidence": [""]}]`:             "evidence",
		`[{"title": "x", "severity": "low", "evidence": ["a\\..\\..\\b"]}]`: "evidence",
	} {
		p := write(t, text)
		fs, err := ReadFindings(p)
		if err == nil || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), why) || fs != nil {
			t.Errorf("%s: %v %v, want an error naming the file and %q", text, fs, err, why)
		}
	}
	if _, err := ReadFindings(filepath.Join(t.TempDir(), "missing.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing file: %v", err)
	}
}

// TestFingerprint: the same area and title give the same fingerprint whatever their case and spacing; another
// title or area gives another; the rest of the finding does not count.
func TestFingerprint(t *testing.T) {
	a := Fingerprint(Finding{Title: "Login fails on Safari", Area: "auth", Severity: "high", Steps: []string{"x"}})
	if len(a) != 64 || strings.Trim(a, "0123456789abcdef") != "" {
		t.Fatalf("not a hex sha256: %q", a)
	}
	for _, f := range []Finding{
		{Title: "  login   FAILS on\tsafari ", Area: "auth"},
		{Title: "Login fails on Safari", Area: " Auth ", Severity: "low", Actual: "other"},
	} {
		if b := Fingerprint(f); b != a {
			t.Errorf("%+v: %s, want %s", f, b, a)
		}
	}
	for _, f := range []Finding{{Title: "Login fails on Chrome", Area: "auth"}, {Title: "Login fails on Safari", Area: "api"}} {
		if Fingerprint(f) == a {
			t.Errorf("%+v has the same fingerprint", f)
		}
	}
	if m := Marker(Finding{Title: "x", Area: "y"}); m != "<!-- wavego-test: "+Fingerprint(Finding{Title: "X", Area: "Y"})+" -->" {
		t.Errorf("marker %q", m)
	}
}

// TestStubs: the stubs of the later packages compile and say they are not built.
func TestStubs(t *testing.T) {
	if _, problems := Parse([]byte("x")); len(problems) == 0 {
		t.Error("Parse stub found no problem")
	}
	if _, ok, _ := Load(t.TempDir()); ok {
		t.Error("Load stub found a file")
	}
	if _, err := Start(context.Background(), Deps{}, Options{Where: WhereLocal}); !errors.Is(err, ErrNotBuilt) {
		t.Errorf("Start: %v", err)
	}
	fs := FileFindings(context.Background(), Deps{}, "test-1", []Finding{{Title: "x"}})
	if len(fs) != 1 || fs[0].Err == "" || fs[0].URL != "" {
		t.Errorf("FileFindings: %+v", fs)
	}
}
