package web

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Device is a paired phone as the page shows it (pair.Device).
type Device struct {
	Name             string
	Paired, LastSeen time.Time
}

// Pairing is what the remote listener asks of the paired devices (pair.Store): it makes pairing codes, trades a
// code for a device token, checks a token, lists and removes devices, and says whether an address is held
// back by the rate limit.
type Pairing interface {
	NewCode() (code string, expires time.Time, err error)
	Pair(code, name, from string) (token string, err error)
	Check(token, from string) (Device, bool)
	Devices() ([]Device, error)
	Remove(name string) error
	Limited(from string) bool
}

// Remote is the remote listener the page runs beside its loopback one (v2.19 P1); nil in Options: it is off.
type Remote struct {
	Pairing     Pairing   // required
	Public      string    // host[:port] a phone opens: it goes into the pairing address
	Fingerprint string    // the certificate's SHA-256 fingerprint (CertFingerprint)
	NotAfter    time.Time // when the certificate expires
	// QR draws text as an SVG QR code; nil: the Settings box shows the address as text only.
	QR func(text string) (svg string, err error)
}

// DeviceCookie is the cookie a paired device carries its token in.
const DeviceCookie = "wavego_device"

// deviceCookieAge is how long the device cookie lasts.
const deviceCookieAge = 365 * 24 * time.Hour

// unpairedText is what the remote listener answers a request without a paired device's cookie.
const unpairedText = "This page is paired by QR code from the wavego settings on the computer."

// remoteKey marks the context of a request that came in on the remote listener; its value is the device.
type remoteKey struct{}

// onRemote reports whether r came in on the remote listener, and from which device.
func onRemote(r *http.Request) (Device, bool) {
	d, ok := r.Context().Value(remoteKey{}).(Device)
	return d, ok
}

const limitedText = "Too many failed attempts from this address; wait ten minutes and try again."

// clientAddr is the address a request came from, without its port.
func clientAddr(r *http.Request) string {
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

// RemoteHandler is the handler of the remote listener: GET and POST /pair answer anyone; every other request
// needs a paired device's cookie and then gets the page as the loopback listener answers it, with the write
// guard's remote rule. Without Options.Remote it answers 404 to everything.
func (s *Server) RemoteHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		if s.remote == nil {
			http.NotFound(w, r)
			return
		}
		from := clientAddr(r)
		if r.URL.Path == "/pair" {
			switch r.Method {
			case http.MethodGet, http.MethodHead:
				s.pairPage(w, r)
			case http.MethodPost:
				s.pairPost(w, r, from)
			default:
				w.Header().Set("Allow", "GET, HEAD, POST")
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			}
			return
		}
		if s.remote.Pairing.Limited(from) {
			shortPage(w, http.StatusTooManyRequests, limitedText)
			return
		}
		c, err := r.Cookie(DeviceCookie)
		if err != nil || c.Value == "" {
			shortPage(w, http.StatusUnauthorized, unpairedText)
			return
		}
		d, ok := s.remote.Pairing.Check(c.Value, from)
		if !ok {
			shortPage(w, http.StatusUnauthorized, unpairedText)
			return
		}
		s.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), remoteKey{}, d)))
	})
}

// shortPage answers a one-sentence page.
func shortPage(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Security-Policy", "default-src 'none'")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, `<!doctype html><html lang="en"><head><meta charset="utf-8">`+
		`<meta name="viewport" content="width=device-width, initial-scale=1"><title>wavego</title></head>`+
		`<body><p>`+msg+`</p></body></html>`)
}

// pairScript is the pair page's only script: it takes the code from the address's fragment (never sent to the
// server in a request line), removes it from the address bar and posts it with the device's name. The page's
// Content-Security-Policy allows it by its hash.
const pairScript = `(function () {
  var code = location.hash.slice(1);
  if (history.replaceState) { history.replaceState(null, '', location.pathname); }
  var name = document.getElementById('name'), btn = document.getElementById('pair'), msg = document.getElementById('msg');
  name.value = (navigator.userAgentData && navigator.userAgentData.platform) || navigator.platform || 'phone';
  if (!code) { msg.textContent = 'This address has no pairing code. Make one on the computer: Settings, Pair a phone.'; btn.disabled = true; return; }
  btn.addEventListener('click', function () {
    btn.disabled = true;
    msg.textContent = 'Pairing…';
    fetch('/pair', { method: 'POST', headers: { 'Content-Type': 'application/json' }, credentials: 'same-origin',
      body: JSON.stringify({ code: code, name: name.value }) }).then(function (r) {
      return r.json().catch(function () { return {}; }).then(function (b) {
        if (r.ok) { msg.textContent = 'Paired.'; location.replace('/'); return; }
        msg.textContent = (b && b.error) || ('Not paired (status ' + r.status + ').');
        btn.disabled = false;
      });
    }).catch(function () { msg.textContent = 'The computer did not answer.'; btn.disabled = false; });
  });
})();`

// pairPolicy is the pair page's Content-Security-Policy: nothing but pairScript and posting to itself.
var pairPolicy = func() string {
	h := sha256.Sum256([]byte(pairScript))
	return "default-src 'none'; script-src 'sha256-" + base64.StdEncoding.EncodeToString(h[:]) + "'; style-src 'unsafe-inline'; connect-src 'self'; form-action 'none'; base-uri 'none'"
}()

// pairPage answers GET /pair on the remote listener: the page a phone opens from the QR code.
func (s *Server) pairPage(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Security-Policy", pairPolicy)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, `<!doctype html><html lang="en"><head><meta charset="utf-8">`+
		`<meta name="viewport" content="width=device-width, initial-scale=1"><title>Pair this phone - wavego</title>`+
		`<style>body{font:16px system-ui,sans-serif;margin:2rem auto;max-width:28rem;padding:0 1rem}`+
		`input,button{font:inherit;min-height:44px;box-sizing:border-box}input{width:100%;padding:0 .5rem}button{margin-top:1rem;padding:0 1.5rem}</style>`+
		`</head><body><h1>Pair this phone with wavego</h1>`+
		`<p><label for="name">Name of this device</label><br><input id="name" maxlength="64" autocomplete="off"></p>`+
		`<button id="pair" type="button">Pair</button><p id="msg" role="status"></p>`+
		`<script>`+pairScript+`</script></body></html>`)
}

// maxDeviceName is how many characters a device's name keeps.
const maxDeviceName = 64

// deviceName cleans the name a phone sends: printable, trimmed, at most maxDeviceName characters, "phone"
// when empty.
func deviceName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == utf8.RuneError {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxDeviceName {
		s = string([]rune(s)[:maxDeviceName])
	}
	if s == "" {
		s = "phone"
	}
	return s
}

// maxPairBody bounds the body of a pairing or a device removal.
const maxPairBody = 4 << 10

// pairPost answers POST /pair on the remote listener: a valid code, once, gives the device's cookie.
func (s *Server) pairPost(w http.ResponseWriter, r *http.Request, from string) {
	w.Header().Set("Cache-Control", "no-store")
	if s.remote.Pairing.Limited(from) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": limitedText})
		return
	}
	var body struct{ Code, Name string }
	err := bodyDecoder(w, r, maxPairBody).Decode(&body)
	if refuseTooLarge(w, err) {
		return
	}
	if err != nil || body.Code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "The request must be a JSON object with the pairing code, such as {\"code\": \"…\", \"name\": \"phone\"}."})
		return
	}
	token, err := s.remote.Pairing.Pair(body.Code, deviceName(body.Name), from)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "This pairing code is not valid: it was used already, it expired or it is not whole. Make a new one on the computer."})
		return
	}
	http.SetCookie(w, deviceCookie(token, s.clk.Now()))
	writeJSON(w, http.StatusOK, map[string]string{"name": deviceName(body.Name)})
}

// deviceCookie is the cookie that carries a device's token: Secure, HttpOnly, SameSite=Strict, path /, a year.
func deviceCookie(token string, now time.Time) *http.Cookie {
	return &http.Cookie{Name: DeviceCookie, Value: token, Path: "/", MaxAge: int(deviceCookieAge / time.Second),
		Expires: now.Add(deviceCookieAge).UTC(), Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode}
}

// computerOnly refuses a request that came in on the remote listener: making pairing codes and removing devices
// are done on the computer's own page.
func (s *Server) computerOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := onRemote(r); ok {
			failJSON(w, forbidden{"refused: phones are paired and removed on the computer's own page, not over the remote listener"})
			return
		}
		h(w, r)
	}
}

// errRemoteOff answers a pairing request while the remote listener is off.
var errRemoteOff = badRequest{"the remote listener is off; start the page with `wavego serve --remote 0.0.0.0:7443` to pair a phone"}

// pairingAddress is the address a phone opens to pair with code.
func (s *Server) pairingAddress(code string) string {
	return "https://" + s.remote.Public + "/pair#" + code
}

// pairCode answers POST /api/pair (loopback only, after guardWrite): a new pairing code as its address, the QR
// code of that address as a data URL, the certificate's fingerprint and when the code expires.
func (s *Server) pairCode(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.remote == nil {
		failJSON(w, errRemoteOff)
		return
	}
	code, expires, err := s.remote.Pairing.NewCode()
	if err != nil {
		failJSON(w, err)
		return
	}
	addr := s.pairingAddress(code)
	out := map[string]string{"url": addr, "fingerprint": s.remote.Fingerprint,
		"expires": expires.UTC().Format(time.RFC3339), "expires_text": expires.In(s.loc).Format("15:04")}
	if s.remote.QR != nil {
		if svg, err := s.remote.QR(addr); err == nil {
			out["qr"] = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg))
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// devicesRemove answers POST /api/devices/remove (loopback only, after guardWrite): {"name": "…"} ends that
// device at once; the answer is the devices left.
func (s *Server) devicesRemove(w http.ResponseWriter, r *http.Request) {
	if s.remote == nil {
		failJSON(w, errRemoteOff)
		return
	}
	var body struct{ Name string }
	err := bodyDecoder(w, r, maxPairBody).Decode(&body)
	if refuseTooLarge(w, err) {
		return
	}
	if err != nil || body.Name == "" {
		failJSON(w, badRequest{"The request must be a JSON object with the device's name, such as {\"name\": \"phone\"}."})
		return
	}
	if err := s.remote.Pairing.Remove(body.Name); err != nil {
		failJSON(w, badRequest{err.Error()})
		return
	}
	rows, err := s.deviceRows()
	if err != nil {
		failJSON(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// deviceRow is one paired device on the Settings page.
type deviceRow struct {
	Name     string `json:"name"`
	Paired   string `json:"paired"`
	LastSeen string `json:"last_seen"`
}

func (s *Server) deviceRows() ([]deviceRow, error) {
	list, err := s.remote.Pairing.Devices()
	if err != nil {
		return nil, err
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Paired.Before(list[j].Paired) })
	rows := make([]deviceRow, 0, len(list))
	for _, d := range list {
		r := deviceRow{Name: d.Name, Paired: s.when(d.Paired), LastSeen: s.when(d.LastSeen)}
		if d.LastSeen.IsZero() {
			r.LastSeen = "never"
		}
		rows = append(rows, r)
	}
	return rows, nil
}

func (s *Server) when(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(s.loc).Format("2006-01-02 15:04")
}

// remoteBox is the Settings page's "Pair a phone" box; it is shown on the loopback listener only.
type remoteBox struct {
	On          bool
	Public      string
	Fingerprint string
	Expires     string
	Devices     []deviceRow
	Err         string // the devices could not be read
}

func (s *Server) remoteBox() *remoteBox {
	if s.remote == nil {
		return &remoteBox{}
	}
	b := &remoteBox{On: true, Public: s.remote.Public, Fingerprint: s.remote.Fingerprint, Expires: s.when(s.remote.NotAfter)}
	rows, err := s.deviceRows()
	if err != nil {
		b.Err = err.Error()
	}
	b.Devices = rows
	return b
}

// ---- the certificate ----

// Cert is the remote listener's certificate.
type Cert struct {
	TLS         tls.Certificate
	Fingerprint string
	NotAfter    time.Time
}

// Where RemoteCert keeps the certificate, in its folder.
const (
	CertFile = "cert.pem"
	KeyFile  = "key.pem"
)

// certLife is how long a made certificate is valid.
const certLife = 2 // years

// CertFingerprint is the SHA-256 of a certificate's DER bytes as colon-separated upper-case hex, the form
// browsers show.
func CertFingerprint(der []byte) string {
	h := sha256.Sum256(der)
	s := strings.ToUpper(hex.EncodeToString(h[:]))
	parts := make([]string, 0, len(h))
	for i := 0; i < len(s); i += 2 {
		parts = append(parts, s[i:i+2])
	}
	return strings.Join(parts, ":")
}

// ReadCert reads the certificate in dir: its fingerprint and expiry.
func ReadCert(dir string) (fingerprint string, notAfter time.Time, err error) {
	b, err := os.ReadFile(filepath.Join(dir, CertFile))
	if err != nil {
		return "", time.Time{}, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil || blk.Type != "CERTIFICATE" {
		return "", time.Time{}, fmt.Errorf("serve: %s holds no certificate", filepath.Join(dir, CertFile))
	}
	c, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("serve: %s: %w", filepath.Join(dir, CertFile), err)
	}
	return CertFingerprint(blk.Bytes), c.NotAfter, nil
}

// RemoteCert loads the certificate kept in dir, or, the first time (or when it is unreadable or expires within
// a day), makes a self-signed one: ECDSA P-256, valid two years, for names (host names and addresses), and
// keeps it there (cert.pem, key.pem mode 0600). made says it was made now.
func RemoteCert(dir string, names []string, now time.Time) (c Cert, made bool, err error) {
	certPath, keyPath := filepath.Join(dir, CertFile), filepath.Join(dir, KeyFile)
	if kp, err := tls.LoadX509KeyPair(certPath, keyPath); err == nil && len(kp.Certificate) > 0 {
		if leaf, err := x509.ParseCertificate(kp.Certificate[0]); err == nil && now.Add(24*time.Hour).Before(leaf.NotAfter) {
			kp.Leaf = leaf
			return Cert{TLS: kp, Fingerprint: CertFingerprint(kp.Certificate[0]), NotAfter: leaf.NotAfter}, false, nil
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Cert{}, false, fmt.Errorf("serve: no key for the certificate: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return Cert{}, false, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "wavego", Organization: []string{"wavego"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(certLife, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	seen := map[string]bool{}
	for _, n := range names {
		n = strings.Trim(strings.TrimSpace(n), "[]")
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		if ip := net.ParseIP(n); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, n)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return Cert{}, false, fmt.Errorf("serve: cannot make the certificate: %w", err)
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return Cert{}, false, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Cert{}, false, fmt.Errorf("serve: %w", err)
	}
	if err := writeFileAtomic(keyPath, keyPEM, 0o600); err != nil {
		return Cert{}, false, err
	}
	if err := writeFileAtomic(certPath, certPEM, 0o644); err != nil {
		return Cert{}, false, err
	}
	kp, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return Cert{}, false, err
	}
	kp.Leaf, _ = x509.ParseCertificate(der)
	return Cert{TLS: kp, Fingerprint: CertFingerprint(der), NotAfter: tmpl.NotAfter}, true, nil
}

// writeFileAtomic writes b to path with mode through a temporary file and a rename.
func writeFileAtomic(path string, b []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return fmt.Errorf("serve: %w", err)
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return fmt.Errorf("serve: write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("serve: write %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}

// MachineNames are the names a certificate of this machine is made for: localhost, the host name, every
// address of its interfaces, and extra (the public host).
func MachineNames(extra ...string) []string {
	names := []string{"localhost"}
	if h, err := os.Hostname(); err == nil && h != "" {
		names = append(names, h)
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				names = append(names, n.IP.String())
			}
		}
	}
	return append(names, extra...)
}

// DefaultPublic is the address a phone opens when --public is not given: the listener's own host when it is a
// particular one, else the first non-loopback address of the machine (IPv4 first); with the listener's port.
func DefaultPublic(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("serve: --remote %q is not host:port; use something like 0.0.0.0:7443", listen)
	}
	if ip := net.ParseIP(host); host != "" && (ip == nil || !ip.IsUnspecified()) {
		return net.JoinHostPort(host, port), nil
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return "", fmt.Errorf("serve: cannot read this machine's addresses (%v); give the phone's address with --public", err)
	}
	if ip := firstPublicIP(addrs); ip != nil {
		return net.JoinHostPort(ip.String(), port), nil
	}
	return "", errors.New("serve: this machine has no address but loopback; give the phone's address with --public")
}

// firstPublicIP is the first IPv4 address of addrs that is not loopback or link-local, else the first such
// IPv6 one.
func firstPublicIP(addrs []net.Addr) net.IP {
	var v6 net.IP
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok || n.IP.IsLoopback() || n.IP.IsLinkLocalUnicast() || n.IP.IsUnspecified() {
			continue
		}
		if n.IP.To4() != nil {
			return n.IP
		}
		if v6 == nil {
			v6 = n.IP
		}
	}
	return v6
}

// PublicAddr is the address a phone opens from --public (host or host:port) and the listener's address: a
// host without a port takes the listener's.
func PublicAddr(public, listen string) (string, error) {
	public = strings.TrimSpace(public)
	if public == "" {
		return DefaultPublic(listen)
	}
	if strings.Contains(public, "/") {
		return "", fmt.Errorf("serve: --public %q must be a host or host:port, without a scheme or path", public)
	}
	if _, _, err := net.SplitHostPort(public); err == nil {
		return public, nil
	}
	_, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("serve: --remote %q is not host:port; use something like 0.0.0.0:7443", listen)
	}
	return net.JoinHostPort(strings.Trim(public, "[]"), port), nil
}

// PublicHost is the host of a host:port address.
func PublicHost(public string) string {
	if h, _, err := net.SplitHostPort(public); err == nil {
		return h
	}
	return public
}

// ListenRemote listens on addr with TLS and cert, for the remote listener.
func ListenRemote(addr string, cert tls.Certificate) (net.Listener, error) {
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return nil, fmt.Errorf("serve: --remote %q is not host:port; use something like 0.0.0.0:7443", addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("serve: listen on %s: %w; choose another port with --remote", addr, err)
	}
	return tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}), nil
}
