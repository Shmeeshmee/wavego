package budget

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

var t0 = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// samples gives n samples of project p and type typ with the given turns and brief size, one hour apart.
func samples(p, typ string, n, turns, size int, from time.Time) []Sample {
	ss := make([]Sample, n)
	for i := range ss {
		ss[i] = Sample{Project: p, Type: typ, Turns: turns, BriefBytes: size, At: from.Add(time.Duration(i) * time.Hour)}
	}
	return ss
}

// TestEstimateColumnThenHeader: the turns column wins over the header and history, the header over history.
func TestEstimateColumnThenHeader(t *testing.T) {
	hist := samples("p", "", 10, 30, 10000, t0)
	p := &core.Plan{DefaultTurns: 50}
	if b := Estimate(core.Package{ID: "1.1", Turns: 25}, p, "p", 10000, hist); b != (Budget{Turns: 25, Source: SourceColumn}) {
		t.Errorf("column: %+v", b)
	}
	if b := Estimate(core.Package{ID: "1.1"}, p, "p", 10000, hist); b != (Budget{Turns: 50, Source: SourceHeader}) {
		t.Errorf("header: %+v", b)
	}
	if b := Estimate(core.Package{ID: "1.1"}, &core.Plan{}, "p", 10000, hist); b != (Budget{Turns: 30, Source: SourceEstimate, Basis: 10}) {
		t.Errorf("estimate: %+v", b)
	}
}

// TestEstimateScaling: the median turns times the brief size over the median brief size, clamped to
// 0.75..2.0 and rounded; only the last 20 of the same project and type count.
func TestEstimateScaling(t *testing.T) {
	var hist []Sample
	// Old samples, pushed out of the window of 20 by newer ones.
	hist = append(hist, samples("p", "feature", 10, 200, 1000, t0)...)
	// The 20 newest: turns 30..49 (median 39.5), sizes 10000..29000 (median 19500).
	for i := 0; i < 20; i++ {
		hist = append(hist, Sample{Project: "p", Type: "feature", Turns: 30 + i, BriefBytes: 10000 + 1000*i, At: t0.Add(time.Duration(100+i) * time.Hour)})
	}
	// Other projects and types never count.
	hist = append(hist, samples("q", "feature", 10, 500, 1000, t0.Add(500*time.Hour))...)
	hist = append(hist, samples("p", "ui", 10, 500, 1000, t0.Add(500*time.Hour))...)
	pk := core.Package{ID: "1.3", Type: "feature"}
	for _, c := range []struct{ brief, want int }{
		{19500, 40},  // 39.5 × 1, rounded
		{29250, 59},  // 39.5 × 1.5 = 59.25
		{5000, 30},   // clamped to 0.75: 29.6
		{100000, 79}, // clamped to 2.0
	} {
		b := Estimate(pk, &core.Plan{}, "p", c.brief, hist)
		if b.Turns != c.want || b.Source != SourceEstimate || b.Basis != 20 {
			t.Errorf("brief %d: %+v, want %d turns from 20", c.brief, b, c.want)
		}
	}
	// The plan's "# type:" gives a package without a type column its type.
	if b := Estimate(core.Package{ID: "1.4"}, &core.Plan{DefaultType: "feature"}, "p", 19500, hist); b.Turns != 40 || b.Basis != 20 {
		t.Errorf("default type: %+v", b)
	}
	if got := Typical("p", "feature", hist); got != 40 {
		t.Errorf("Typical = %d", got)
	}
}

// TestEstimateDefault: with fewer than 5 packages, 40 turns scaled against 30 KB.
func TestEstimateDefault(t *testing.T) {
	hist := samples("p", "feature", 4, 100, 1000, t0)
	pk := core.Package{ID: "1.3", Type: "feature"}
	for _, c := range []struct{ brief, want int }{
		{30 << 10, 40}, {45 << 10, 60}, {1000, 30}, {300 << 10, 80}, {0, 40},
	} {
		b := Estimate(pk, &core.Plan{}, "p", c.brief, hist)
		if b != (Budget{Turns: c.want, Source: SourceDefault, Basis: 4}) {
			t.Errorf("brief %d: %+v, want %d", c.brief, b, c.want)
		}
	}
	if got := Typical("p", "feature", hist); got != DefaultTurns {
		t.Errorf("Typical = %d", got)
	}
	if b := Estimate(pk, nil, "p", 30<<10, nil); b != (Budget{Turns: 40, Source: SourceDefault}) {
		t.Errorf("no history: %+v", b)
	}
}

// TestTooBig: an 85-turn package is warned about in the words of SPEC B1; one of 60 is not.
func TestTooBig(t *testing.T) {
	b := Budget{Turns: 85, Source: SourceEstimate, Basis: 12}
	want := "package 1.3: about 85 turns (budget source: 12 earlier feature packages); split it so each part finishes in about 40"
	if got := TooBig("1.3", "feature", b, 60, 40); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := TooBig("1.3", "feature", Budget{Turns: 60, Source: SourceEstimate, Basis: 12}, 60, 40); got != "" {
		t.Errorf("60 turns warned: %q", got)
	}
	for _, c := range []struct {
		typ  string
		b    Budget
		want string
	}{
		{"", Budget{Turns: 25, Source: SourceColumn}, "package 1.1: about 25 turns (budget source: the turns column)"},
		{"", Budget{Turns: 50, Source: SourceHeader}, "package 1.1: about 50 turns (budget source: the plan's # turns:)"},
		{"", Budget{Turns: 30, Source: SourceEstimate, Basis: 1}, "package 1.1: about 30 turns (budget source: 1 earlier package)"},
		{"ui", Budget{Turns: 40, Source: SourceDefault, Basis: 3}, "package 1.1: about 40 turns (budget source: the default, only 3 earlier ui packages)"},
		{"", Budget{Turns: 40, Source: SourceDefault}, "package 1.1: about 40 turns (budget source: the default, no earlier packages)"},
	} {
		if got := Line("1.1", c.typ, c.b); got != c.want {
			t.Errorf("got  %q\nwant %q", got, c.want)
		}
	}
}

// TestReadHistory: finished packages with turns and a brief size become samples; integrations, failed
// packages, land runs and bad lines do not, and a later line of a run replaces an earlier one.
func TestReadHistory(t *testing.T) {
	home := t.TempDir()
	if ss, err := ReadHistory(home); err != nil || ss != nil {
		t.Fatalf("no file: %v %v", ss, err)
	}
	ended := t0.Add(time.Hour)
	line := func(id, prefix string, pkgs ...store.HistoryPkg) []byte {
		l := store.HistoryLine{RunSummary: core.RunSummary{ID: id, Project: "p", Prefix: prefix, Ended: ended}, Packages: pkgs}
		b, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		return append(b, '\n')
	}
	var data []byte
	data = append(data, line("r1", "sp", store.HistoryPkg{ID: "1.1", Verdict: core.PkgDone, Turns: 99, BriefInlinedBytes: 1})...)
	data = append(data, []byte("{not json\n")...)
	data = append(data, line("r1", "sp",
		store.HistoryPkg{ID: "1.1", Verdict: core.PkgDone, Type: "feature", Turns: 30, BriefBytes: 5000, BriefInlinedBytes: 9000, Ended: t0},
		store.HistoryPkg{ID: "1.2", Verdict: core.PkgMerged, Turns: 20, BriefBytes: 4000},
		store.HistoryPkg{ID: "1.3", Verdict: core.PkgFailed, Turns: 50, BriefBytes: 4000},
		store.HistoryPkg{ID: "1.4", Verdict: core.PkgDone, BriefBytes: 4000},
		store.HistoryPkg{ID: "batch-1", Verdict: core.PkgDone, Turns: 10, BriefBytes: 4000})...)
	data = append(data, line("r2", core.LandPrefix, store.HistoryPkg{ID: "pr-3", Verdict: core.PkgDone, Turns: 10, BriefBytes: 4000})...)
	if err := os.WriteFile(filepath.Join(home, "history.jsonl"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	ss, err := ReadHistory(home)
	if err != nil {
		t.Fatal(err)
	}
	want := []Sample{{Project: "p", Type: "feature", Turns: 30, BriefBytes: 9000, At: t0}, {Project: "p", Turns: 20, BriefBytes: 4000, At: ended}}
	if len(ss) != len(want) {
		t.Fatalf("samples %+v", ss)
	}
	for i := range want {
		if !ss[i].At.Equal(want[i].At) || ss[i].Project != want[i].Project || ss[i].Type != want[i].Type ||
			ss[i].Turns != want[i].Turns || ss[i].BriefBytes != want[i].BriefBytes {
			t.Errorf("sample %d: %+v, want %+v", i, ss[i], want[i])
		}
	}
}
