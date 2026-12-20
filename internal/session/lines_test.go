package session

import (
	"bufio"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// longLine produces one JSON line of n bytes without holding it: {"type":"x","pad":"aaaa...."}\n.
type longLine struct {
	head, tail []byte
	pad        int
}

func newLongLine(n int) *longLine {
	h, t := []byte(`{"type":"assistant","pad":"`), []byte("\"}\n")
	return &longLine{head: h, tail: t, pad: n - len(h) - len(t)}
}

func (l *longLine) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		switch {
		case len(l.head) > 0:
			k := copy(p[n:], l.head)
			l.head = l.head[k:]
			n += k
		case l.pad > 0:
			k := min(l.pad, len(p)-n)
			for i := range k {
				p[n+i] = 'a'
			}
			l.pad -= k
			n += k
		case len(l.tail) > 0:
			k := copy(p[n:], l.tail)
			l.tail = l.tail[k:]
			n += k
		default:
			if n == 0 {
				return 0, io.EOF
			}
			return n, nil
		}
	}
	return n, nil
}

func TestCopyLinesLongLine(t *testing.T) {
	const size = 32 << 20
	path := filepath.Join(t.TempDir(), "stream.jsonl")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	in := io.MultiReader(strings.NewReader(`{"type":"system","subtype":"init"}`+"\n"), newLongLine(size),
		strings.NewReader(`{"type":"result","result":"after"}`+"\n"+`{"type":"last"}`))

	var parsed []string
	var ms runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&ms)
	base, peak := ms.HeapAlloc, ms.HeapAlloc
	calls := 0
	copyLines(in, out, func() {
		calls++
		if calls%8 == 0 { // every 512 KB or so
			runtime.ReadMemStats(&ms)
			peak = max(peak, ms.HeapAlloc)
		}
	}, func(b []byte) {
		if len(b) > MaxParsedLine {
			t.Errorf("a line of %d bytes was parsed", len(b))
		}
		parsed = append(parsed, string(b))
	})
	runtime.ReadMemStats(&ms)
	peak = max(peak, ms.HeapAlloc)
	grew := int64(peak) - int64(base)
	t.Logf("heap growth %.1f MB", float64(grew)/(1<<20))
	if grew >= 20<<20 {
		t.Errorf("the heap grew by %d MB while a 32 MB line passed", grew>>20)
	}
	want := []string{`{"type":"system","subtype":"init"}` + "\n", `{"type":"result","result":"after"}` + "\n", `{"type":"last"}` + "\n"}
	if strings.Join(parsed, "|") != strings.Join(want, "|") {
		t.Errorf("parsed %q, want %q", parsed, want)
	}

	// stream.jsonl holds every line, the long one whole.
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	var lens []int
	for {
		b, err := r.ReadSlice('\n')
		n := len(b)
		for err == bufio.ErrBufferFull {
			b, err = r.ReadSlice('\n')
			n += len(b)
		}
		if n > 0 {
			lens = append(lens, n)
		}
		if err != nil {
			break
		}
	}
	if len(lens) != 4 || lens[1] != size || lens[0] != len(want[0]) || lens[3] != len(want[2]) {
		t.Fatalf("stream.jsonl line lengths %v, want 4 lines, the second %d bytes", lens, size)
	}
}

func TestCopyLinesBoundary(t *testing.T) {
	// A line of exactly MaxParsedLine bytes is parsed; one byte more is not.
	for _, tc := range []struct {
		size   int
		parsed bool
	}{{MaxParsedLine, true}, {MaxParsedLine + 1, false}, {300 << 10, true}} {
		var out bytes.Buffer
		var got []int
		copyLines(newLongLine(tc.size), &out, func() {}, func(b []byte) { got = append(got, len(b)) })
		if (len(got) == 1 && got[0] == tc.size) != tc.parsed || (!tc.parsed && len(got) != 0) {
			t.Errorf("size %d: parsed %v, want parsed=%v", tc.size, got, tc.parsed)
		}
		if out.Len() != tc.size {
			t.Errorf("size %d: wrote %d bytes", tc.size, out.Len())
		}
	}
}

func TestCopyLinesShortLinesReuseBuffer(t *testing.T) {
	var out bytes.Buffer
	var got []string
	copyLines(strings.NewReader("a\n\nbb\nccc"), &out, func() {}, func(b []byte) { got = append(got, string(b)) })
	if strings.Join(got, "|") != "a\n|\n|bb\n|ccc\n" || out.String() != "a\n\nbb\nccc\n" {
		t.Fatalf("parsed %q, wrote %q", got, out.String())
	}
}
