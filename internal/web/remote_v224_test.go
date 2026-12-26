package web

// The remote listener's write routes (v2.24 X4): POST /api/pair and POST /api/devices/remove with the remote
// listener on, with a paired device's cookie, a missing or wrong cookie, a foreign origin and the computer-only
// rule; and every other write route reached through the remote listener. No behaviour changes; these tests
// pin the behaviour there is.

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

// remotePost posts body to path on srv with the device cookie, the page's token and the Origin header, each
// only when given.
func remotePost(t *testing.T, srv interface {
	Client() *http.Client
}, url, cookie, token, origin, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest("POST", url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: DeviceCookie, Value: cookie})
	}
	if token != "" {
		req.Header.Set(TokenHeader, token)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, bodyOf(t, resp)
}

// errText is the "error" of a JSON object answer; "" for any other answer.
func errText(body string) string {
	var m map[string]any
	if json.Unmarshal([]byte(body), &m) != nil {
		return ""
	}
	e, _ := m["error"].(string)
	return e
}

// computerOnlyText is the refusal of making a code or removing a device on the remote listener.
const computerOnlyText = "refused: phones are paired and removed on the computer's own page, not over the remote listener"

// TestRemotePairRoutes: on the remote listener, POST /api/pair and POST /api/devices/remove are refused for
// every caller: without a cookie or with a wrong one by the 401 page, from a foreign origin or without the
// token by the write guard, and with a paired device's cookie, the token and the page's own origin by the
// computer-only rule; none of them makes a code or removes a device, whatever the body.
func TestRemotePairRoutes(t *testing.T) {
	rs := newRemoteServers(t)
	tok := rs.p.addDevice(t, "kitchen phone")
	own := rs.remote.URL
	remove := `{"name":"kitchen phone"}`
	big := `{"name":"` + strings.Repeat("x", 8<<10) + `"}`
	for _, path := range []string{"/api/pair", "/api/devices/remove"} {
		for _, c := range []struct {
			what, cookie, token, origin, body string
			code                              int
			text                              string
		}{
			{"no cookie", "", testToken, own, remove, http.StatusUnauthorized, unpairedText},
			{"a wrong cookie", "wrong", testToken, own, remove, http.StatusUnauthorized, unpairedText},
			{"a foreign origin", tok, testToken, "https://evil.example", remove, http.StatusForbidden, "comes from https://evil.example"},
			{"the loopback origin", tok, testToken, "http://127.0.0.1:7878", remove, http.StatusForbidden, "not from this page"},
			{"no token", tok, "", own, remove, http.StatusForbidden, "token"},
			{"a wrong token", tok, strings.Repeat("0", 64), own, remove, http.StatusForbidden, "token"},
			{"cookie, token and own origin", tok, testToken, own, remove, http.StatusForbidden, computerOnlyText},
			{"cookie and token, no origin", tok, testToken, "", remove, http.StatusForbidden, computerOnlyText},
			{"a body over the limit", tok, testToken, own, big, http.StatusForbidden, computerOnlyText},
			{"an empty body", tok, testToken, own, "", http.StatusForbidden, computerOnlyText},
		} {
			code, body := remotePost(t, rs.remote, rs.remote.URL+path, c.cookie, c.token, c.origin, c.body)
			if code != c.code || !strings.Contains(body, c.text) {
				t.Errorf("remote %s, %s: %d %s, want %d with %q", path, c.what, code, body, c.code, c.text)
			}
		}
	}
	if rs.p.n != 2 { // the one code and the one token of addDevice
		t.Errorf("the remote listener made a pairing code: %d codes and tokens, want 2", rs.p.n)
	}
	if d, _ := rs.p.Devices(); len(d) != 1 || d[0].Name != "kitchen phone" {
		t.Errorf("the remote listener removed a device: %+v", d)
	}
	if resp := do(t, rs.remote, "GET", "/", tok, "", ""); resp.StatusCode != http.StatusOK {
		t.Errorf("the paired device was refused after the attempts: %d", resp.StatusCode)
	}
}

// TestLoopbackPairRoutes: on the loopback listener the same two routes keep the write guard (token and own
// origin), a device cookie stands in for nothing there, and a body over 4 KB answers 413.
func TestLoopbackPairRoutes(t *testing.T) {
	rs := newRemoteServers(t)
	tok := rs.p.addDevice(t, "kitchen phone")
	own := "http://" + strings.TrimPrefix(rs.loop.URL, "http://")
	for _, path := range []string{"/api/pair", "/api/devices/remove"} {
		for _, c := range []struct {
			what, cookie, token, origin string
			text                        string
		}{
			{"a foreign origin", "", testToken, "https://evil.example", "comes from https://evil.example"},
			{"the remote origin", "", testToken, rs.remote.URL, "not from this page"},
			{"no token", "", "", own, "token"},
			{"a device cookie without the token", tok, "", own, "token"},
		} {
			code, body := remotePost(t, rs.loop, rs.loop.URL+path, c.cookie, c.token, c.origin, `{"name":"kitchen phone"}`)
			if code != http.StatusForbidden || !strings.Contains(body, c.text) {
				t.Errorf("loopback %s, %s: %d %s, want 403 with %q", path, c.what, code, body, c.text)
			}
		}
	}
	code, body := remotePost(t, rs.loop, rs.loop.URL+"/api/devices/remove", "", testToken, own, `{"name":"`+strings.Repeat("x", 8<<10)+`"}`)
	if code != http.StatusRequestEntityTooLarge || errorOf(t, body) != "Nothing was done: the request body is over 4 KB." {
		t.Errorf("loopback devices/remove over 4 KB: %d %s", code, body)
	}
	code, body = remotePost(t, rs.remote, rs.remote.URL+"/pair", "", "", "", `{"code":"`+strings.Repeat("x", 8<<10)+`"}`)
	if code != http.StatusRequestEntityTooLarge || errorOf(t, body) != "Nothing was done: the request body is over 4 KB." {
		t.Errorf("POST /pair over 4 KB: %d %s", code, body)
	}
	if d, _ := rs.p.Devices(); len(d) != 1 {
		t.Errorf("a refused removal removed a device: %+v", d)
	}
	if code, body := remotePost(t, rs.loop, rs.loop.URL+"/api/pair", "", testToken, own, ""); code != http.StatusOK || !strings.Contains(body, "/pair#") {
		t.Errorf("loopback /api/pair with the token and own origin: %d %s", code, body)
	}
	if code, body := remotePost(t, rs.loop, rs.loop.URL+"/api/devices/remove", "", testToken, own, `{"name":"kitchen phone"}`); code != http.StatusOK ||
		strings.Contains(body, "kitchen phone") {
		t.Errorf("loopback devices/remove with the token and own origin: %d %s", code, body)
	}
}

// remoteWrites are the write routes of the page other than pairing, with a body each would read.
var remoteWrites = []struct{ path, body string }{
	{"/api/settings", `{"memory.max_sessions": 2}`},
	{"/api/views", `{"name":"november","from":"2026-11-01","to":"2026-11-30","bucket":"day"}`},
	{"/api/views/remove", `{"name":"november"}`},
	{"/api/runs/r1/stop", `{}`},
	{"/api/runs/r1/resume", `{}`},
	{"/api/runs/r1/cancel", `{}`},
	{"/api/questions/q1/answer", `{"text":"yes"}`},
	{"/api/questions/confirm", `{"ids":["q1"]}`},
	{"/api/hidden", `{"action":"hide","items":[{"kind":"run","id":"r1"}]}`},
	{"/api/flows", `{"action":"stop","flow":"f9","confirm":true}`},
}

// TestRemoteEveryWriteRoute: every other write route reached through the remote listener is refused with
// the 401 page without a cookie or with a wrong one, with 403 without the token or from a foreign origin
// (and the refused write changes nothing), and with a paired device's cookie, the token and the page's own
// origin is answered as the loopback listener answers it.
func TestRemoteEveryWriteRoute(t *testing.T) {
	rs := newRemoteServers(t)
	tok := rs.p.addDevice(t, "phone")
	own := rs.remote.URL
	before, err := os.ReadFile(rs.s.cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range remoteWrites {
		for _, c := range []struct {
			what, cookie, token, origin string
			code                        int
			text                        string
		}{
			{"no cookie", "", testToken, own, http.StatusUnauthorized, unpairedText},
			{"a wrong cookie", "wrong", testToken, own, http.StatusUnauthorized, unpairedText},
			{"a foreign origin", tok, testToken, "https://evil.example", http.StatusForbidden, "comes from https://evil.example"},
			{"the plain http origin", tok, testToken, strings.Replace(own, "https://", "http://", 1), http.StatusForbidden, "not from this page"},
			{"no token", tok, "", own, http.StatusForbidden, "token"},
			{"a wrong token", tok, strings.Repeat("0", 64), own, http.StatusForbidden, "token"},
		} {
			code, body := remotePost(t, rs.remote, rs.remote.URL+w.path, c.cookie, c.token, c.origin, w.body)
			if code != c.code || !strings.Contains(body, c.text) {
				t.Errorf("remote %s, %s: %d %s, want %d with %q", w.path, c.what, code, body, c.code, c.text)
			}
		}
	}
	if after, _ := os.ReadFile(rs.s.cfg); string(after) != string(before) {
		t.Errorf("a refused write changed the config:\n%s", after)
	}
	views := bodyOf(t, do(t, rs.loop, "GET", "/api/views", "", "", ""))
	if strings.Contains(views, "november") {
		t.Errorf("a refused write saved a view: %s", views)
	}

	// Let through: the remote answer is the loopback one, route by route. The loopback writes go to a second
	// page made the same way, so both see the same state at each step.
	twin := newRemoteServers(t)
	for _, w := range remoteWrites {
		rcode, rbody := remotePost(t, rs.remote, rs.remote.URL+w.path, tok, testToken, own, w.body)
		if rcode == http.StatusUnauthorized || rcode == http.StatusForbidden {
			t.Errorf("remote %s with cookie, token and own origin: %d %s", w.path, rcode, rbody)
		}
		lcode, lbody := remotePost(t, twin.loop, twin.loop.URL+w.path, "", testToken, twin.loop.URL, w.body)
		if rcode != lcode || errText(rbody) != errText(lbody) {
			t.Errorf("%s: remote %d %q, loopback %d %q", w.path, rcode, errText(rbody), lcode, errText(lbody))
		}
	}
	if after, _ := os.ReadFile(rs.s.cfg); string(after) == string(before) {
		t.Errorf("the remote settings write was not saved:\n%s", after)
	}
}
