package triage

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestParseWellFormed(t *testing.T) {
	r, err := Parse([]byte(diagnosis))
	if err != nil {
		t.Fatal(err)
	}
	if !r.Finished || r.Kind != KindCode || r.Confidence != "high" ||
		!strings.HasPrefix(r.Cause, "The test TestExport fails") || !strings.HasSuffix(r.Cause, `"--- FAIL: TestExport".`) ||
		r.Next != "Fix this first: remove the second header write.\nDelete line 42 of internal/export/export.go, then resume." {
		t.Fatalf("%+v", r)
	}
	if Short(r.Next) != "Fix this first: remove the second header write." {
		t.Errorf("short %q", Short(r.Next))
	}
}

// TestParseOtherForms: bold labels, labels with a colon, a fence around the whole, other heading levels.
func TestParseOtherForms(t *testing.T) {
	for name, md := range map[string]string{
		"bold":    "**Cause**: the disk filled up.\n\n**Kind**: environment\n\n**Next step**: resume as it is\n\n**Confidence**: medium\n",
		"colon":   "Cause: the disk filled up.\nKind: Environment.\nNext step: resume as it is\nConfidence: Medium\n",
		"fenced":  "```\n# Cause\nthe disk filled up.\n# Kind\nenvironment\n# Next step\nresume as it is\n# Confidence\nmedium\n```\n",
		"heading": "### Cause:\nthe disk filled up.\n### Kind:\nenvironment (the runner)\n### Next steps\nresume as it is\n### Confidence\nmedium, the log is short\n",
	} {
		r, err := Parse([]byte(md))
		if err != nil || !r.Finished || r.Cause != "the disk filled up." || r.Kind != KindEnvironment ||
			r.Next != "resume as it is" || r.Confidence != "medium" {
			t.Errorf("%s: %+v %v", name, r, err)
		}
	}
}

func TestParseMissingPart(t *testing.T) {
	md := strings.Replace(diagnosis, "## Confidence\n\nhigh\n", "", 1)
	r, err := Parse([]byte(md))
	if err == nil || !strings.Contains(err.Error(), "lacks Confidence") {
		t.Fatalf("err %v", err)
	}
	if !r.Finished || r.Kind != KindCode || r.Confidence != "" {
		t.Fatalf("%+v", r)
	}
	// Without the cause it is not a diagnosis.
	r, err = Parse([]byte("## Kind\n\nmemory\n\n## Next step\n\nresume\n"))
	if err == nil || !strings.Contains(err.Error(), "Cause") || r.Finished || r.Kind != KindMemory {
		t.Fatalf("%+v %v", r, err)
	}
	r, err = Parse(nil)
	if err == nil || r.Finished || r.Kind != KindUnknown {
		t.Fatalf("empty: %+v %v", r, err)
	}
}

func TestParseUnknownKind(t *testing.T) {
	md := strings.Replace(diagnosis, "code error", "cosmic rays", 1)
	md = strings.Replace(md, "\nhigh\n", "\nvery sure\n", 1)
	r, err := Parse([]byte(md))
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != KindUnknown || r.Confidence != "" || !r.Finished {
		t.Fatalf("%+v", r)
	}
	for _, k := range Kinds {
		if got, _ := Parse([]byte(strings.Replace(diagnosis, "code error", strings.ToUpper(k), 1))); got.Kind != k {
			t.Errorf("kind %q read as %q", k, got.Kind)
		}
	}
}

// TestProcess runs a real short process: its lines come one by one; the end of the context stops it.
func TestProcess(t *testing.T) {
	var got []string
	exit, stderr, err := Process(context.Background(), t.TempDir(), []string{"sh", "-c", "echo one; echo two; echo oops >&2; exit 3"},
		[]string{"X=1"}, func(b []byte) { got = append(got, strings.TrimSpace(string(b))) })
	if err != nil || exit != 3 || strings.TrimSpace(stderr) != "oops" || strings.Join(got, ",") != "one,two" {
		t.Fatalf("exit %d stderr %q err %v lines %q", exit, stderr, err, got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, _, err = Process(ctx, t.TempDir(), []string{"sh", "-c", "sleep 20"}, nil, func([]byte) {})
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the process was not stopped: %s", d)
	}
	if _, _, err := Process(context.Background(), "", []string{"/no/such/command-xyz"}, nil, func([]byte) {}); err == nil {
		t.Fatal("a missing command must be an error")
	}
}
