package web

import (
	"fmt"
	"html/template"
	"strconv"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// pkgLink is a package row with the link to its page.
type pkgLink struct {
	Link string
	Row  PkgRow
}

var funcs = template.FuncMap{
	"int": func(v any) string {
		switch n := v.(type) {
		case int:
			return fmtInt(int64(n))
		case int64:
			return fmtInt(n)
		}
		return fmt.Sprint(v)
	},
	"bytes": fmtBytes,
	"add":   func(a, b int) int { return a + b },
	"cost":  func(c float64) string { return fmt.Sprintf("$%.2f", c) },
	"secs":  func(s float64) string { return strconv.FormatFloat(s, 'f', 1, 64) },
	"pct":   func(p float64) string { return strconv.FormatFloat(p, 'f', 1, 64) + "%" },
	"hours": func(h float64) string { return strconv.FormatFloat(h, 'f', 2, 64) },
	"link": func(run string, row any) pkgLink {
		var r PkgRow
		switch v := row.(type) {
		case PkgRow:
			r = v
		case *PkgRow:
			r = *v
		}
		return pkgLink{Link: "/runs/" + run + "/" + r.ID, Row: r}
	},
	"dash":        dash,
	"badge":       badgeClass,
	"sortHref":    sortHref,
	"sortMark":    sortMark,
	"plural":      plural,
	"statusTitle": statusTitle,
	"count":       countWords,
	"took":        tookText,
	"short":       shortInt,
	"exact":       func(n int64) string { return fmtInt(n) },
}

// countWords is a count with its noun: "1 pull request", "2 pull requests" (never "pull request(s)").
func countWords(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmtInt(int64(n)) + " " + many
}

// statusTitle says what a status means where its word alone does not; "" for the others.
func statusTitle(status string) string {
	switch status {
	case core.PkgLeft:
		return "left: it stopped before it was done; its work is kept in its branch and the reason says why"
	case core.PkgWaiting:
		return "waiting: the pull request waits for its reviewer"
	case core.PkgSkipped:
		return "skipped: the land did not touch this pull request"
	case core.PkgHeld:
		return "held: the plan holds this package back"
	}
	return ""
}

// shortInt writes a large count short: 29.4M, 812.5K; under 100,000 in full with separators.
func shortInt(n int64) string {
	a := n
	if a < 0 {
		a = -a
	}
	switch {
	case a >= 1_000_000_000:
		return strconv.FormatFloat(float64(n)/1e9, 'f', 1, 64) + "B"
	case a >= 1_000_000:
		return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + "M"
	case a >= 100_000:
		return strconv.FormatFloat(float64(n)/1e3, 'f', 1, 64) + "K"
	}
	return fmtInt(n)
}

// dash is the value of a cell that may have none, such as in a run older than the data: a cell with nothing is
// empty (v2.28 SPEC S4; it was "-" before, which gave the function its name).
func dash(s string) string {
	return s
}

// badgeClass is the badge of a status: "badge badge-done", "badge badge-running", ...
func badgeClass(status string) string {
	switch status {
	case core.PkgDone, core.RunFinished, core.PkgMerged:
		return "badge badge-done"
	case core.RunRunning, core.RunDraining, "integrating":
		return "badge badge-running"
	case core.PkgQueued, core.PkgPending, "held", core.RunWaiting:
		return "badge badge-waiting"
	case core.PkgFailed, core.RunStopped, core.RunInterrupted, core.PkgLeft:
		return "badge badge-failed"
	}
	return "badge badge-muted"
}

// sortHref is the address that sorts the package tables by key: the largest first, then the smallest first.
func sortHref(cur, key string) string {
	if cur == "-"+key {
		return "?sort=" + key
	}
	return "?sort=-" + key
}

// sortMark is the arrow after a column the tables are sorted by.
func sortMark(cur, key string) string {
	switch cur {
	case "-" + key:
		return " \u2193"
	case key:
		return " \u2191"
	}
	return ""
}
