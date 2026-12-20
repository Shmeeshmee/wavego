package term

import (
	"os"
	"testing"
)

func TestPipeIsNoTerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	for _, f := range []*os.File{r, w, nil} {
		if IsTerminal(f) {
			t.Errorf("IsTerminal(%v) = true for a pipe", f)
		}
		if c, rows := Size(f); c != 80 || rows != 24 {
			t.Errorf("Size(%v) = %d by %d, want 80 by 24", f, c, rows)
		}
		restore, err := Raw(f)
		if err != nil || restore == nil {
			t.Errorf("Raw(%v) = %v", f, err)
		} else {
			restore()
		}
	}
	tmp, err := os.CreateTemp(t.TempDir(), "x")
	if err != nil {
		t.Fatal(err)
	}
	defer tmp.Close()
	if IsTerminal(tmp) {
		t.Error("a regular file is a terminal")
	}
}

func TestWidthCutPad(t *testing.T) {
	if n := Width(Paint("abc", Red, true)); n != 3 {
		t.Errorf("Width of a painted word = %d, want 3", n)
	}
	if s := Paint("abc", Red, false); s != "abc" {
		t.Errorf("Paint without colour = %q", s)
	}
	if s := Cut("héllo world", 6); s != "héllo…" || Width(s) != 6 {
		t.Errorf("Cut = %q", s)
	}
	if s := Cut("short", 10); s != "short" {
		t.Errorf("Cut of a short line = %q", s)
	}
	if s := Cut("abc", 0); s != "" {
		t.Errorf("Cut to 0 = %q", s)
	}
	if s := Pad(Paint("ab", Green, true), 4); Width(s) != 4 {
		t.Errorf("Pad = %q", s)
	}
}
