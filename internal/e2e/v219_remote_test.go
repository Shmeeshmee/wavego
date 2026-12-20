package e2e

// The end-to-end test of v2.19 (a phone on the remote listener), with the real binary: `wavego serve --remote`
// prints its certificate's fingerprint; an HTTPS client that trusts only that fingerprint is refused without a
// paired device's cookie, pairs with the code of `wavego pair`, reads the Queue and answers a waiting question
// with the page's token; after `wavego pair --remove` it is refused again (SPEC P1, P2).

import (
	"bufio"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
)

// The device name the test's phone pairs with, and the sentence the remote listener answers an unpaired request.
const (
	phoneName    = "e2e phone"
	unpairedPage = "This page is paired by QR code from the wavego settings on the computer."
)

var (
	remoteLine = regexp.MustCompile(`remote on (\S+) for paired phones at https://(\S+?)/; certificate SHA-256 ([0-9A-F:]+),`)
	pairURL    = regexp.MustCompile(`Open on the phone: (https://\S+)`)
	pairFP     = regexp.MustCompile(`Certificate SHA-256: (\S+)`)
	metaToken  = regexp.MustCompile(`<meta name="wavego-token" content="([0-9a-f]+)">`)
)

// remoteServe is a running `wavego serve --remote`: the loopback page, the remote listener's bound address, the
// public address it was given and the certificate's fingerprint it printed.
type remoteServe struct {
	base, addr, public, fingerprint string
}

// freePort returns a loopback port nothing listens on at the moment.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// serveRemote starts `wavego serve --addr 127.0.0.1:0 --remote 127.0.0.1:0 --public <public>` and waits for
// both of its address lines. The server is interrupted and waited for when the test ends.
func serveRemote(t *testing.T, h *Harness, public string) remoteServe {
	t.Helper()
	cmd := exec.Command(h.Wavego, "serve", "--addr", "127.0.0.1:0", "--remote", "127.0.0.1:0", "--public", public)
	cmd.Dir = h.Repo
	cmd.Env = h.Env
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var errb strings.Builder
	cmd.Stderr = &errb
	if err := cmd.Start(); err != nil {
		t.Fatalf("e2e: wavego serve --remote: %v", err)
	}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = cmd.Process.Signal(syscall.SIGINT)
			done := make(chan struct{})
			go func() { _ = cmd.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				_ = cmd.Process.Kill()
				<-done
			}
		})
	}
	t.Cleanup(stop)
	got := make(chan remoteServe, 1)
	go func() {
		var rs remoteServe
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			if m := servingLine.FindStringSubmatch(sc.Text()); m != nil {
				rs.base = strings.TrimSuffix(m[1], "/")
			}
			if m := remoteLine.FindStringSubmatch(sc.Text()); m != nil {
				rs.addr, rs.public, rs.fingerprint = m[1], m[2], m[3]
			}
			if rs.base != "" && rs.addr != "" {
				got <- rs
				break
			}
		}
		_, _ = io.Copy(io.Discard, out)
	}()
	select {
	case rs := <-got:
		return rs
	case <-time.After(30 * time.Second):
		stop()
		t.Fatalf("e2e: wavego serve --remote printed no remote line; stderr:\n%s", errb.String())
		return remoteServe{}
	}
}

// fingerprintOf is the SHA-256 of a certificate's DER bytes in the form serve prints: upper-case hex pairs
// joined by colons.
func fingerprintOf(der []byte) string {
	sum := sha256.Sum256(der)
	s := strings.ToUpper(hex.EncodeToString(sum[:]))
	parts := make([]string, 0, len(sum))
	for i := 0; i < len(s); i += 2 {
		parts = append(parts, s[i:i+2])
	}
	return strings.Join(parts, ":")
}

// phoneClient is an HTTPS client that trusts the one certificate whose fingerprint is fp, as a person does who
// compares the fingerprint by eye, and keeps the cookies it is given.
func phoneClient(t *testing.T, fp string) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	tr := &http.Transport{TLSClientConfig: &tls.Config{
		InsecureSkipVerify: true, // the self-signed certificate is checked by its fingerprint below
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("no certificate")
			}
			if got := fingerprintOf(cs.PeerCertificates[0].Raw); got != fp {
				return errors.New("certificate SHA-256 " + got + ", want " + fp)
			}
			return nil
		},
	}}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr, Jar: jar, Timeout: time.Minute}
}

// phoneDo sends one request with the phone's client and returns the status, the response and the body.
func phoneDo(t *testing.T, c *http.Client, method, u, tok, body string) (int, *http.Response, string) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, u, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if tok != "" {
		req.Header.Set("X-Wavego-Token", tok)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, u, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp, string(b)
}

// assertRefused checks the remote listener answers path with 401 and the short unpaired page.
func assertRefused(t *testing.T, c *http.Client, base, path, when string) {
	t.Helper()
	code, _, body := phoneDo(t, c, "GET", base+path, "", "")
	if code != http.StatusUnauthorized || !strings.Contains(body, unpairedPage) {
		t.Errorf("%s: GET %s on the remote listener: %d\n%s\nwant 401 with %q", when, path, code, body, unpairedPage)
	}
}

// TestE2EV219PairPhone: with a question waiting, `wavego serve --remote 127.0.0.1:0 --public 127.0.0.1:<port>`
// prints the remote listener and its fingerprint. A client that trusts only that fingerprint is refused (401,
// the short page) on the Queue; a client that trusts another one cannot connect. `wavego pair` gives the
// public address with a code after # and the same fingerprint; posting the code to /pair gives the device's
// cookie (Secure, HttpOnly, SameSite=Strict) and a second use of the code is refused. Paired, the client reads
// the Queue with "remote on" in the header and answers the question through the remote listener with the
// page's token, which continues the package to the end of the run; `wavego pair --list` shows the device and
// devices.json is 0600. After `wavego pair --remove` the same cookie is refused at once (SPEC P1, P2).
func TestE2EV219PairPhone(t *testing.T) {
	fullSet(t)
	t.Parallel()
	h := New(t)
	_, qid := askWhileSiblingFinishes(t, h)

	public := "127.0.0.1:" + strconv.Itoa(freePort(t))
	rs := serveRemote(t, h, public)
	if rs.public != public {
		t.Errorf("serve prints the public address %q, want %q", rs.public, public)
	}
	remote := "https://" + rs.addr

	// Another certificate's fingerprint: the handshake fails before any request is sent.
	other := phoneClient(t, strings.Repeat("00:", 31)+"00")
	if resp, err := other.Get(remote + "/"); err == nil {
		resp.Body.Close()
		t.Errorf("a client trusting another fingerprint got %d from the remote listener, want a failed handshake", resp.StatusCode)
	}

	phone := phoneClient(t, rs.fingerprint)
	assertRefused(t, phone, remote, "/", "before pairing")
	assertRefused(t, phone, remote, "/api/queue", "before pairing")

	out := mustRun(t, h, 0, "pair")
	m := pairURL.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("wavego pair printed no address:\n%s", out)
	}
	prefix := "https://" + public + "/pair#"
	code, ok := strings.CutPrefix(m[1], prefix)
	if !ok || code == "" {
		t.Fatalf("wavego pair gives %s, want %s<code>", m[1], prefix)
	}
	if f := pairFP.FindStringSubmatch(out); f == nil || f[1] != rs.fingerprint {
		t.Errorf("wavego pair shows the fingerprint %v, want the one serve printed, %s:\n%s", f, rs.fingerprint, out)
	}

	if st, _, body := phoneDo(t, phone, "GET", remote+"/pair", "", ""); st != http.StatusOK {
		t.Errorf("GET /pair before pairing: %d, want 200\n%s", st, body)
	}
	pairBody, _ := json.Marshal(map[string]string{"code": code, "name": phoneName})
	st, resp, body := phoneDo(t, phone, "POST", remote+"/pair", "", string(pairBody))
	if st != http.StatusOK {
		t.Fatalf("POST /pair with the code: %d %s, want 200", st, body)
	}
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == "wavego_device" {
			cookie = c
		}
	}
	if cookie == nil || cookie.Value == "" || !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" {
		t.Fatalf("POST /pair set the cookie %+v, want wavego_device, Secure, HttpOnly, SameSite=Strict, path /", cookie)
	}
	again := phoneClient(t, rs.fingerprint)
	if st, _, body := phoneDo(t, again, "POST", remote+"/pair", "", string(pairBody)); st != http.StatusUnauthorized {
		t.Errorf("the code used a second time: %d %s, want 401", st, body)
	}

	// Paired: the Queue, as a page and as JSON.
	st, _, body = phoneDo(t, phone, "GET", remote+"/", "", "")
	if st != http.StatusOK || !strings.Contains(body, "remote on") {
		t.Fatalf("the Queue on the remote listener once paired: %d, want 200 with \"remote on\" in the header\n%s", st, body)
	}
	st, resp, body = phoneDo(t, phone, "GET", remote+"/api/queue", "", "")
	if st != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" || !json.Valid([]byte(body)) {
		t.Errorf("GET /api/queue once paired: %d %s\n%s", st, resp.Header.Get("Content-Type"), body)
	}

	// The waiting question, answered through the remote listener.
	st, _, body = phoneDo(t, phone, "GET", remote+"/questions", "", "")
	tm := metaToken.FindStringSubmatch(body)
	if st != http.StatusOK || tm == nil {
		t.Fatalf("GET /questions on the remote listener: %d, want 200 with the page's token\n%s", st, body)
	}
	var page struct {
		Waiting []struct {
			ID         string `json:"id"`
			AnswerPath string `json:"answer_path"`
		} `json:"waiting"`
	}
	st, _, body = phoneDo(t, phone, "GET", remote+"/api/questions", "", "")
	if st != http.StatusOK || json.Unmarshal([]byte(body), &page) != nil {
		t.Fatalf("GET /api/questions on the remote listener: %d\n%s", st, body)
	}
	path := ""
	for _, w := range page.Waiting {
		if w.ID == qid {
			path = w.AnswerPath
		}
	}
	if path == "" {
		t.Fatalf("/api/questions on the remote listener does not list %s:\n%s", qid, body)
	}
	const answer = "Dollars, from the phone."
	answerBody, _ := json.Marshal(map[string]string{"text": answer, "verdict": "answer"})
	if st, _, body := phoneDo(t, phone, "POST", remote+path, "", string(answerBody)); st != http.StatusForbidden {
		t.Errorf("an answer from the phone without the page's token: %d %s, want 403", st, body)
	}
	if st, _, body := phoneDo(t, phone, "POST", remote+path, tm[1], string(answerBody)); st != http.StatusOK {
		t.Fatalf("POST %s from the phone with the token: %d %s, want 200", path, st, body)
	}
	waitFor(t, h, "the run to finish after the phone's answer", finishedRuns(1))
	assertFinished(t, h)
	assertContinued(t, h, answer, core.AnsweredByPage)

	if out := mustRun(t, h, 0, "pair", "--list"); !strings.Contains(out, phoneName) {
		t.Errorf("wavego pair --list does not show %q:\n%s", phoneName, out)
	}
	if fi, err := os.Stat(filepath.Join(h.Home, "devices.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("devices.json: %v %v, want mode 0600", fi, err)
	}

	mustRun(t, h, 0, "pair", "--remove", phoneName)
	assertRefused(t, phone, remote, "/", "after pair --remove")
	assertRefused(t, phone, remote, "/api/queue", "after pair --remove")
	if out := mustRun(t, h, 0, "pair", "--list"); strings.Contains(out, phoneName) {
		t.Errorf("wavego pair --list still shows %q after --remove:\n%s", phoneName, out)
	}
}
