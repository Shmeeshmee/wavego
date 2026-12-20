package e2e

// TestNoPersonalStrings (docs/v1.2/SPEC.md §6): no tracked file holds a home path other than /home/user, an
// e-mail address, a ticket-like key, anything shaped like a secret, or a word of the optional untracked file
// .private-words. The rules are proven on invented examples below; those examples live only in this file,
// which the check itself skips.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// selfFile is this file: it holds the invented examples, so the walk skips it.
const selfFile = "internal/e2e/personal_test.go"

// privateWordsFile is the optional untracked word list at the top of the repository, one word per line.
const privateWordsFile = ".private-words"

// replacedInBatch3 held the tracked files a past plan rewrote in its last batch, each with the SHA-256 of its
// content before: a file was skipped only while its content was exactly that. Every one of them is replaced,
// so the list is empty and the check applies to the whole tree; the mechanism stays for a plan that needs it.
var replacedInBatch3 = map[string]string{}

// inventedHomes are invented home paths other than /home/user in other packages' tests, by file. They name no
// one, but the rule allows only /home/user; each is to be replaced by /home/user in its own package, and its
// entry removed here then. An entry whose path no longer appears is reported by the test log.
var inventedHomes = map[string][]string{
	"internal/brief/brief_test.go":     {"/home/someone/"},
	"internal/config/config_test.go":   {"/home/someone/"},
	"internal/dockerx/dockerx_test.go": {"/home/u/"},
}

// finding is one hit of a rule in a file.
type finding struct {
	rule string
	line int
	text string
}

func (f finding) String() string { return fmt.Sprintf("%d: %s: %q", f.line, f.rule, f.text) }

var (
	homePath = regexp.MustCompile(`/home/([A-Za-z0-9._-]+)/`)
	email    = regexp.MustCompile(`[A-Za-z0-9._%+-]+@([A-Za-z0-9-]+\.)+[A-Za-z]{2,}`)
	// ticketKey is a project key and an issue number, such as ABC-123.
	// The key starts with two letters, so a character class such as [A-Z0-9-] is not a key.
	ticketKey = regexp.MustCompile(`\b[A-Z]{2}[A-Z0-9]{0,8}-[0-9]{1,6}\b`)
	// assignment is password=, token= and the like with a literal value (no spaces, not a variable or a
	// placeholder).
	assignment = regexp.MustCompile(`(?i)\b(password|passwd|pwd|token|secret|api[_-]?key|access[_-]?key)=([^\s"'$<>{}()\[\]` + "`" + `,;&|]{4,})`)
	// longToken is a candidate high-entropy string in a configuration file.
	longToken = regexp.MustCompile(`[A-Za-z0-9+/_=-]{32,}`)
)

// secretShapes are the keys and tokens of the common providers, and private key blocks.
var secretShapes = []struct {
	name string
	re   *regexp.Regexp
}{
	{"Anthropic API key", regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{20,}`)},
	{"OpenAI API key", regexp.MustCompile(`\bsk-(proj-)?[A-Za-z0-9_-]{32,}`)},
	{"GitHub token", regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{30,}`)},
	{"GitHub token", regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{30,}`)},
	{"AWS access key", regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{"Google API key", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`)},
	{"Slack token", regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`)},
	{"Stripe key", regexp.MustCompile(`\b[sr]k_(live|test)_[0-9A-Za-z]{20,}`)},
	{"GitLab token", regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`)},
	{"npm token", regexp.MustCompile(`\bnpm_[A-Za-z0-9]{36}\b`)},
	{"JSON web token", regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)},
	{"private key block", regexp.MustCompile(`-----BEGIN ([A-Z]+ )*PRIVATE KEY( BLOCK)?-----`)},
}

// allowedHomes are the user names a home path may name.
var allowedHomes = map[string]bool{"user": true}

// allowedEmail reports whether an address is an invented one: at example.com and the like, or at a
// reserved top-level domain.
func allowedEmail(addr string) bool {
	_, domain, _ := strings.Cut(strings.ToLower(addr), "@")
	for _, d := range []string{"example.com", "example.org", "example.net", "example.atlassian.net"} {
		if domain == d || strings.HasSuffix(domain, "."+d) {
			return true
		}
	}
	for _, tld := range []string{".example", ".test", ".invalid", ".localhost"} {
		if strings.HasSuffix(domain, tld) {
			return true
		}
	}
	if systemdUnit.MatchString(domain) {
		return true // user@1000.service is a systemd unit, not an address
	}
	return domain == "anthropic.com" && strings.HasPrefix(strings.ToLower(addr), "noreply@")
}

var systemdUnit = regexp.MustCompile(`^[0-9]+\.(service|slice|scope|socket|target|mount|timer)$`)

// allowedKeyPrefixes are the upper-case names followed by a number that are standards, not ticket keys.
var allowedKeyPrefixes = map[string]bool{
	"UTF": true, "SHA": true, "ISO": true, "RFC": true, "AES": true, "HTTP": true, "TLS": true, "SSL": true,
	"X": true, "PEP": true, "ECMA": true, "IEEE": true, "CVE": true, "CWE": true, "GPL": true, "LGPL": true,
	"AGPL": true, "MPL": true, "BSD": true, "CC": true, "UTC": true, "GMT": true, "MD": true, "HMAC": true,
	"PBKDF": true, "ED": true, "P": true, "RSA": true, "ES": true, "HS": true, "RS": true,
	"APP": true, // the invented Jira project key of examples and tests
}

// configExts are the extensions of configuration files, where long high-entropy strings count as secrets.
var configExts = map[string]bool{
	".toml": true, ".yaml": true, ".yml": true, ".ini": true, ".env": true, ".conf": true, ".cfg": true,
	".properties": true, ".json": true,
}

func isConfig(path string) bool {
	base := filepath.Base(path)
	return configExts[filepath.Ext(path)] || base == ".env" || strings.HasPrefix(base, ".env.")
}

// entropy is the Shannon entropy of s in bits per character.
func entropy(s string) float64 {
	counts := map[rune]int{}
	for _, r := range s {
		counts[r]++
	}
	var h float64
	n := float64(len(s))
	for _, c := range counts {
		p := float64(c) / n
		h -= p * math.Log2(p)
	}
	return h
}

// highEntropy reports whether a token looks random: long, mixed letters and digits, and at least 4.5 bits
// per character. Hex digests (at most 4 bits per character) and words joined by dashes do not count.
func highEntropy(tok string) bool {
	tok = strings.Trim(tok, "=-_")
	if len(tok) < 32 {
		return false
	}
	var upper, lower, digit bool
	for _, r := range tok {
		switch {
		case r >= 'A' && r <= 'Z':
			upper = true
		case r >= 'a' && r <= 'z':
			lower = true
		case r >= '0' && r <= '9':
			digit = true
		}
	}
	return upper && lower && digit && entropy(tok) >= 4.5
}

// scan returns the findings of every rule in one file's text. words are the private words, lower case.
func scan(path, text string, words []string) []finding {
	var out []finding
	config := isConfig(path)
	for i, line := range strings.Split(text, "\n") {
		n := i + 1
		add := func(rule, text string) { out = append(out, finding{rule, n, text}) }
		for _, m := range homePath.FindAllStringSubmatch(line, -1) {
			if !allowedHomes[m[1]] {
				add("home path", m[0])
			}
		}
		for _, m := range email.FindAllString(line, -1) {
			if !allowedEmail(m) {
				add("e-mail address", m)
			}
		}
		for _, m := range ticketKey.FindAllString(line, -1) {
			key, _, _ := strings.Cut(m, "-")
			if !allowedKeyPrefixes[key] {
				add("ticket-like key", m)
			}
		}
		for _, s := range secretShapes {
			for _, m := range s.re.FindAllString(line, -1) {
				add(s.name, m)
			}
		}
		for _, m := range assignment.FindAllStringSubmatch(line, -1) {
			add("credential assignment", m[0])
		}
		if config {
			for _, m := range longToken.FindAllString(line, -1) {
				if highEntropy(m) {
					add("high-entropy string", m)
				}
			}
		}
		if len(words) > 0 {
			low := strings.ToLower(line)
			for _, w := range words {
				if strings.Contains(low, w) {
					add("private word", w)
				}
			}
		}
	}
	return out
}

// readPrivateWords reads the optional word list: one word per line, blank lines and # comments skipped.
func readPrivateWords(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var words []string
	for _, line := range strings.Split(string(b), "\n") {
		w := strings.TrimSpace(line)
		if w == "" || strings.HasPrefix(w, "#") {
			continue
		}
		words = append(words, strings.ToLower(w))
	}
	return words, nil
}

// trackedFiles lists the files git tracks under root, relative to it.
func trackedFiles(t *testing.T, root string) []string {
	t.Helper()
	cmd := exec.Command("git", "ls-files", "-z")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Skipf("git ls-files in %s: %v; the check needs a git checkout", root, err)
	}
	var files []string
	for _, f := range strings.Split(string(out), "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files
}

// skipped reports whether the walk skips a file: this file, and a file of replacedInBatch3 while it is unchanged.
func skipped(rel string, content []byte) bool {
	if rel == selfFile {
		return true
	}
	want, ok := replacedInBatch3[rel]
	if !ok {
		return false
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:]) == want
}

// invented reports whether a finding is one of the invented home paths of inventedHomes.
func invented(rel string, f finding) bool {
	return f.rule == "home path" && slices.Contains(inventedHomes[rel], f.text)
}

// TestNoPersonalStrings walks every tracked file and fails on each finding, with the file and line.
func TestNoPersonalStrings(t *testing.T) {
	t.Parallel()
	root := moduleRoot()
	words, err := readPrivateWords(filepath.Join(root, privateWordsFile))
	if err != nil {
		t.Fatal(err)
	}
	files := trackedFiles(t, root)
	if len(files) == 0 {
		t.Fatal("git ls-files listed no file")
	}
	var bad []string
	seenInvented := map[string]bool{}
	for _, rel := range files {
		if rel == privateWordsFile {
			continue
		}
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			if os.IsNotExist(err) {
				continue // deleted in the working tree, not yet committed
			}
			t.Fatal(err)
		}
		if bytes.IndexByte(b, 0) >= 0 || skipped(rel, b) {
			continue // binary, or replaced in this batch
		}
		for _, f := range scan(rel, string(b), words) {
			if invented(rel, f) {
				seenInvented[rel+" "+f.text] = true
				continue
			}
			bad = append(bad, rel+":"+f.String())
		}
	}
	for rel, homes := range inventedHomes {
		for _, h := range homes {
			if !seenInvented[rel+" "+h] {
				t.Logf("%s no longer holds %s; remove it from inventedHomes", rel, h)
			}
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("%d personal or secret strings in tracked files; replace them with invented ones "+
			"(/home/user, example-app, user@example.com):\n%s", len(bad), strings.Join(bad, "\n"))
	}
}

// The invented examples. Each secret is built from parts so no provider's scanner mistakes this file for a
// leak; none of them is or was a real credential.
var (
	exAnthropic = "sk-" + "ant-api03-" + "Zq7xR2mK9vL4pW8nT3bY6cH1dF5gJ0sA"
	exOpenAI    = "sk-" + "proj-" + "Qw3Er5Ty7Ui9Op1As3Df5Gh7Jk9Lz2Xc4Vb6Nm8"
	exGitHub    = "gh" + "p_" + "aB3dE5fG7hJ9kL1mN3pQ5rS7tU9vW1xY3zA5b"
	exGitHubPAT = "github" + "_pat_" + "11ABCDEFG0123456789_abcdefghijklmnopqrstuvwxyz"
	exAWS       = "AK" + "IA" + "Q7ZX3MPLE4R9T2WV"
	exGoogle    = "AI" + "za" + "Sy9Xq3Wv7Lm2Kp8Rt5Nb1Hc6Jd4Fg0Ze-Uy"
	exSlack     = "xo" + "xb-" + "1234567890-abcdEFGHijkl"
	exStripe    = "sk" + "_live_" + "4eC39HqLyjWDarjtT1zdp7dc"
	exGitLab    = "gl" + "pat-" + "x7Yq2Wm9Kc4Rt8Lp3Nv6"
	exNpm       = "np" + "m_" + "a1B2c3D4e5F6g7H8i9J0k1L2m3N4o5P6q7R8"
	exJWT       = "ey" + "JhbGciOiJIUzI1NiJ9." + "ey" + "JzdWIiOiJleGFtcGxlIn0." + "c2lnbmF0dXJlLWV4YW1wbGU"
	exKeyBlock  = "-----" + "BEGIN OPENSSH " + "PRIVATE KEY-----"
	exHome      = "/ho" + "me/" + "jdoe/" + "projects/example-app"
	exEmail     = "jane.doe" + "@" + "mail-provider.net"
	exTicket    = "Fixes " + "ABC" + "-1234" + " in the parser"
	exPassword  = "url = https://example.com/?pass" + "word=" + "hunter22"
	exToken     = "TOK" + "EN=" + "abcd1234efgh"
	exEntropy   = "secret_value = \"" + "Xk9vQ2mL7pR4tW8nZ3bY6cH1dF5gJ0sAeKuV" + "\""
)

// TestPersonalStringRules: each rule finds its invented example and stays quiet on its look-alikes.
func TestPersonalStringRules(t *testing.T) {
	fullSet(t)
	cases := []struct {
		name, path, text, rule string
	}{
		{"anthropic", "main.go", "key := \"" + exAnthropic + "\"", "Anthropic API key"},
		{"openai", "main.go", exOpenAI, "OpenAI API key"},
		{"github", "ci.sh", "export GH=" + exGitHub, "GitHub token"},
		{"github pat", "ci.sh", exGitHubPAT, "GitHub token"},
		{"aws", "notes.md", "the key " + exAWS + " here", "AWS access key"},
		{"google", "app.js", exGoogle, "Google API key"},
		{"slack", "notes.md", exSlack, "Slack token"},
		{"stripe", "pay.go", exStripe, "Stripe key"},
		{"gitlab", "notes.md", exGitLab, "GitLab token"},
		{"npm", ".npmrc.txt", exNpm, "npm token"},
		{"jwt", "notes.md", exJWT, "JSON web token"},
		{"key block", "id.txt", exKeyBlock, "private key block"},
		{"home path", "README.md", "cd " + exHome, "home path"},
		{"email", "README.md", "write to " + exEmail, "e-mail address"},
		{"ticket", "CHANGES.md", exTicket, "ticket-like key"},
		{"password", "notes.md", exPassword, "credential assignment"},
		{"token", "deploy.sh", exToken, "credential assignment"},
		{"entropy in config", "settings.toml", exEntropy, "high-entropy string"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := scan(c.path, c.text, nil)
			found := false
			for _, f := range got {
				found = found || f.rule == c.rule
			}
			if !found {
				t.Errorf("scan(%q) = %v, want a %q finding", c.text, got, c.rule)
			}
		})
	}

	clean := []struct{ name, path, text string }{
		{"user home", "README.md", "cd /home/user/example-app"},
		{"home glob", "Makefile", "ls /home/*/bin/go"},
		{"example email", "harness.go", "GIT_AUTHOR_EMAIL=e2e@example.com"},
		{"standards", "notes.md", "UTF-8 text, SHA-256 sums, RFC-3339 times, ISO-8601 dates"},
		{"character class", "x_test.go", "regexp `[A-Z0-9-]` and [A-Z0-9]+-[0-9]+"},
		{"systemd unit", "mem.go", "user@1000.service and user-1000.slice"},
		{"go assignment", "main.go", "token = strings.TrimSpace(token)"},
		{"shell variable", "run.sh", "TOKEN=$(cat file) password=\"$PW\" token=<value>"},
		{"hex digest in config", "sums.json", `{"sha": "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"}`},
		{"entropy outside config", "main.go", "x := \"Xk9vQ2mL7pR4tW8nZ3bY6cH1dF5gJ0sAeKuV\""},
		{"dashed words in config", "c.yaml", "name: the-long-name-of-an-example-app-with-words"},
	}
	for _, c := range clean {
		t.Run("clean/"+c.name, func(t *testing.T) {
			if got := scan(c.path, c.text, nil); len(got) > 0 {
				t.Errorf("scan(%q) = %v, want nothing", c.text, got)
			}
		})
	}
}

// TestPersonalStringPrivateWords: every word of .private-words is found, in any case; comments and blank
// lines are not words; a missing file means no words.
func TestPersonalStringPrivateWords(t *testing.T) {
	fullSet(t)
	dir := t.TempDir()
	path := filepath.Join(dir, privateWordsFile)
	if words, err := readPrivateWords(path); err != nil || words != nil {
		t.Fatalf("missing file: %q %v, want no words", words, err)
	}
	if err := os.WriteFile(path, []byte("# a comment\n\nZorblax\n  quuxcorp  \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	words, err := readPrivateWords(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(words, ",") != "zorblax,quuxcorp" {
		t.Fatalf("words %q, want zorblax and quuxcorp", words)
	}
	got := scan("notes.md", "first line\nbuilt for ZORBLAX and QuuxCorp\n", words)
	if len(got) != 2 || got[0].line != 2 || got[0].rule != "private word" {
		t.Errorf("scan = %v, want two private words on line 2", got)
	}
	if got := scan("notes.md", "nothing here", words); len(got) != 0 {
		t.Errorf("scan = %v, want nothing", got)
	}
}

// TestPersonalStringSkips: the check skips this file, and a replaced file only while its content is the
// pinned one.
func TestPersonalStringSkips(t *testing.T) {
	fullSet(t)
	if !skipped(selfFile, []byte("anything")) {
		t.Errorf("%s is not skipped", selfFile)
	}
	if skipped("internal/e2e/harness.go", nil) {
		t.Error("a file outside the list is skipped")
	}
	if skipped("README.md", []byte("# a rewritten README\n")) {
		t.Error("a rewritten README.md is skipped")
	}
	for rel, sum := range replacedInBatch3 {
		if len(sum) != 64 {
			t.Errorf("%s: %q is not a SHA-256", rel, sum)
		}
	}
	if !invented("internal/dockerx/dockerx_test.go", finding{rule: "home path", text: "/home/u/"}) ||
		invented("internal/dockerx/dockerx_test.go", finding{rule: "home path", text: "/home/jdoe/"}) ||
		invented("README.md", finding{rule: "home path", text: "/home/u/"}) {
		t.Error("inventedHomes does not hold exactly its files and paths")
	}
}
