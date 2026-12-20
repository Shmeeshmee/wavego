package budget

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// The estimate of SPEC B1: the last Window finished packages of the same project and type, at least
// MinSamples of them, else DefaultTurns against DefaultBriefBytes; the scale by brief size is clamped to
// MinScale..MaxScale.
const (
	Window            = 20
	MinSamples        = 5
	DefaultTurns      = 40
	DefaultBriefBytes = 30 << 10
	MinScale          = 0.75
	MaxScale          = 2.0
)

// Estimate is the turn budget of pkg of plan p: its turns column, else the plan's "# turns:", else the median
// turns of the project's last Window finished packages of its type in history, times briefBytes over their
// median brief size (clamped to MinScale..MaxScale) and rounded. With fewer than MinSamples such packages it is
// DefaultTurns scaled the same way against DefaultBriefBytes (SPEC B1). Basis is how many packages it rests on.
func Estimate(pkg core.Package, p *core.Plan, project string, briefBytes int, history []Sample) Budget {
	if pkg.Turns > 0 {
		return Budget{Turns: pkg.Turns, Source: SourceColumn}
	}
	if p != nil && p.DefaultTurns > 0 {
		return Budget{Turns: p.DefaultTurns, Source: SourceHeader}
	}
	ss := recent(project, typeOf(pkg, p), history)
	if len(ss) < MinSamples {
		return Budget{Turns: scaled(DefaultTurns, briefBytes, DefaultBriefBytes), Source: SourceDefault, Basis: len(ss)}
	}
	turns := make([]float64, len(ss))
	sizes := make([]float64, len(ss))
	for i, s := range ss {
		turns[i], sizes[i] = float64(s.Turns), float64(s.BriefBytes)
	}
	return Budget{Turns: scaled(median(turns), briefBytes, median(sizes)), Source: SourceEstimate, Basis: len(ss)}
}

// Typical is the turns a package of the project and type takes before any scaling: the median of the last
// Window finished ones, or DefaultTurns with fewer than MinSamples. A too-big package is told to split into
// parts of about this size.
func Typical(project, typ string, history []Sample) int {
	ss := recent(project, typ, history)
	if len(ss) < MinSamples {
		return DefaultTurns
	}
	turns := make([]float64, len(ss))
	for i, s := range ss {
		turns[i] = float64(s.Turns)
	}
	return int(math.Round(median(turns)))
}

// Line is a package's turn budget as a plan check and the dry run list it: "package 1.3: about 85 turns
// (budget source: 12 earlier feature packages)".
func Line(id core.PackageID, typ string, b Budget) string {
	return fmt.Sprintf("package %s: about %d turns (budget source: %s)", id, b.Turns, SourceText(typ, b))
}

// TooBig is the warning about a package whose budget is over tooBig turns, "" when it is not (SPEC B1):
// "package 1.3: about 85 turns (budget source: 12 earlier feature packages); split it so each part finishes
// in about 40". part is the Typical turns of its project and type.
func TooBig(id core.PackageID, typ string, b Budget, tooBig, part int) string {
	if tooBig <= 0 || b.Turns <= tooBig {
		return ""
	}
	return fmt.Sprintf("%s; split it so each part finishes in about %d", Line(id, typ, b), part)
}

// SourceText says where a budget comes from: "the turns column", "the plan's # turns:", "12 earlier feature
// packages", or "the default, only 3 earlier feature packages".
func SourceText(typ string, b Budget) string {
	switch b.Source {
	case SourceColumn:
		return "the turns column"
	case SourceHeader:
		return "the plan's # turns:"
	case SourceEstimate:
		return earlier(b.Basis, typ)
	}
	if b.Basis == 0 {
		return "the default, no earlier " + typed(typ, 2)
	}
	return "the default, only " + earlier(b.Basis, typ)
}

// earlier is "12 earlier feature packages", "1 earlier package".
func earlier(n int, typ string) string {
	return fmt.Sprintf("%d earlier %s", n, typed(typ, n))
}

func typed(typ string, n int) string {
	w := "packages"
	if n == 1 {
		w = "package"
	}
	if typ == "" {
		return w
	}
	return typ + " " + w
}

// typeOf is the package's type: its type column, else the plan's "# type:".
func typeOf(pkg core.Package, p *core.Plan) string {
	if pkg.Type != "" || p == nil {
		return pkg.Type
	}
	return p.DefaultType
}

// recent is the last Window samples of the project and type with turns and a brief size, newest first.
func recent(project, typ string, history []Sample) []Sample {
	var ss []Sample
	for _, s := range history {
		if s.Project == project && s.Type == typ && s.Turns > 0 && s.BriefBytes > 0 {
			ss = append(ss, s)
		}
	}
	sort.SliceStable(ss, func(i, j int) bool { return ss[i].At.After(ss[j].At) })
	if len(ss) > Window {
		ss = ss[:Window]
	}
	return ss
}

// scaled is turns times briefBytes over base, the scale clamped to MinScale..MaxScale, rounded to a whole
// turn. An unknown size on either side does not scale.
func scaled(turns float64, briefBytes int, base float64) int {
	scale := 1.0
	if briefBytes > 0 && base > 0 {
		scale = min(max(float64(briefBytes)/base, MinScale), MaxScale)
	}
	return int(math.Round(turns * scale))
}

// median of values; the mean of the two middle ones for an even count.
func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// Samples are the finished packages of history lines (done or merged, not integrations) that the estimate
// learns from: their project, type, the turns of all their sessions, the size of their brief with the
// inlined reads (without, for lines that kept only that) and when they ended.
func Samples(lines []store.HistoryLine) []Sample {
	var out []Sample
	for _, l := range lines {
		if core.RunKind(l.Prefix) != core.RunKindPlan {
			continue
		}
		for _, p := range l.Packages {
			if (p.Verdict != core.PkgDone && p.Verdict != core.PkgMerged) || strings.HasPrefix(string(p.ID), "batch-") || p.Turns <= 0 {
				continue
			}
			size := p.BriefInlinedBytes
			if size <= 0 {
				size = p.BriefBytes
			}
			if size <= 0 {
				continue
			}
			at := p.Ended
			if at.IsZero() {
				at = l.Ended
			}
			out = append(out, Sample{Project: l.Project, Type: p.Type, Turns: p.Turns, BriefBytes: size, At: at})
		}
	}
	return out
}

// ReadHistory reads the samples of the history file under home (history.jsonl; none when it is missing). A
// line it cannot read is skipped, and a later line of the same run replaces an earlier one, as the store reads
// it.
func ReadHistory(home string) ([]Sample, error) {
	f, err := os.Open(filepath.Join(home, "history.jsonl"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var order []string
	byID := map[string]store.HistoryLine{}
	br := bufio.NewReader(f)
	for {
		line, rerr := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var l store.HistoryLine
			if json.Unmarshal(line, &l) == nil && l.ID != "" {
				if _, ok := byID[l.ID]; !ok {
					order = append(order, l.ID)
				}
				byID[l.ID] = l
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, rerr
		}
	}
	lines := make([]store.HistoryLine, len(order))
	for i, id := range order {
		lines[i] = byID[id]
	}
	return Samples(lines), nil
}
