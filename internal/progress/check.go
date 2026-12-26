package progress

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Check compares every number of the story's sentences with the data and leaves out each sentence that has one the
// data does not hold; Left counts them (SPEC S8). A number is known when it is a value or a text of the data with
// the usual rounding, in its own unit: $46 for $45.53, but 46 packages only when something was counted 46. A number
// that stands only in a title is known with the word beside it, as the title has it; an id, a version, a clock time
// and a #27 are known when the data has them; a day is known when it is within the report's range. A change in percent
// against the period before is known.
func Check(s Story, d Data) Story {
	k := newKnown(d)
	out := s
	before := len(s.Moved) + len(s.Stuck) + len(s.Next)
	keep := func(in []string) []string {
		var l []string
		for _, x := range in {
			if k.sentence(x) {
				l = append(l, x)
			} else {
				out.Left++
			}
		}
		return l
	}
	out.Moved, out.Stuck, out.Next = keep(s.Moved), keep(s.Stuck), keep(s.Next)
	if out.Missing == "" && before > 0 && len(out.Moved)+len(out.Stuck)+len(out.Next) == 0 {
		out.Missing = "every sentence had a number that is not in the data"
	}
	return out
}

// unit is what a number measures.
type unit int

const (
	count   unit = iota
	usd          // dollars
	percent      // 0 to 100
	seconds
	mark  // the number of a pull request or an issue
	date  // a day or a month, in when and until
	exact // an id, a version, a clock time: known only as it is written
)

func seriesUnit(s string) unit {
	switch s {
	case "usd":
		return usd
	case "seconds":
		return seconds
	}
	return count
}

// unitOf is the unit of a fact, from the text it is shown as.
func unitOf(text string) unit {
	for _, t := range numbers(text) {
		return t.unit
	}
	return count
}

// valueText writes a value the way facts do.
func valueText(v float64, u unit) string {
	switch u {
	case usd:
		return fmt.Sprintf("$%.2f", v)
	case percent:
		return strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64) + "%"
	case seconds:
		return spell(time.Duration(v * float64(time.Second)))
	}
	return strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
}

// spell writes a duration as a person does: "2 h 5 min", "40 min", "12 s".
func spell(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d s", int(max(d, 0).Round(time.Second)/time.Second))
	}
	m := int(d.Round(time.Minute) / time.Minute)
	switch h := m / 60; {
	case h == 0:
		return fmt.Sprintf("%d min", m)
	case m%60 == 0:
		return fmt.Sprintf("%d h", h)
	default:
		return fmt.Sprintf("%d h %d min", h, m%60)
	}
}

// change is a fact's change against the period before in percent; ok is false without a period before.
func change(f Fact) (p float64, ok bool) {
	if f.Before <= 0 {
		return 0, false
	}
	return math.Round((f.Value - f.Before) / f.Before * 100), true
}

// number is one number of a text.
type number struct {
	unit        unit
	value, tol  float64 // tol: half of the last digit written
	when, until time.Time
	noYear      bool
	raw         string // as written, in lower case
	start, end  int
}

const (
	reNum   = `(?:\d{1,3}(?:,\d{3})+|\d+)(?:\.\d+)?`
	reMonth = `(?:jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sept?(?:ember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)`
	reSpan  = `(?:weeks?|days?|hours?|hrs?|minutes?|mins?|seconds?|secs?|d|h|m|s)`
	reWords = `(?:twenty|thirty|forty|fifty|sixty|seventy|eighty|ninety)(?:-(?:one|two|three|four|five|six|seven|eight|nine))?` +
		`|two|three|four|five|six|seven|eight|nine|ten|eleven|twelve|thirteen|fourteen|fifteen|sixteen|seventeen|eighteen|nineteen` +
		`|dozen|hundred|thousand|million`
)

// The forms of a number, tried in this order at each place; the names tell numbers which one matched.
var reNumber = regexp.MustCompile(`(?i:` +
	`(?P<iso>\b\d{4}-\d{2}-\d{2}\b)` +
	`|(?P<daymonth>\b\d{1,2}(?:st|nd|rd|th|\.)?\s+(?:of\s+)?` + reMonth + `\b(?:,?\s+\d{4}\b)?)` +
	`|(?P<monthyear>\b` + reMonth + `\.?\s+\d{4}\b)` +
	`|(?P<monthday>\b` + reMonth + `\.?\s+\d{1,2}(?:st|nd|rd|th)?\b(?:,?\s+\d{4}\b)?)` +
	`|(?P<clock>\b\d{1,2}:\d{2}(?::\d{2})?\b)` +
	`|(?P<mark>\b(?:pull requests?|prs?|issues?|tickets?)\s+#?\d+\b|#\d+\b)` +
	`|(?P<id>\b[a-z_][a-z_./-]*\d[\w./-]*|\b\d+(?:\.\d+){2,}\b|\b\d{6,}-\d+\b)` +
	`|(?P<usd>\$\s?` + reNum + `(?:\s?(?:k|thousand|m|million)\b)?|\b` + reNum + `\s?(?:usd|dollars?|cents?)\b)` +
	`|(?P<percent>\b` + reNum + `\s?(?:%|per\s?cent\b))` +
	`|(?P<span>\b` + reNum + `[\s-]?` + reSpan + `(?:(?:\s*,\s*|\s+and\s+|\s*)` + reNum + `\s?` + reSpan + `)*\b)` +
	`|(?P<scaled>\b` + reNum + `\s?(?:k|thousand|million)\b)` +
	`|(?P<plain>\b` + reNum + `(?:[a-z_]\w*)?)` +
	`|(?P<word>\b(?:` + reWords + `)\b))`)

var (
	reAmount = regexp.MustCompile(reNum)
	rePart   = regexp.MustCompile(`(` + reNum + `)[\s-]?(` + reSpan + `)`)
	reYear   = regexp.MustCompile(`\b\d{4}\b`)
	reDigits = regexp.MustCompile(`\d+`)
	// "4.4M" is a count, "4.4m" is minutes: the only place where the case of a letter counts.
	reMega = regexp.MustCompile(`(\d)M\b`)
)

var words = func() map[string]float64 {
	w := map[string]float64{"dozen": 12, "hundred": 100, "thousand": 1000, "million": 1e6}
	low := strings.Fields("one two three four five six seven eight nine ten eleven twelve thirteen fourteen fifteen sixteen seventeen eighteen nineteen")
	for i, x := range low[1:] {
		w[x] = float64(i + 2)
	}
	for i, x := range strings.Fields("twenty thirty forty fifty sixty seventy eighty ninety") {
		w[x] = float64(20 + 10*i)
		for j, y := range low[:9] {
			w[x+"-"+y] = float64(20 + 10*i + j + 1)
		}
	}
	return w
}()

// plainText makes a text ready for numbers: one kind of space, dash and case.
func plainText(s string) string {
	s = reMega.ReplaceAllString(s, "$1 million")
	s = strings.NewReplacer("\u2013", "-", "\u2011", "-", "\u2212", "-").Replace(s)
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// numbers finds every number of a text, in any of the forms a person writes them. "one" and words such as "first",
// "half" or "twice" are not read as numbers.
func numbers(text string) []number {
	s := plainText(text)
	names := reNumber.SubexpNames()
	var out []number
	for _, m := range reNumber.FindAllStringSubmatchIndex(s, -1) {
		n := number{start: m[0], end: m[1]}
		form := ""
		for i := 1; i < len(names); i++ {
			if m[2*i] >= 0 && names[i] != "" {
				form = names[i]
				break
			}
		}
		if form == "id" {
			n.end = n.start + len(strings.TrimRight(s[n.start:n.end], "./-"))
		}
		n.raw = s[n.start:n.end]
		n.read(form)
		out = append(out, n)
	}
	return out
}

// amount is the first number of s and half of its last digit.
func amount(s string) (v, tol float64) {
	a := strings.ReplaceAll(reAmount.FindString(s), ",", "")
	v, _ = strconv.ParseFloat(a, 64)
	tol = 0.5
	if i := strings.IndexByte(a, '.'); i >= 0 {
		tol = 0.5 * math.Pow10(-(len(a) - i - 1))
	}
	return v, tol
}

func (n *number) read(form string) {
	scale := 1.0
	switch form {
	case "iso", "daymonth", "monthday", "monthyear":
		n.unit = date
		n.readDate(form)
	case "clock", "id":
		n.unit = exact
	case "mark":
		n.unit = mark
		n.value, _ = strconv.ParseFloat(reDigits.FindString(n.raw), 64)
	case "usd", "scaled":
		if form == "usd" {
			n.unit = usd
		}
		rest := strings.TrimSpace(n.raw[reAmount.FindStringIndex(n.raw)[1]:])
		switch {
		case rest == "k" || rest == "thousand":
			scale = 1e3
		case rest == "m" || rest == "million":
			scale = 1e6
		case strings.HasPrefix(rest, "cent"):
			scale = 0.01
		}
		n.value, n.tol = amount(n.raw)
	case "percent":
		n.unit = percent
		n.value, n.tol = amount(n.raw)
	case "span":
		n.unit = seconds
		for _, p := range rePart.FindAllStringSubmatch(n.raw, -1) {
			v, tol := amount(p[1])
			f := spanSeconds(p[2])
			n.value += v * f
			n.tol = tol * f
		}
	case "plain":
		if last := n.raw[len(n.raw)-1]; last < '0' || last > '9' { // "10x", "3rd"
			n.unit = exact
			return
		}
		n.value, n.tol = amount(n.raw)
	case "word":
		n.value, n.tol = words[n.raw], 0.5
	}
	n.value, n.tol = n.value*scale, n.tol*scale
}

func spanSeconds(u string) float64 {
	switch u[0] {
	case 'w':
		return 7 * 86400
	case 'd':
		return 86400
	case 'h':
		return 3600
	case 'm':
		return 60
	}
	return 1
}

// readDate reads a day or a month as the days from when to until; a day that does not exist stays zero.
func (n *number) readDate(form string) {
	if form == "iso" {
		n.when, _ = time.Parse("2006-01-02", n.raw)
		n.until = n.when
		return
	}
	month := time.Month(0)
	for _, w := range strings.FieldsFunc(n.raw, func(r rune) bool { return r < 'a' || r > 'z' }) {
		for m := time.January; m <= time.December; m++ {
			if len(w) >= 3 && strings.HasPrefix(strings.ToLower(m.String()), w[:3]) {
				month = m
			}
		}
	}
	year := 2000 // a leap year
	if y := reYear.FindString(n.raw); y != "" {
		year, _ = strconv.Atoi(y)
	} else {
		n.noYear = true
	}
	if form == "monthyear" {
		n.when = time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
		n.until = n.when.AddDate(0, 1, -1)
		return
	}
	d, _ := strconv.Atoi(reDigits.FindString(n.raw))
	if t := time.Date(year, month, d, 0, 0, 0, 0, time.UTC); t.Day() == d {
		n.when, n.until = t, t
	}
}

// known is what the data holds, ready to be compared with.
type known struct {
	values   map[unit][]float64
	texts    []string // every text of the data, as plainText
	names    []string // the titles, ids and the project, longest first
	from, to time.Time
}

func newKnown(d Data) known {
	k := known{values: map[unit][]float64{}}
	add := func(u unit, vs ...float64) { k.values[u] = append(k.values[u], vs...) }
	name := func(s string) {
		if s = plainText(s); strings.ContainsAny(s, "abcdefghijklmnopqrstuvwxyz") {
			k.names = append(k.names, s)
			k.texts = append(k.texts, s)
		}
		for _, n := range numbers(s) {
			if n.unit == mark {
				add(mark, n.value)
			}
		}
	}
	name(d.Project)
	for _, p := range d.Plans {
		name(p.Title)
		name(p.Run)
		add(usd, p.Cost)
		add(seconds, p.Wall.Seconds())
		add(count, float64(p.Done), float64(p.Packages))
		if p.PR > 0 {
			add(mark, float64(p.PR))
		}
	}
	sort.SliceStable(k.names, func(i, j int) bool { return len(k.names[i]) > len(k.names[j]) })

	// text adds the numbers of a text wavego wrote, without those of the titles in it.
	text := func(s string) {
		k.texts = append(k.texts, plainText(s))
		for _, n := range numbers(k.withoutNames(plainText(s))) {
			if n.unit != date && n.unit != exact {
				add(n.unit, n.value)
			}
		}
	}
	for _, f := range d.Facts {
		text(f.Label)
		text(f.Text)
		u := unitOf(f.Text)
		add(u, f.Value, f.Before)
		if p, ok := change(f); ok {
			add(percent, math.Abs(p))
		}
	}
	for _, s := range d.Series {
		k.texts = append(k.texts, plainText(s.Name))
		for _, p := range s.Points {
			k.texts = append(k.texts, plainText(p.Label))
			add(seriesUnit(s.Unit), p.Value)
		}
	}
	for _, l := range [][]string{d.Running, d.Waiting, d.Merged} {
		for _, s := range l {
			text(s)
		}
		add(count, float64(len(l)))
	}
	add(count, float64(len(d.Plans)))
	add(seconds, d.To.Sub(d.From).Seconds())
	k.texts = append(k.texts, d.Made.Format("15:04"))
	k.from, k.to = midnight(d.From), midnight(d.Made)
	if t := midnight(d.To); t.After(k.to) {
		k.to = t
	}
	return k
}

func midnight(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// withoutNames takes the titles, ids and the project's name out of a plain text: their numbers are known.
func (k known) withoutNames(s string) string {
	for _, n := range k.names {
		for from := 0; ; {
			i := index(s[from:], n)
			if i < 0 {
				break
			}
			i += from
			s = s[:i] + "|" + s[i+len(n):]
			from = i + 1
		}
	}
	return s
}

func (k known) sentence(s string) bool {
	p := k.withoutNames(plainText(s))
	for _, n := range numbers(p) {
		if !k.has(n) && !k.quoted(p, n) {
			return false
		}
	}
	return true
}

func (k known) has(n number) bool {
	switch n.unit {
	case exact:
		return false
	case date:
		if n.when.IsZero() {
			return false
		}
		if !n.noYear {
			return !n.until.Before(k.from) && !n.when.After(k.to)
		}
		for y := k.from.Year(); y <= k.to.Year(); y++ {
			t := time.Date(y, n.when.Month(), n.when.Day(), 0, 0, 0, 0, time.UTC)
			if !t.Before(k.from) && !t.After(k.to) {
				return true
			}
		}
		return false
	}
	for _, v := range k.values[n.unit] {
		if math.Abs(v-n.value) <= n.tol+1e-9 {
			return true
		}
	}
	return false
}

// weak are the words that do not tie a number to a title.
var weak = map[string]bool{"the": true, "a": true, "an": true, "of": true, "in": true, "to": true, "and": true, "or": true,
	"with": true, "at": true, "for": true, "is": true, "are": true, "was": true, "were": true, "by": true, "on": true,
	"all": true, "from": true, "than": true, "about": true, "only": true, "has": true, "have": true, "it": true}

// quoted says whether a text of the data has the number as the sentence s writes it: a number with a unit, an id or
// a time by itself, a bare one with the word before or after it.
func (k known) quoted(s string, n number) bool {
	var want []string
	if n.unit != count {
		want = []string{n.raw}
	} else {
		if w := firstWord(s[n.end:]); w != "" && !weak[w] {
			want = append(want, s[n.start:n.end]+s[n.end:n.end+1]+w)
		}
		if w := lastWord(s[:n.start]); w != "" && !weak[w] {
			want = append(want, w+s[n.start-1:n.start]+n.raw)
		}
	}
	for _, w := range want {
		for _, t := range k.texts {
			if index(t, w) >= 0 {
				return true
			}
		}
	}
	return false
}

func isWord(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '_' || b >= 0x80
}

// firstWord is the word right after a number, one space or dash away.
func firstWord(s string) string {
	if s == "" || s[0] != ' ' && s[0] != '-' {
		return ""
	}
	i := 1
	for i < len(s) && isWord(s[i]) {
		i++
	}
	return s[1:i]
}

// lastWord is the word right before a number, one space or dash away.
func lastWord(s string) string {
	if s == "" || s[len(s)-1] != ' ' && s[len(s)-1] != '-' {
		return ""
	}
	i := len(s) - 1
	for i > 0 && isWord(s[i-1]) {
		i--
	}
	return s[i : len(s)-1]
}

// index finds what in s where it is not a part of a longer word or number; -1: nowhere.
func index(s, what string) int {
	for from := 0; what != ""; {
		i := strings.Index(s[from:], what)
		if i < 0 {
			return -1
		}
		i += from
		end := i + len(what)
		left := i == 0 || !isWord(s[i-1]) && !((s[i-1] == '.' || s[i-1] == ',') && i > 1 && isWord(s[i-2])) || !isWord(what[0])
		right := end == len(s) || !isWord(s[end]) && !(s[end] == '.' && end+1 < len(s) && isWord(s[end+1])) || !isWord(what[len(what)-1])
		if left && right {
			return i
		}
		from = i + 1
	}
	return -1
}
