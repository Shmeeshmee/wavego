package web

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/store"
)

// fakePairing is a Pairing kept in memory: codes are single use, tokens map to devices, and limited addresses
// are refused.
type fakePairing struct {
	mu       sync.Mutex
	n        int
	codes    map[string]bool
	tokens   map[string]Device
	limited  map[string]bool
	checks   int
	failures int
}

func newFakePairing() *fakePairing {
	return &fakePairing{codes: map[string]bool{}, tokens: map[string]Device{}, limited: map[string]bool{}}
}

func (f *fakePairing) NewCode() (string, time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	code := strings.Repeat("c", 40) + string(rune('A'+f.n))
	f.codes[code] = true
	return code, time.Date(2026, 12, 20, 10, 10, 0, 0, time.UTC), nil
}

func (f *fakePairing) Pair(code, name, from string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.codes[code] {
		f.failures++
		return "", errors.New("bad code")
	}
	delete(f.codes, code)
	f.n++
	tok := strings.Repeat("t", 40) + string(rune('A'+f.n))
	f.tokens[tok] = Device{Name: name, Paired: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)}
	return tok, nil
}

func (f *fakePairing) Check(token, from string) (Device, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checks++
	d, ok := f.tokens[token]
	if !ok {
		f.failures++
	}
	return d, ok
}

func (f *fakePairing) Devices() ([]Device, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Device
	for _, d := range f.tokens {
		out = append(out, d)
	}
	return out, nil
}

func (f *fakePairing) Remove(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for t, d := range f.tokens {
		if d.Name == name {
			delete(f.tokens, t)
			return nil
		}
	}
	return errors.New("no device " + name)
}

func (f *fakePairing) Limited(from string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.limited[from]
}

// addDevice pairs a device directly and returns its token.
func (f *fakePairing) addDevice(t *testing.T, name string) string {
	t.Helper()
	code, _, _ := f.NewCode()
	tok, err := f.Pair(code, name, "test")
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// remoteServers is a page with a remote listener over fake pairing: the loopback listener as a plain httptest
// server and the remote one as an httptest TLS server.
type remoteServers struct {
	s        *Server
	p        *fakePairing
	loop     *httptest.Server
	remote   *httptest.Server
	uris     []string // the request lines the remote listener saw
	mu       sync.Mutex
	errorLog bytes.Buffer
}

func newRemoteServers(t *testing.T) *remoteServers {
	t.Helper()
	st, err := store.OpenWith(t.TempDir(), store.Options{NoSync: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	cfg := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfg, []byte(settingsConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	rs := &remoteServers{p: newFakePairing()}
	rs.s, err = New(Options{Store: st, Token: testToken, ConfigPath: cfg, TotalMem: 64 << 30, Location: time.UTC,
		Remote: &Remote{Pairing: rs.p, Public: "phone.example:7443", Fingerprint: "AB:CD", NotAfter: time.Date(2028, 12, 20, 0, 0, 0, 0, time.UTC),
			QR: func(text string) (string, error) { return "<svg>" + text + "</svg>", nil }}})
	if err != nil {
		t.Fatal(err)
	}
	rs.loop = httptest.NewServer(rs.s)
	t.Cleanup(rs.loop.Close)
	h := rs.s.RemoteHandler()
	rs.remote = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rs.mu.Lock()
		rs.uris = append(rs.uris, r.Method+" "+r.RequestURI)
		rs.mu.Unlock()
		h.ServeHTTP(w, r)
	}))
	rs.remote.Config.ErrorLog = log.New(&rs.errorLog, "", 0)
	rs.remote.StartTLS()
	t.Cleanup(rs.remote.Close)
	return rs
}

// do sends a request to srv with the device cookie (when given), the page's token (when given) and a body.
func do(t *testing.T, srv *httptest.Server, method, path, cookie, token, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: DeviceCookie, Value: cookie})
	}
	if token != "" {
		req.Header.Set(TokenHeader, token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	c := srv.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func bodyOf(t *testing.T, resp *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// remoteRoutes are a request to every route of the page.
var remoteRoutes = []struct{ method, path string }{
	{"GET", "/"}, {"GET", "/api/queue"}, {"GET", "/overview"}, {"GET", "/api/overview"}, {"GET", "/settings"},
	{"GET", "/api/settings"}, {"GET", "/tickets"}, {"GET", "/api/tickets"}, {"GET", "/questions"}, {"GET", "/api/questions"},
	{"GET", "/flows"}, {"GET", "/api/flows"}, {"GET", "/api/views"}, {"GET", "/graphs"}, {"GET", "/weekly"}, {"GET", "/compare"},
	{"GET", "/static/style.css"}, {"GET", "/static/app.js"}, {"GET", "/runs/r1"}, {"GET", "/api/runs/r1"}, {"GET", "/runs/r1/1.1"},
	{"GET", "/runs/r1/timeline"}, {"GET", "/runs/r1/plan"}, {"GET", "/runs/r1/plan/SPEC.md"}, {"GET", "/runs/r1/1.1/checks/x.log"},
	{"GET", "/runs/r1/1.1/containers"}, {"GET", "/nothing/here"},
	{"POST", "/api/settings"}, {"POST", "/api/views"}, {"POST", "/api/views/remove"}, {"POST", "/api/runs/r1/stop"},
	{"POST", "/api/runs/r1/resume"}, {"POST", "/api/runs/r1/cancel"}, {"POST", "/api/questions/q1/answer"}, {"POST", "/api/flows"},
	{"POST", "/api/pair"}, {"POST", "/api/devices/remove"},
}

// TestRemoteNeedsDeviceCookie shows every route of the remote listener is refused with 401 and the short page
// without a paired device's cookie or with a wrong one, and answered as on loopback with a valid cookie.
func TestRemoteNeedsDeviceCookie(t *testing.T) {
	rs := newRemoteServers(t)
	tok := rs.p.addDevice(t, "my phone")
	for _, rt := range remoteRoutes {
		for _, cookie := range []string{"", "wrong"} {
			resp := do(t, rs.remote, rt.method, rt.path, cookie, testToken, "{}")
			if b := bodyOf(t, resp); resp.StatusCode != http.StatusUnauthorized || !strings.Contains(b, unpairedText) {
				t.Fatalf("%s %s cookie %q: %d %s", rt.method, rt.path, cookie, resp.StatusCode, b)
			}
		}
		resp := do(t, rs.remote, rt.method, rt.path, tok, "", "")
		if resp.StatusCode == http.StatusUnauthorized {
			t.Fatalf("%s %s with the cookie: 401 %s", rt.method, rt.path, bodyOf(t, resp))
		}
		loop := do(t, rs.loop, rt.method, rt.path, "", "", "")
		if rt.method == "GET" && resp.StatusCode != loop.StatusCode {
			t.Fatalf("%s %s: remote %d, loopback %d", rt.method, rt.path, resp.StatusCode, loop.StatusCode)
		}
	}
	if resp := do(t, rs.remote, "GET", "/", tok, "", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / with the cookie: %d", resp.StatusCode)
	}
}

// TestPairTakesCodeOnce shows GET /pair answers without a cookie, POST /pair takes a valid code once and
// sets the device cookie with every attribute, and the cookie then opens the page.
func TestPairTakesCodeOnce(t *testing.T) {
	rs := newRemoteServers(t)
	resp := do(t, rs.remote, "GET", "/pair", "", "", "")
	page := bodyOf(t, resp)
	if resp.StatusCode != http.StatusOK || !strings.Contains(page, "location.hash") || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sha256-") {
		t.Fatalf("GET /pair: %d %q\n%s", resp.StatusCode, resp.Header.Get("Content-Security-Policy"), page)
	}
	code, _, _ := rs.p.NewCode()
	resp = do(t, rs.remote, "POST", "/pair", "", "", `{"code":"`+code+`","name":"  Linux armv8l\n"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /pair: %d %s", resp.StatusCode, bodyOf(t, resp))
	}
	cs := resp.Cookies()
	if len(cs) != 1 {
		t.Fatalf("cookies %v", cs)
	}
	c := cs[0]
	if c.Name != DeviceCookie || c.Value == "" || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" ||
		c.MaxAge != 365*24*3600 || c.Expires.IsZero() {
		t.Fatalf("cookie %+v", c)
	}
	raw := resp.Header.Get("Set-Cookie")
	for _, want := range []string{"Secure", "HttpOnly", "SameSite=Strict", "Path=/", "Max-Age=31536000"} {
		if !strings.Contains(raw, want) {
			t.Fatalf("Set-Cookie %q lacks %s", raw, want)
		}
	}
	if d, _ := rs.p.Devices(); len(d) != 1 || d[0].Name != "Linux armv8l" {
		t.Fatalf("devices %+v", d)
	}
	if resp := do(t, rs.remote, "GET", "/", c.Value, "", ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / with the new cookie: %d", resp.StatusCode)
	}
	resp = do(t, rs.remote, "POST", "/pair", "", "", `{"code":"`+code+`","name":"again"}`)
	if resp.StatusCode != http.StatusUnauthorized || len(resp.Cookies()) != 0 {
		t.Fatalf("second use: %d %v", resp.StatusCode, resp.Cookies())
	}
	if resp := do(t, rs.remote, "POST", "/pair", "", "", `not json`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad body: %d", resp.StatusCode)
	}
	if resp := do(t, rs.loop, "GET", "/pair", "", "", ""); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("/pair on loopback: %d", resp.StatusCode)
	}
}

// TestRemoteWriteGuard shows a write on the remote listener is let through with the device cookie and the
// page's token, and refused without either or from a foreign origin.
func TestRemoteWriteGuard(t *testing.T) {
	rs := newRemoteServers(t)
	tok := rs.p.addDevice(t, "phone")
	body := `{"memory.max_sessions": 2}`
	if resp := do(t, rs.remote, "POST", "/api/settings", tok, testToken, body); resp.StatusCode != http.StatusOK {
		t.Fatalf("cookie and token: %d %s", resp.StatusCode, bodyOf(t, resp))
	}
	if resp := do(t, rs.remote, "POST", "/api/settings", tok, "", body); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cookie without token: %d", resp.StatusCode)
	}
	if resp := do(t, rs.remote, "POST", "/api/settings", tok, strings.Repeat("0", 64), body); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("cookie with a wrong token: %d", resp.StatusCode)
	}
	if resp := do(t, rs.remote, "POST", "/api/settings", "", testToken, body); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("token without cookie: %d", resp.StatusCode)
	}
	for origin, want := range map[string]int{"https://evil.example": http.StatusForbidden, rs.remote.URL: http.StatusOK} {
		req, _ := http.NewRequest("POST", rs.remote.URL+"/api/settings", strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: DeviceCookie, Value: tok})
		req.Header.Set(TokenHeader, testToken)
		req.Header.Set("Origin", origin)
		resp, err := rs.remote.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("origin %s: %d, want %d", origin, resp.StatusCode, want)
		}
	}
	// The loopback listener's rule is unchanged: a cookie does not stand in for a loopback host there.
	rec := postSettings(rs.s, body, "192.168.1.5:7878", "", testToken)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "loopback") {
		t.Fatalf("non-loopback host on the loopback handler: %d %s", rec.Code, rec.Body.String())
	}
}

// TestSettingsPairBoxOnlyOnLoopback shows the Pair a phone box and the device list are on the loopback
// listener's Settings page only, and making a code or removing a device is refused on the remote one.
func TestSettingsPairBoxOnlyOnLoopback(t *testing.T) {
	rs := newRemoteServers(t)
	tok := rs.p.addDevice(t, "kitchen phone")
	loop := bodyOf(t, do(t, rs.loop, "GET", "/settings", "", "", ""))
	for _, want := range []string{`id="settings-remote"`, "kitchen phone", "Remove", "AB:CD", "https://phone.example:7443/", "/static/remote.js", "2028-12-20"} {
		if !strings.Contains(loop, want) {
			t.Fatalf("loopback settings lack %q", want)
		}
	}
	remote := bodyOf(t, do(t, rs.remote, "GET", "/settings", tok, "", ""))
	if !strings.Contains(remote, `id="settings-head"`) {
		t.Fatalf("remote settings page:\n%s", remote)
	}
	for _, not := range []string{`id="settings-remote"`, "kitchen phone", "pair-make", "remote.js"} {
		if strings.Contains(remote, not) {
			t.Fatalf("remote settings show %q", not)
		}
	}
	for _, path := range []string{"/api/pair", "/api/devices/remove"} {
		if resp := do(t, rs.remote, "POST", path, tok, testToken, `{"name":"kitchen phone"}`); resp.StatusCode != http.StatusForbidden {
			t.Fatalf("remote %s: %d", path, resp.StatusCode)
		}
	}
	resp := do(t, rs.loop, "POST", "/api/pair", "", testToken, "")
	var got map[string]string
	if err := json.Unmarshal([]byte(bodyOf(t, resp)), &got); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("loopback /api/pair: %d %v", resp.StatusCode, err)
	}
	if !strings.HasPrefix(got["url"], "https://phone.example:7443/pair#") || len(got["url"]) < len("https://phone.example:7443/pair#")+40 ||
		!strings.HasPrefix(got["qr"], "data:image/svg+xml;base64,") || got["fingerprint"] != "AB:CD" || got["expires_text"] != "10:10" {
		t.Fatalf("pair code answer %v", got)
	}
	if resp := do(t, rs.loop, "POST", "/api/pair", "", "", ""); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("loopback /api/pair without the token: %d", resp.StatusCode)
	}
	resp = do(t, rs.loop, "POST", "/api/devices/remove", "", testToken, `{"name":"kitchen phone"}`)
	if b := bodyOf(t, resp); resp.StatusCode != http.StatusOK || strings.Contains(b, "kitchen phone") {
		t.Fatalf("remove: %d %s", resp.StatusCode, b)
	}
	if resp := do(t, rs.remote, "GET", "/", tok, "", ""); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a removed device still opens the page: %d", resp.StatusCode)
	}
}

// TestSettingsRemoteOff shows the loopback Settings page says the remote listener is off without one, and
// making a code is refused.
func TestSettingsRemoteOff(t *testing.T) {
	t.Parallel()
	s := newStubServer(t)
	req := httptest.NewRequest("GET", "/settings", nil)
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `id="remote-off"`) || strings.Contains(rec.Body.String(), "pair-make") {
		t.Fatalf("settings without a remote listener:\n%s", rec.Body.String())
	}
	req = httptest.NewRequest("POST", "/api/pair", nil)
	req.Host = "127.0.0.1:7878"
	req.Header.Set(TokenHeader, testToken)
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "--remote") {
		t.Fatalf("pair without remote: %d %s", rec.Code, rec.Body.String())
	}
	if h := s.RemoteHandler(); h == nil {
		t.Fatal("no handler")
	}
}

// TestRemoteRateLimit shows an address the store holds back gets 429 on the page and on POST /pair.
func TestRemoteRateLimit(t *testing.T) {
	rs := newRemoteServers(t)
	tok := rs.p.addDevice(t, "phone")
	rs.p.limited["127.0.0.1"] = true
	if resp := do(t, rs.remote, "GET", "/", tok, "", ""); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("GET /: %d", resp.StatusCode)
	}
	code, _, _ := rs.p.NewCode()
	if resp := do(t, rs.remote, "POST", "/pair", "", "", `{"code":"`+code+`"}`); resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("POST /pair: %d", resp.StatusCode)
	}
	if !rs.p.codes[code] {
		t.Fatal("a limited address used a code")
	}
}

// TestPairCodeNeverInRequestLineOrLog shows a whole pairing, from the Settings box to the phone's cookie,
// never puts the code in a request line of the remote listener or in its log.
func TestPairCodeNeverInRequestLineOrLog(t *testing.T) {
	rs := newRemoteServers(t)
	var got map[string]string
	if err := json.Unmarshal([]byte(bodyOf(t, do(t, rs.loop, "POST", "/api/pair", "", testToken, ""))), &got); err != nil {
		t.Fatal(err)
	}
	_, code, ok := strings.Cut(got["url"], "#")
	if !ok || code == "" {
		t.Fatalf("url %q", got["url"])
	}
	// The phone opens the address: the fragment stays in the browser, so only the path is requested.
	before, _, _ := strings.Cut(got["url"], "#")
	if !strings.HasSuffix(before, "/pair") {
		t.Fatalf("url %q", got["url"])
	}
	do(t, rs.remote, "GET", "/pair", "", "", "")
	resp := do(t, rs.remote, "POST", "/pair", "", "", `{"code":"`+code+`","name":"phone"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /pair: %d", resp.StatusCode)
	}
	do(t, rs.remote, "POST", "/pair", "", "", `{"code":"`+code+`","name":"phone"}`)
	do(t, rs.remote, "GET", "/", resp.Cookies()[0].Value, "", "")
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if len(rs.uris) < 4 {
		t.Fatalf("request lines %v", rs.uris)
	}
	for _, u := range rs.uris {
		if strings.Contains(u, code) {
			t.Fatalf("request line %q holds the code", u)
		}
	}
	if strings.Contains(rs.errorLog.String(), code) {
		t.Fatalf("log holds the code: %s", rs.errorLog.String())
	}
}

// TestHeaderSaysRemoteOn shows every page's data says the remote listener is on while it is, on both
// listeners, and not without one.
func TestHeaderSaysRemoteOn(t *testing.T) {
	rs := newRemoteServers(t)
	var pd pageData
	rs.s.frame(&pd)
	if !pd.Remote {
		t.Fatal("remote listener on, pageData.Remote false")
	}
	var off pageData
	newStubServer(t).frame(&off)
	if off.Remote {
		t.Fatal("no remote listener, pageData.Remote true")
	}
}

// TestRemoteCertMadeOnceAndReused shows the certificate is made the first time (ECDSA P-256, two years, the
// names given, the key mode 0600) and the same one is loaded after.
func TestRemoteCertMadeOnceAndReused(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "wavego", "remote")
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	c1, made, err := RemoteCert(dir, []string{"localhost", "phone.example", "192.0.2.7", "[2001:db8::1]"}, now)
	if err != nil || !made {
		t.Fatalf("first: made %v, %v", made, err)
	}
	fi, err := os.Stat(filepath.Join(dir, KeyFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key.pem: %v %v", fi, err)
	}
	if _, err := os.Stat(filepath.Join(dir, CertFile)); err != nil {
		t.Fatal(err)
	}
	leaf := c1.TLS.Leaf
	pub, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok || pub.Curve != elliptic.P256() {
		t.Fatalf("key %T", leaf.PublicKey)
	}
	if !leaf.NotAfter.Equal(now.AddDate(2, 0, 0)) || !c1.NotAfter.Equal(leaf.NotAfter) {
		t.Fatalf("not after %v", leaf.NotAfter)
	}
	if err := leaf.VerifyHostname("phone.example"); err != nil {
		t.Fatal(err)
	}
	if err := leaf.VerifyHostname("192.0.2.7"); err != nil {
		t.Fatal(err)
	}
	if err := leaf.VerifyHostname("2001:db8::1"); err != nil {
		t.Fatal(err)
	}
	c2, made, err := RemoteCert(dir, []string{"other.example"}, now.Add(time.Hour))
	if err != nil || made {
		t.Fatalf("second: made %v, %v", made, err)
	}
	if c2.Fingerprint != c1.Fingerprint || len(c1.Fingerprint) != 32*3-1 {
		t.Fatalf("fingerprints %s %s", c1.Fingerprint, c2.Fingerprint)
	}
	fp, na, err := ReadCert(dir)
	if err != nil || fp != c1.Fingerprint || !na.Equal(c1.NotAfter) {
		t.Fatalf("ReadCert %s %v %v", fp, na, err)
	}
	// Near its end it is made again.
	c3, made, err := RemoteCert(dir, nil, now.AddDate(2, 0, 0))
	if err != nil || !made || c3.Fingerprint == c1.Fingerprint {
		t.Fatalf("expired: made %v, %v", made, err)
	}
}

// TestListenRemoteServesTLS shows the remote listener answers over TLS with the certificate.
func TestListenRemoteServesTLS(t *testing.T) {
	t.Parallel()
	c, _, err := RemoteCert(t.TempDir(), []string{"127.0.0.1"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ln, err := ListenRemote("127.0.0.1:0", c.TLS)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		_ = http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
	}()
	pool := x509.NewCertPool()
	pool.AddCert(c.TLS.Leaf)
	cl := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	resp, err := cl.Get("https://" + ln.Addr().String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.TLS == nil || CertFingerprint(resp.TLS.PeerCertificates[0].Raw) != c.Fingerprint {
		t.Fatal("not the certificate")
	}
	if _, err := ListenRemote("nonsense", c.TLS); err == nil {
		t.Fatal("bad address taken")
	}
}

func TestPublicAddr(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ public, listen, want string }{
		{"phone.example", "0.0.0.0:7443", "phone.example:7443"},
		{"phone.example:443", "0.0.0.0:7443", "phone.example:443"},
		{"", "192.0.2.4:7443", "192.0.2.4:7443"},
		{"2001:db8::1", "[::]:7443", "[2001:db8::1]:7443"},
	} {
		got, err := PublicAddr(c.public, c.listen)
		if err != nil || got != c.want {
			t.Fatalf("%q %q: %q %v", c.public, c.listen, got, err)
		}
	}
	if _, err := PublicAddr("https://x/", "0.0.0.0:1"); err == nil {
		t.Fatal("a URL taken as --public")
	}
	addrs := []net.Addr{&net.IPNet{IP: net.ParseIP("127.0.0.1")}, &net.IPNet{IP: net.ParseIP("fe80::1")},
		&net.IPNet{IP: net.ParseIP("2001:db8::2")}, &net.IPNet{IP: net.ParseIP("192.0.2.9")}}
	if ip := firstPublicIP(addrs); !ip.Equal(net.ParseIP("192.0.2.9")) {
		t.Fatalf("first public %v", ip)
	}
	if got := deviceName("\x00 " + strings.Repeat("é", 70)); got != strings.Repeat("é", 64) {
		t.Fatalf("device name %q", got)
	}
	if deviceName("  ") != "phone" {
		t.Fatal("empty name")
	}
}
