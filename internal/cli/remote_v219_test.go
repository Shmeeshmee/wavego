package cli

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/web"
)

// cliPairing is a web.Pairing kept in memory for the commands' tests.
type cliPairing struct {
	mu      sync.Mutex
	codes   []string
	devices []web.Device
}

func (p *cliPairing) NewCode() (string, time.Time, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	code := "code" + strings.Repeat("x", 40)
	p.codes = append(p.codes, code)
	return code, time.Now().Add(10 * time.Minute), nil
}
func (p *cliPairing) Pair(code, name, from string) (string, error) { return "", errors.New("bad code") }
func (p *cliPairing) Check(token, from string) (web.Device, bool)  { return web.Device{}, false }
func (p *cliPairing) Devices() ([]web.Device, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]web.Device(nil), p.devices...), nil
}
func (p *cliPairing) Remove(name string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, d := range p.devices {
		if d.Name == name {
			p.devices = append(p.devices[:i], p.devices[i+1:]...)
			return nil
		}
	}
	return errors.New("no paired device " + name)
}
func (p *cliPairing) Limited(string) bool { return false }

type fakeQR struct{ text string }

func (q fakeQR) Terminal() string  { return "[QR " + q.text + "]\n" }
func (q fakeQR) SVG(px int) string { return "<svg>" + q.text + "</svg>" }

// withPairing puts a fake pairing store and QR encoder in place for one test, and temporary WAVEGO_HOME and
// WAVEGO_CONFIG; it returns the store, the opened paths and the home.
func withPairing(t *testing.T) (*cliPairing, *[]string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("WAVEGO_HOME", home)
	t.Setenv("WAVEGO_CONFIG", filepath.Join(t.TempDir(), "wavego", "config.toml"))
	p := &cliPairing{devices: []web.Device{{Name: "kitchen phone", Paired: time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)}}}
	var opened []string
	oldP, oldQ := openPairing, qrEncode
	openPairing = func(path string) web.Pairing { opened = append(opened, path); return p }
	qrEncode = func(text string) (qrImage, error) { return fakeQR{text}, nil }
	t.Cleanup(func() { openPairing, qrEncode = oldP, oldQ })
	return p, &opened, home
}

// mainIn runs wavego with the environment as it is (no new WAVEGO_HOME).
func mainIn(args ...string) (string, string, int) {
	var o, e bytes.Buffer
	code := Main("test", args, &o, &e)
	return o.String(), e.String(), code
}

func TestPairList(t *testing.T) {
	p, opened, home := withPairing(t)
	out, errOut, code := mainIn("pair", "--list")
	if code != 0 || !strings.Contains(out, "kitchen phone") || !strings.Contains(out, "2026-12-01 09:00") || !strings.Contains(out, "never") {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	if len(*opened) != 1 || (*opened)[0] != filepath.Join(home, "devices.json") {
		t.Fatalf("opened %v", *opened)
	}
	p.devices = nil
	if out, _, _ := mainIn("pair", "--list"); !strings.Contains(out, "no phone is paired") {
		t.Fatalf("empty list: %s", out)
	}
}

func TestPairRemove(t *testing.T) {
	p, _, _ := withPairing(t)
	out, errOut, code := mainIn("pair", "--remove", "kitchen phone")
	if code != 0 || !strings.Contains(out, "removed kitchen phone") || len(p.devices) != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	if _, errOut, code := mainIn("pair", "--remove", "nobody"); code != core.ExitUsage || !strings.Contains(errOut, "nobody") {
		t.Fatalf("unknown device: exit %d %s", code, errOut)
	}
	if _, _, code := mainIn("pair", "--list", "--remove", "x"); code != core.ExitUsage {
		t.Fatalf("both flags: exit %d", code)
	}
}

// TestPairNeedsRunningRemote shows `wavego pair` refuses without a running `serve --remote` and, with one,
// prints the QR code, the pairing address and the certificate's fingerprint.
func TestPairNeedsRunningRemote(t *testing.T) {
	p, _, home := withPairing(t)
	_, errOut, code := mainIn("pair")
	if code != core.ExitUsage || !strings.Contains(errOut, "serve --remote") || len(p.codes) != 0 {
		t.Fatalf("no serve: exit %d %s", code, errOut)
	}
	// A state file whose process is gone counts as none.
	if err := writeRemoteState(home, remoteState{Addr: "0.0.0.0:7443", Public: "phone.example:7443", Fingerprint: "AB:CD", PID: 1 << 30}); err != nil {
		t.Fatal(err)
	}
	if _, _, code := mainIn("pair"); code != core.ExitUsage {
		t.Fatalf("dead serve: exit %d", code)
	}
	if err := writeRemoteState(home, remoteState{Addr: "0.0.0.0:7443", Public: "phone.example:7443", Fingerprint: "AB:CD", PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := mainIn("pair")
	if code != 0 || len(p.codes) != 1 {
		t.Fatalf("exit %d\n%s%s", code, out, errOut)
	}
	url := "https://phone.example:7443/pair#" + p.codes[0]
	for _, want := range []string{"[QR " + url + "]", "Open on the phone: " + url, "Certificate SHA-256: AB:CD", "works once"} {
		if !strings.Contains(out, want) {
			t.Fatalf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestPairWithoutPairingBuilt(t *testing.T) {
	withPairing(t)
	openPairing = nil
	if _, errOut, code := mainIn("pair", "--list"); code == 0 || !strings.Contains(errOut, "without paired devices") {
		t.Fatalf("exit %d %s", code, errOut)
	}
	if _, err := startRemote(t.TempDir(), "127.0.0.1:0", "", time.Now()); err == nil {
		t.Fatal("serve --remote started without paired devices")
	}
}

// TestStartRemoteNothingWithoutFlag shows serve's remote part opens nothing and writes nothing without --remote.
func TestStartRemoteNothingWithoutFlag(t *testing.T) {
	_, opened, home := withPairing(t)
	rem, err := startRemote(home, "", "", time.Now())
	if err != nil || rem != nil {
		t.Fatalf("%v %v", rem, err)
	}
	dir, _ := remoteDir()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("certificate folder made without --remote: %v", err)
	}
	if len(*opened) != 0 {
		t.Fatal("paired devices opened without --remote")
	}
	if _, err := startRemote(home, "", "phone.example", time.Now()); !errors.As(err, new(*core.UsageError)) {
		t.Fatalf("--public alone: %v", err)
	}
}

// TestStartRemoteCertMadeOnce shows the remote listener serves TLS with a certificate kept beside the config
// file, made the first time and the same one the next.
func TestStartRemoteCertMadeOnce(t *testing.T) {
	_, _, home := withPairing(t)
	fps := []string{}
	for i := 0; i < 2; i++ {
		rem, err := startRemote(home, "127.0.0.1:0", "phone.example", time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if rem.opt.Public != "phone.example:"+portOf(rem.ln.Addr().String()) || rem.state.PID != os.Getpid() {
			t.Fatalf("setup %+v %+v", rem.opt, rem.state)
		}
		if svg, err := rem.opt.QR("x"); err != nil || svg != "<svg>x</svg>" {
			t.Fatalf("qr %q %v", svg, err)
		}
		go func() { _ = http.Serve(rem.ln, http.NotFoundHandler()) }()
		conn, err := tls.Dial("tcp", rem.ln.Addr().String(), &tls.Config{InsecureSkipVerify: true})
		if err != nil {
			t.Fatal(err)
		}
		got := web.CertFingerprint(conn.ConnectionState().PeerCertificates[0].Raw)
		conn.Close()
		rem.ln.Close()
		if got != rem.state.Fingerprint {
			t.Fatalf("served %s, state %s", got, rem.state.Fingerprint)
		}
		fps = append(fps, got)
	}
	if fps[0] != fps[1] {
		t.Fatalf("the certificate was made again: %v", fps)
	}
	dir, _ := remoteDir()
	if filepath.Base(dir) != "remote" || filepath.Base(filepath.Dir(dir)) != "wavego" {
		t.Fatalf("certificate folder %s", dir)
	}
	if fi, err := os.Stat(filepath.Join(dir, "key.pem")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key.pem %v %v", fi, err)
	}
}

func portOf(addr string) string {
	i := strings.LastIndex(addr, ":")
	return addr[i+1:]
}

// syncBuffer is a bytes.Buffer safe to read while serve writes to it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// serveFor runs `wavego serve` with args until it prints want (or 10 s pass), calls during, then stops it.
func serveFor(t *testing.T, want string, during func(out string), args ...string) string {
	t.Helper()
	root := NewRoot("test")
	root.SetArgs(append([]string{"serve", "--addr", "127.0.0.1:0"}, args...))
	var out, errOut syncBuffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(out.String(), want) {
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("serve did not print %q:\n%s%s", want, out.String(), errOut.String())
		}
		select {
		case err := <-done:
			t.Fatalf("serve ended: %v\n%s%s", err, out.String(), errOut.String())
		case <-time.After(20 * time.Millisecond):
		}
	}
	during(out.String())
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serve: %v", err)
	}
	return out.String()
}

// TestServeRemoteFlag shows `serve` listens remotely only with --remote: without it nothing is written for
// `wavego pair` and no certificate is made; with it the state file is there while it runs and gone after.
func TestServeRemoteFlag(t *testing.T) {
	_, _, home := withPairing(t)
	out := serveFor(t, "serving", func(string) {
		if _, ok := readRemoteState(home); ok {
			t.Error("remote state without --remote")
		}
	})
	if strings.Contains(out, "remote on") {
		t.Fatalf("without --remote:\n%s", out)
	}
	dir, _ := remoteDir()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("certificate made without --remote: %v", err)
	}
	out = serveFor(t, "remote on", func(string) {
		st, ok := readRemoteState(home)
		if !ok || st.Public != "phone.example:443" || st.Fingerprint == "" {
			t.Errorf("remote state %+v %v", st, ok)
			return
		}
		conn, err := tls.Dial("tcp", st.Addr, &tls.Config{InsecureSkipVerify: true})
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		if web.CertFingerprint(conn.ConnectionState().PeerCertificates[0].Raw) != st.Fingerprint {
			t.Error("the remote listener serves another certificate")
		}
	}, "--remote", "127.0.0.1:0", "--public", "phone.example:443")
	if !strings.Contains(out, "https://phone.example:443/") || !strings.Contains(out, "certificate SHA-256 ") || !strings.Contains(out, "wavego pair") {
		t.Fatalf("serve output:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(home, remoteStateFile)); !os.IsNotExist(err) {
		t.Fatalf("remote state left after serve: %v", err)
	}
}

func TestDoctorRemoteLine(t *testing.T) {
	env, _ := okEnv(t)
	if l := lineOf(t, doctor(env), "remote"); l.Level != levelOK || !strings.Contains(l.Text, "off") || !strings.Contains(l.Text, "--remote") {
		t.Fatalf("off: %+v", l)
	}
	env.RemoteCert = func() (string, time.Time, error) { return "11:22", time.Now().AddDate(1, 0, 0), nil }
	env.Devices = func() ([]web.Device, error) { return nil, nil }
	if l := lineOf(t, doctor(env), "remote"); l.Level != levelOK || !strings.Contains(l.Text, "off") || !strings.Contains(l.Text, "11:22") ||
		!strings.Contains(l.Text, "no phone is paired") {
		t.Fatalf("off with a certificate: %+v", l)
	}
	exp := time.Date(2028, 12, 20, 12, 0, 0, 0, time.Local)
	env.RemoteState = func() (remoteState, bool) {
		return remoteState{Addr: "0.0.0.0:7443", Public: "phone.example:7443", Fingerprint: "AB:CD", NotAfter: exp}, true
	}
	env.Devices = func() ([]web.Device, error) { return []web.Device{{Name: "tablet"}, {Name: "phone"}}, nil }
	l := lineOf(t, doctor(env), "remote")
	for _, want := range []string{"on at 0.0.0.0:7443", "https://phone.example:7443/", "AB:CD", "expires 2028-12-20", "2 paired device(s): phone, tablet"} {
		if !strings.Contains(l.Text, want) {
			t.Fatalf("on: %q lacks %q", l.Text, want)
		}
	}
	env.RemoteState = func() (remoteState, bool) {
		return remoteState{Addr: "0.0.0.0:7443", Public: "p:1", Fingerprint: "AB:CD", NotAfter: time.Now().Add(5 * 24 * time.Hour)}, true
	}
	if l := lineOf(t, doctor(env), "remote"); l.Level != levelWarning {
		t.Fatalf("near its end: %+v", l)
	}
	env.Devices = func() ([]web.Device, error) { return nil, errors.New("broken file") }
	if l := lineOf(t, doctor(env), "remote"); l.Level != levelWarning || !strings.Contains(l.Text, "broken file") {
		t.Fatalf("unreadable devices: %+v", l)
	}
}
