package report_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/report"
)

func textLines(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `{"type":"assistant","message":{"content":[{"type":"text","text":"line-%d"}]}}`+"\n", i)
		if i%7 == 0 {
			b.WriteString("\n") // empty lines are not entries
		}
	}
	return b.String()
}

func TestRenderPage(t *testing.T) {
	in := textLines(450)
	var b bytes.Buffer
	next, err := (report.Transcript{W: &b}).RenderPage(strings.NewReader(in), 0, report.PageSize)
	if err != nil || next != 200 {
		t.Fatalf("first page: next %d, %v", next, err)
	}
	got := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
	if len(got) != 200 || got[0] != "line-0" || got[199] != "line-199" {
		t.Fatalf("first page: %d lines, %q .. %q", len(got), got[0], got[len(got)-1])
	}
	b.Reset()
	next, err = (report.Transcript{W: &b}).RenderPage(strings.NewReader(in), next, report.PageSize)
	if got := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n"); err != nil || next != 400 || got[0] != "line-200" || len(got) != 200 {
		t.Fatalf("second page: next %d, %v, %d lines from %q", next, err, len(got), got[0])
	}
	b.Reset()
	next, err = (report.Transcript{W: &b}).RenderPage(strings.NewReader(in), 400, report.PageSize)
	if got := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n"); err != nil || next != -1 || len(got) != 50 || got[49] != "line-449" {
		t.Fatalf("last page: next %d, %v, %d lines", next, err, len(got))
	}
	// Exactly one page: no next.
	b.Reset()
	if next, _ := (report.Transcript{W: &b}).RenderPage(strings.NewReader(textLines(200)), 0, report.PageSize); next != -1 {
		t.Fatalf("one page: next %d", next)
	}
	// Raw pages are the lines unchanged.
	b.Reset()
	if _, err := (report.Transcript{W: &b, Raw: true}).RenderPage(strings.NewReader(textLines(3)), 1, 1); err != nil ||
		b.String() != `{"type":"assistant","message":{"content":[{"type":"text","text":"line-1"}]}}`+"\n" {
		t.Fatalf("raw: %q %v", b.String(), err)
	}
}

func TestPurgedAt(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	evs := []core.Event{{Type: core.EvRunStarted, Time: t0}, {Type: core.EvPurgeDone, Time: t0.Add(time.Minute)},
		{Type: core.EvPurgeDone, Time: t0.Add(time.Hour)}, {Type: core.EvWarning, Time: t0.Add(2 * time.Hour)}}
	if at, ok := report.PurgedAt(evs); !ok || !at.Equal(t0.Add(time.Hour)) {
		t.Fatalf("%v %v", at, ok)
	}
	if _, ok := report.PurgedAt(evs[:1]); ok {
		t.Fatal("a run without purge.done is purged")
	}
}
