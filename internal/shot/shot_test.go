package shot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// picture is a PNG of w x h, dark, with a white block in its first rows.
func picture(t *testing.T, w, h, rows int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			c := color.RGBA{11, 15, 23, 255}
			if y < rows && x < w/2 {
				c = color.RGBA{255, 255, 255, 255}
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// screenshot returns the file a browser command line asks for.
func screenshot(t *testing.T, args []string) string {
	t.Helper()
	for _, a := range args {
		if f, ok := strings.CutPrefix(a, "--screenshot="); ok {
			return f
		}
	}
	t.Fatalf("no --screenshot in %q", args)
	return ""
}

// script writes a fake browser.
func script(t *testing.T, body string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "browser")
	if err := os.WriteFile(f, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

// noFolderLeft fails when a picture left its folder in the temporary folder of the test.
func noFolderLeft(t *testing.T, tmp string) {
	t.Helper()
	if left, _ := filepath.Glob(filepath.Join(tmp, "wavego-shot-*")); len(left) > 0 {
		t.Errorf("left behind: %q", left)
	}
}

func TestFind(t *testing.T) {
	on := func(have ...string) func(string) (string, error) {
		return func(n string) (string, error) {
			for _, h := range have {
				if n == h {
					return "/usr/bin/" + n, nil
				}
			}
			return "", errors.New("not found")
		}
	}
	if p, err := Find(on("chromium", "google-chrome-stable")); err != nil || p != "/usr/bin/google-chrome-stable" {
		t.Errorf("Find = %q, %v", p, err)
	}
	if _, err := Find(on()); !errors.Is(err, ErrNoBrowser) {
		t.Errorf("no browser: %v", err)
	}
	if _, err := (Taker{}).Take(context.Background(), "http://127.0.0.1:1/", Page{Path: "/"}); !errors.Is(err, ErrNoBrowser) {
		t.Errorf("Take without a browser: %v", err)
	}
}

func TestTakeGivesJPEGWithoutEmptyRows(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	var got []string
	tk := Taker{Browser: "browser", Run: func(_ context.Context, name string, args ...string) error {
		got = append([]string{name}, args...)
		return os.WriteFile(screenshot(t, args), picture(t, 100, 400, 50), 0o600)
	}}
	b, err := tk.Take(context.Background(), "http://127.0.0.1:4321/", Page{Path: "/overview?q=a%20b", Width: 100, Height: 400})
	if err != nil {
		t.Fatal(err)
	}
	img, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if s := img.Bounds().Size(); s != image.Pt(100, 50+margin) {
		t.Errorf("size = %v", s)
	}
	line := strings.Join(got, " ")
	for _, want := range []string{"browser --headless=new", "--hide-scrollbars", "--window-size=100,400", "--virtual-time-budget=",
		"--user-data-dir=" + tmp, "http://127.0.0.1:4321/overview?q=a%20b"} {
		if !strings.Contains(line, want) {
			t.Errorf("no %q in %s", want, line)
		}
	}
	noFolderLeft(t, tmp)
}

func TestTakeRefusesAnotherHost(t *testing.T) {
	tk := Taker{Browser: "browser", Run: func(context.Context, string, ...string) error {
		t.Error("the browser ran")
		return nil
	}}
	for _, p := range []Page{{Path: "//example.com/"}, {Path: "http://example.com/"}, {Path: "overview"}, {Path: ""}, {Path: "/", Selector: "a{}</style>"}, {Path: "/", Selector: "a", Leave: []string{"b,a"}}} {
		if _, err := tk.Take(context.Background(), "http://127.0.0.1:1/", p); err == nil {
			t.Errorf("%+v was taken", p)
		}
	}
}

func TestTakeErrorsHideTheAddress(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	const base = "http://127.0.0.1:4321/"
	for name, c := range map[string]struct {
		body, want string
	}{
		"failed":     {`for a; do :; done; echo "cannot open $a" >&2; exit 3`, "cannot open the page"},
		"no picture": {`exit 0`, "wrote no picture"},
		"not a PNG":  {`for a; do case "$a" in --screenshot=*) echo x > "${a#--screenshot=}";; esac; done`, "does not read"},
	} {
		_, err := Taker{Browser: script(t, c.body)}.Take(context.Background(), base, Page{Path: "/runs/r1"})
		if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "4321") {
			t.Errorf("%s: %v", name, err)
		}
	}
	noFolderLeft(t, tmp)
}

// TestTakeKillsTheChildren: past the limit, and also after a good end, no process of the browser stays.
func TestTakeKillsTheChildren(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	for name, c := range map[string]struct {
		end     string
		limit   time.Duration
		timeout bool
	}{
		"timeout": {"wait", 300 * time.Millisecond, true},
		"done":    {"exit 0", 20 * time.Second, false},
	} {
		pid := filepath.Join(t.TempDir(), "pid")
		tk := Taker{Browser: script(t, fmt.Sprintf("sleep 60 >/dev/null 2>&1 &\necho $! > %s\n%s\n", pid, c.end)), limit: c.limit}
		_, err := tk.Take(context.Background(), "http://127.0.0.1:1/", Page{Path: "/"})
		if err == nil || strings.Contains(err.Error(), "longer than") != c.timeout {
			t.Errorf("%s: %v", name, err)
		}
		b, err := os.ReadFile(pid)
		if err != nil {
			t.Fatal(err)
		}
		n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if !gone(n) {
			_ = syscall.Kill(n, syscall.SIGKILL)
			t.Errorf("%s: the child still runs", name)
		}
	}
	noFolderLeft(t, tmp)
}

// gone waits until process pid has ended (a zombie nobody reaped yet has).
func gone(pid int) bool {
	for range 100 {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil || strings.Contains(string(b), ") Z ") {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func TestCancelledTake(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (Taker{Browser: script(t, "sleep 60")}).Take(ctx, "http://127.0.0.1:1/", Page{Path: "/"}); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v", err)
	}
}

// TestSelectorAddsTheStyle: with a Selector the browser gets the page with the style in its head, the parts
// its script fetches as they are, and the page server sees its own Host.
func TestSelectorAddsTheStyle(t *testing.T) {
	var host string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host = r.Host
		if r.URL.Path == "/runs/r1/plan" {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<p>a part, </head></p>")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<html><head></head><body><p id=\"timeline\"></p></body></html>")
	}))
	defer srv.Close()
	var addr string
	tk := Taker{Browser: "browser", Run: func(_ context.Context, _ string, args ...string) error {
		addr = args[len(args)-1]
		if got := get(t, addr); got != "<html><head>"+onlyStyle("timeline", []string{"side"})+"</head><body><p id=\"timeline\"></p></body></html>" {
			t.Errorf("page = %s", got)
		}
		if got := get(t, strings.Replace(addr, "/runs/r1", "/runs/r1/plan", 1)); got != "<p>a part, </head></p>" {
			t.Errorf("part = %s", got)
		}
		return os.WriteFile(screenshot(t, args), picture(t, 10, 10, 5), 0o600)
	}}
	if _, err := tk.Take(context.Background(), srv.URL, Page{Path: "/runs/r1", Selector: "timeline", Leave: []string{"side"}}); err != nil {
		t.Fatal(err)
	}
	if "http://"+host != srv.URL {
		t.Errorf("host = %s, want that of %s", host, srv.URL)
	}
	if r, err := http.Get(addr); err == nil {
		r.Body.Close()
		t.Error("the relay still answers")
	}
}

// TestSelectorMissing: a page without the element gives no picture, and the browser sees nothing of it.
func TestSelectorMissing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<html><head></head><body>another project</body></html>")
	}))
	defer srv.Close()
	tk := Taker{Browser: "browser", Run: func(_ context.Context, _ string, args ...string) error {
		if got := get(t, args[len(args)-1]); got != "" {
			t.Errorf("page = %s", got)
		}
		return os.WriteFile(screenshot(t, args), picture(t, 10, 10, 5), 0o600)
	}}
	if _, err := tk.Take(context.Background(), srv.URL, Page{Path: "/flows", Selector: "flow-1"}); !errors.Is(err, ErrNoElement) {
		t.Errorf("err = %v", err)
	}
}

func get(t *testing.T, addr string) string {
	t.Helper()
	r, err := http.Get(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTrimKeepsAPageOfOneColour(t *testing.T) {
	img, err := png.Decode(bytes.NewReader(picture(t, 20, 90, 0)))
	if err != nil {
		t.Fatal(err)
	}
	if h := trim(img).Bounds().Dy(); h != 90 {
		t.Errorf("height = %d", h)
	}
}
