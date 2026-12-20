package e2e

// The end-to-end checks of docs/v2.4 (total rows and the page size): after two seeded runs the Queue's total
// of recent runs is what `wavego report` gives for both runs added, and the run page's total is what its
// report gives; with more runs in the store `?per_recent=10` shows ten of them and "1–10 of"; `wavego status`
// ends with the totals line of the active runs.

import (
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// reportAll is the "**all**" row of a run report's totals per model: the tokens in, out, cache read and cache
// write as the report shortens them (8.0k), and the cost in cents.
type reportAll struct {
	tokens [4]string
	cents  int64
}

var allRow = regexp.MustCompile(`(?m)^\| \*\*all\*\* \| (\S+) \| (\S+) \| (\S+) \| (\S+) \| \$(\d+)\.(\d\d)\b`)

// reportTotals runs `wavego report <id>` and returns its "**all**" row and how many packages it lists done
// (integrations left out).
func reportTotals(t *testing.T, h *Harness, id string) (reportAll, int) {
	t.Helper()
	out := mustRun(t, h, 0, "report", id)
	m := allRow.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no **all** row in the report of %s:\n%s", id, out)
	}
	var a reportAll
	copy(a.tokens[:], m[1:5])
	a.cents = cents(t, m[5], m[6])
	done := 0
	for _, line := range strings.Split(out, "\n") {
		cells := strings.Split(line, "|")
		if len(cells) > 5 && strings.TrimSpace(cells[2]) != "integration" && strings.TrimSpace(cells[4]) == string(core.PkgDone) {
			done++
		}
	}
	return a, done
}

// cents is dollars and cents as written ("2", "04") in cents.
func cents(t *testing.T, dollars, c string) int64 {
	t.Helper()
	d, err := strconv.ParseInt(dollars, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.ParseInt(c, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return d*100 + n
}

// reportTokens is the report's short form of a token count (report.Tokens).
func reportTokens(n int64) string {
	switch {
	case n == 0:
		return "0"
	case n < 1000:
		return strconv.FormatInt(n, 10)
	case n < 1_000_000:
		return strconv.FormatFloat(float64(n)/1e3, 'f', 1, 64) + "k"
	}
	return strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64) + "M"
}

var (
	tfoot     = regexp.MustCompile(`(?s)<tfoot>.*?</tfoot>`)
	tfootCell = regexp.MustCompile(`(?s)<td\b([^>]*)>(.*?)</td>`)
	cellTitle = regexp.MustCompile(`title="([^"]*)"`)
	dollars   = regexp.MustCompile(`^\$(\d+)\.(\d\d)$`)
)

// totalCell is one cell of a total row: its text without tags and its title.
type totalCell struct{ text, title string }

// totalRows returns the cells of every total row (a tfoot) of a part of a page, in order.
func totalRows(part string) [][]totalCell {
	var out [][]totalCell
	for _, f := range tfoot.FindAllString(part, -1) {
		var row []totalCell
		for _, c := range tfootCell.FindAllStringSubmatch(f, -1) {
			text := html.UnescapeString(anyTag.ReplaceAllString(c[2], " "))
			cell := totalCell{text: strings.Join(strings.Fields(text), " ")}
			if m := cellTitle.FindStringSubmatch(c[1]); m != nil {
				cell.title = html.UnescapeString(m[1])
			}
			row = append(row, cell)
		}
		out = append(out, row)
	}
	return out
}

// costOf returns the cents of the row's one cost cell ("$2.04"); the test fails when there is not exactly one.
func costOf(t *testing.T, row []totalCell) int64 {
	t.Helper()
	var found []int64
	for _, c := range row {
		if m := dollars.FindStringSubmatch(c.text); m != nil {
			found = append(found, cents(t, m[1], m[2]))
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d cost cells in the total row %+v, want 1", len(found), row)
	}
	return found[0]
}

// pageSection returns the part of a page from the section of the id to the end of that section.
func pageSection(t *testing.T, body, id string) string {
	t.Helper()
	i := strings.Index(body, `<section id="`+id+`"`)
	if i < 0 {
		t.Fatalf("no section %q in the page:\n%s", id, body)
	}
	rest := body[i:]
	if j := strings.Index(rest, "</section>"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

var numbers = regexp.MustCompile(`[\d,]+`)

// exact parses a figure written with thousands separators ("78,400").
func exact(t *testing.T, s string) int64 {
	t.Helper()
	n, err := strconv.ParseInt(strings.ReplaceAll(s, ",", ""), 10, 64)
	if err != nil {
		t.Fatalf("%q is not a figure: %v", s, err)
	}
	return n
}

// TestE2ETotalRowsMatchReports: after two seeded runs, the Queue's recent runs end with "Total of 2 runs"
// whose cost is the two reports' costs added, its tokens within the reports' rounding of their sum and its
// packages done the reports' done packages; the run page's last total row has the report's tokens in, out,
// cache read and cache write, its cost and its packages done.
func TestE2ETotalRowsMatchReports(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, base, ids := seededPage(t, true)

	var cost int64
	var done int
	var tokensLow, tokensHigh float64
	reports := map[string]reportAll{}
	dones := map[string]int{}
	for _, id := range ids {
		a, d := reportTotals(t, h, id)
		reports[id], dones[id] = a, d
		cost += a.cents
		done += d
		for _, s := range a.tokens {
			v, unit := s, 1.0
			if k, ok := strings.CutSuffix(s, "k"); ok {
				v, unit = k, 1e3
			} else if m, ok := strings.CutSuffix(s, "M"); ok {
				v, unit = m, 1e6
			}
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				t.Fatalf("the report of %s has the tokens %q", id, s)
			}
			half := 0.0
			if unit > 1 {
				half = unit * 0.05
			}
			tokensLow += f*unit - half
			tokensHigh += f*unit + half
		}
	}

	code, _, body := Get(t, base+"/")
	if code != 200 {
		t.Fatalf("GET /: %d", code)
	}
	rows := totalRows(pageSection(t, body, "recent"))
	if len(rows) != 1 {
		t.Fatalf("%d total rows under the recent runs, want 1:\n%s", len(rows), pageSection(t, body, "recent"))
	}
	row := rows[0]
	if row[0].text != "Total of 2 runs" {
		t.Errorf("the recent runs' total row starts %q, want \"Total of 2 runs\"", row[0].text)
	}
	if got := costOf(t, row); got != cost {
		t.Errorf("the recent runs' total cost is %d cents, the reports add up to %d", got, cost)
	}
	var tokens int64 = -1
	for _, c := range row {
		if m := regexp.MustCompile(`^([\d,]+) tokens$`).FindStringSubmatch(c.title); m != nil {
			tokens = exact(t, m[1])
		}
	}
	if tokens < 0 || float64(tokens) < tokensLow || float64(tokens) > tokensHigh {
		t.Errorf("the recent runs' total tokens are %d, the reports give %.0f to %.0f", tokens, tokensLow, tokensHigh)
	}
	// The cells after the time: packages (done and not done), done, "0 not done".
	var counts []string
	for _, c := range row {
		if numbers.MatchString(c.text) && numbers.FindString(c.text) == c.text {
			counts = append(counts, c.text)
		}
	}
	if want := strconv.Itoa(done); len(counts) < 2 || counts[1] != want {
		t.Errorf("the recent runs' total counts %v, want %s packages done", counts, want)
	}
	if !strings.Contains(rowText(row), "0 not done") {
		t.Errorf("the recent runs' total row %q does not say \"0 not done\"", rowText(row))
	}

	// The run page: its last total row is the whole run's, the same figures as its report.
	for _, id := range ids {
		_, _, page := Get(t, base+"/runs/"+id)
		all := totalRows(page)
		if len(all) == 0 {
			t.Fatalf("the run page of %s has no total row", id)
		}
		row := all[len(all)-1]
		a := reports[id]
		if got := costOf(t, row); got != a.cents {
			t.Errorf("%s: the run page's total cost is %d cents, its report %d", id, got, a.cents)
		}
		var split *totalCell
		for i := range row {
			if strings.HasPrefix(row[i].text, "in ") {
				split = &row[i]
			}
		}
		if split == nil {
			t.Fatalf("%s: no tokens in, out, cache read, cache write in the total row %q", id, rowText(row))
		}
		figs := numbers.FindAllString(split.text, -1)
		if len(figs) != 4 {
			t.Fatalf("%s: the tokens cell %q has %d figures, want 4", id, split.text, len(figs))
		}
		for i, f := range figs {
			if got := reportTokens(exact(t, f)); got != a.tokens[i] {
				t.Errorf("%s: the run page's total tokens %q give %s, its report %s", id, split.text, got, a.tokens[i])
			}
		}
		if want := strconv.Itoa(dones[id]) + " done, 0 not done, 0 held"; !strings.Contains(rowText(row), want) {
			t.Errorf("%s: the run page's total row %q, want %q", id, rowText(row), want)
		}
	}
}

// rowText is the cells of a total row joined.
func rowText(row []totalCell) string {
	var parts []string
	for _, c := range row {
		parts = append(parts, c.text)
	}
	return strings.Join(parts, " | ")
}

// copyRun copies the run folder dir as a run of the id to, its old id replaced in every file.
func copyRun(t *testing.T, dir, to string) {
	t.Helper()
	from := filepath.Base(dir)
	dst := filepath.Join(filepath.Dir(dir), to)
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(out, 0o755)
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(out, []byte(strings.ReplaceAll(string(b), from, to)), 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

var (
	recentRow = regexp.MustCompile(`(?s)<tbody>.*?</tbody>`)
	bodyRow   = regexp.MustCompile(`<tr\b`)
)

// TestE2ERecentPageSize: with twelve runs in the store, `/?per_recent=10` shows ten recent runs, "1–10 of 12",
// the size 10 marked and the others as links (25, the default, leaves per_recent out); the total still counts all twelve and says "this page: 10".
// Without per_recent every run fits the default 25.
func TestE2ERecentPageSize(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h, base, ids := seededPage(t, true)
	var first string
	for _, d := range runDirs(h) {
		if filepath.Base(d) == ids[0] {
			first = d
		}
	}
	if first == "" {
		t.Fatalf("no folder of %s in the store", ids[0])
	}
	for i := 1; i <= 10; i++ {
		copyRun(t, first, Prefix+"-20261201-1000"+strconv.Itoa(10+i))
	}
	mustRun(t, h, 0, "gc", "--reindex")
	if n := len(runDirs(h)); n != 12 {
		t.Fatalf("%d runs in the store, want 12", n)
	}

	_, _, body := Get(t, base+"/?per_recent=10")
	recent := pageSection(t, body, "recent")
	tb := recentRow.FindString(recent)
	if n := len(bodyRow.FindAllString(tb, -1)); n != 10 {
		t.Errorf("/?per_recent=10 shows %d recent runs, want 10:\n%s", n, tb)
	}
	if !strings.Contains(recent, "1–10 of 12") {
		t.Errorf("/?per_recent=10 does not say \"1–10 of 12\":\n%s", recent)
	}
	if !strings.Contains(recent, `<strong aria-current="true">10</strong>`) {
		t.Errorf("/?per_recent=10 does not mark the size 10:\n%s", recent)
	}
	for _, size := range []string{"25", "50", "100"} {
		if !strings.Contains(recent, `data-size="`+size+`"`) {
			t.Errorf("/?per_recent=10 has no link to the size %s:\n%s", size, recent)
		}
	}
	if !strings.Contains(recent, "page_recent=2") && !strings.Contains(recent, `rel="next"`) {
		t.Errorf("/?per_recent=10 has no link to the second page:\n%s", recent)
	}
	rows := totalRows(recent)
	if len(rows) != 1 || rows[0][0].text != "Total of 12 runs (this page: 10)" {
		t.Errorf("the recent runs' total row %v, want \"Total of 12 runs (this page: 10)\"", rows)
	}

	_, _, body = Get(t, base+"/")
	recent = pageSection(t, body, "recent")
	if n := len(bodyRow.FindAllString(recentRow.FindString(recent), -1)); n != 12 {
		t.Errorf("/ shows %d recent runs, want all 12 at the default 25", n)
	}
	if !strings.Contains(recent, "1–12 of 12") {
		t.Errorf("/ does not say \"1–12 of 12\":\n%s", recent)
	}
}

var totalsLine = regexp.MustCompile(`^total: 1 active run, cost \$\d+\.\d\d( \(\d+ partial\))?, tokens \S+, 2 sessions running, 0 of \d+ packages done, memory in use \S+$`)

// TestE2EStatusTotalsLine: while a run's two sessions of batch 1 run, `wavego status` ends with the totals line
// of the active runs, and the Queue's active runs end with "Total of 1 run".
func TestE2EStatusTotalsLine(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	for _, p := range []string{"1.1", "1.2"} {
		h.Script(p, append([]Step{{"sleep_ms": 60000}}, costedPkg(p)...))
	}
	id := detached(t, h, "run", Plan, "--all")
	waitFor(t, h, "both sessions of batch 1 to start", func(evs []core.Event) bool {
		return count(evs, core.EvSessionStarted, "") >= 2
	})
	out := strings.TrimRight(mustRun(t, h, 0, "status"), "\n")
	last := out[strings.LastIndex(out, "\n")+1:]
	if !totalsLine.MatchString(last) {
		t.Errorf("`wavego status` ends with %q, want the totals line of one active run with 2 sessions\n%s", last, out)
	}
	if !strings.Contains(out, id) {
		t.Errorf("`wavego status` does not list %s:\n%s", id, out)
	}
	base := h.Serve()
	_, _, body := Get(t, base+"/")
	if !strings.Contains(body, "Total of 1 run") || !strings.Contains(body, "2 sessions running now") {
		t.Errorf("the Queue has no total row of the active run with its 2 sessions:\n%s", body)
	}
	mustRun(t, h, 0, "stop", id, "--now")
	waitFor(t, h, "the stop", finishedRuns(1))
}
