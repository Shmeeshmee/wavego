package testrun

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

func init() {
	Parse = parse
	Load = load
}

// The header keys of TESTS.md (T1).
const (
	KeyStaging     = "staging"
	KeyLocal       = "local"
	KeyLocalStart  = "local-start"
	KeyBrowser     = "browser"
	KeyBrowserRuns = "browser-runs"
	KeyAccounts    = "accounts"
	KeySeed        = "seed"
)

// Keys lists the header keys of TESTS.md in the order the documentation gives them.
var Keys = []string{KeyStaging, KeyLocal, KeyLocalStart, KeyBrowser, KeyBrowserRuns, KeyAccounts, KeySeed}

// envName is the form of an account: the name of an environment variable in capitals, digits and _.
var envName = regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`)

// load reads FileName of the repository at repoRoot; false when there is no file. A file that cannot be read is
// there (true) with that one problem.
func load(repoRoot string) (File, bool, []string) {
	data, err := os.ReadFile(filepath.Join(repoRoot, filepath.FromSlash(FileName)))
	if errors.Is(err, fs.ErrNotExist) {
		return File{}, false, nil
	}
	if err != nil {
		return File{}, true, []string{fmt.Sprintf("cannot read it: %v", err)}
	}
	f, problems := parse(data)
	return f, true, problems
}

// parse reads a TESTS.md: the header lines `key: value` before the first "## ", then one "## <area>" section
// per area whose first line is `kind: api` or `kind: browser`. It returns what it could read and every problem,
// each naming its line; a problem never repeats a value of the accounts line, which might be a credential.
// BrowserRuns is BrowserEveryDeploy when the file gives none.
func parse(data []byte) (File, []string) {
	var (
		f        File
		problems []string
		seen     = map[string]int{} // header key -> its line
		areaAt   = map[string]int{} // area name -> its line
		fenced   bool
		cur      = -1 // index in f.Areas of the area being read; -1 in the header
		kindDone bool // the area's first line has been read
		text     []string
	)
	add := func(n int, format string, args ...any) {
		problems = append(problems, fmt.Sprintf("line %d: ", n)+fmt.Sprintf(format, args...))
	}
	flush := func() {
		if cur >= 0 {
			f.Areas[cur].Text = strings.TrimSpace(strings.Join(text, "\n"))
		}
		text = nil
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	for i, line := range lines {
		n := i + 1
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fenced = !fenced
		}
		if !fenced && (strings.HasPrefix(line, "## ") || line == "##") {
			flush()
			name := strings.TrimSpace(strings.TrimPrefix(line, "##"))
			switch {
			case name == "":
				add(n, "an area with no name; write `## <area>`")
			case areaAt[strings.ToLower(name)] > 0:
				add(n, "the area %q is already at line %d; give each area one section", name, areaAt[strings.ToLower(name)])
			default:
				areaAt[strings.ToLower(name)] = n
			}
			f.Areas = append(f.Areas, Area{Name: name})
			cur, kindDone = len(f.Areas)-1, false
			continue
		}
		if cur >= 0 {
			if !kindDone && t != "" {
				kindDone = true
				if k, v, ok := keyValue(t); ok && k == "kind" {
					v = strings.ToLower(v)
					if v == KindAPI || v == KindBrowser {
						f.Areas[cur].Kind = v
					} else {
						add(n, "the area %q has kind %q; write `kind: api` or `kind: browser`", f.Areas[cur].Name, v)
					}
					continue
				}
				add(n, "the area %q has no kind; its first line is `kind: api` or `kind: browser`", f.Areas[cur].Name)
			}
			text = append(text, line)
			continue
		}
		// The header.
		if t == "" || strings.HasPrefix(t, "# ") || t == "#" || strings.HasPrefix(t, "<!--") {
			continue
		}
		k, v, ok := keyValue(strings.TrimPrefix(t, "- "))
		if !ok {
			add(n, "not a `key: value` line; the header before the first `## <area>` has only such lines")
			continue
		}
		if !knownKey(k) {
			add(n, "unknown key %q; the keys are %s", k, strings.Join(Keys, ", "))
			continue
		}
		if at, dup := seen[k]; dup {
			add(n, "%s: is already at line %d; give it once", k, at)
			continue
		}
		seen[k] = n
		if v == "" {
			add(n, "%s: has no value", k)
			continue
		}
		switch k {
		case KeyStaging, KeyLocal:
			if u, err := url.Parse(v); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				add(n, "%s: is not an http or https URL", k)
			} else if u.User != nil {
				add(n, "%s: the URL carries a user or a password; put credentials in environment variables named by accounts:", k)
			}
			if k == KeyStaging {
				f.Staging = v
			} else {
				f.Local = v
			}
		case KeyLocalStart:
			f.LocalStart = v
		case KeyBrowser:
			f.Browser = v
		case KeyBrowserRuns:
			switch strings.Join(strings.Fields(strings.ToLower(strings.ReplaceAll(v, "-", " "))), " ") {
			case "every deploy":
				f.BrowserRuns = BrowserEveryDeploy
			case "on demand":
				f.BrowserRuns = BrowserOnDemand
			default:
				add(n, "browser-runs: %q is not %s or %s", v, BrowserEveryDeploy, BrowserOnDemand)
			}
		case KeyAccounts:
			f.Accounts, problems = accounts(n, v, problems)
		case KeySeed:
			f.Seed = v
		}
	}
	flush()
	if f.BrowserRuns == "" {
		f.BrowserRuns = BrowserEveryDeploy
	}

	// The checks of the whole file.
	if f.Staging == "" && f.Local == "" && seen[KeyStaging] == 0 && seen[KeyLocal] == 0 {
		problems = append(problems, "no staging: and no local: URL; a test run needs one of them")
	}
	if f.LocalStart != "" && seen[KeyLocal] == 0 {
		problems = append(problems, fmt.Sprintf("line %d: local-start: without a local: URL to wait for; add local: <url>", seen[KeyLocalStart]))
	}
	if len(f.Areas) == 0 {
		problems = append(problems, "no areas; add a `## <area>` section with `kind: api` or `kind: browser` on its first line")
	}
	var browser []string
	for _, a := range f.Areas {
		if a.Kind == "" && !hasKindProblem(problems, a.Name) {
			problems = append(problems, fmt.Sprintf("line %d: the area %q has no kind; its first line is `kind: api` or `kind: browser`",
				areaAt[strings.ToLower(a.Name)], a.Name))
		}
		if a.Kind == KindBrowser {
			browser = append(browser, a.Name)
		}
	}
	if len(browser) > 0 && f.Browser == "" {
		problems = append(problems, fmt.Sprintf("browser area(s) %s but no browser: command; add browser: <command> to the header "+
			"or make them kind: api", quoteNames(browser)))
	}
	return f, problems
}

// accounts reads the value of the accounts line: names of environment variables separated by commas. An item
// that is not such a name is refused without repeating it, since it may be a credential.
func accounts(n int, v string, problems []string) ([]string, []string) {
	var out []string
	for i, item := range strings.Split(v, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		pos := i + 1
		switch {
		case strings.ContainsAny(item, ":="):
			problems = append(problems, fmt.Sprintf("line %d: accounts: item %d looks like a credential value; list only the names "+
				"of environment variables that hold them (such as APP_USER, APP_PASSWORD), never a value", n, pos))
		case !envName.MatchString(item):
			problems = append(problems, fmt.Sprintf("line %d: accounts: item %d is not the name of an environment variable (capitals, "+
				"digits and _); list only names, never a value", n, pos))
		default:
			out = append(out, item)
		}
	}
	return out, problems
}

// keyValue splits "key: value", the key in lower case; false when the line has no key of letters, digits and -.
func keyValue(s string) (string, string, bool) {
	k, v, ok := strings.Cut(s, ":")
	if !ok {
		return "", "", false
	}
	k = strings.ToLower(strings.TrimSpace(k))
	if k == "" || strings.Trim(k, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" {
		return "", "", false
	}
	return k, strings.TrimSpace(v), true
}

func knownKey(k string) bool {
	for _, key := range Keys {
		if k == key {
			return true
		}
	}
	return false
}

// hasKindProblem reports whether a problem about the kind of area name is already there.
func hasKindProblem(problems []string, name string) bool {
	q := fmt.Sprintf("the area %q has", name)
	for _, p := range problems {
		if strings.Contains(p, q) {
			return true
		}
	}
	return false
}

// quoteNames writes names as "a", "b".
func quoteNames(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = fmt.Sprintf("%q", n)
	}
	return strings.Join(q, ", ")
}
