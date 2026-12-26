// Package shot takes a picture of one page of wavego with the browser of the machine, headless and with a
// profile of its own that is removed afterwards (v2.28 SPEC S7). The page server is the caller's.
package shot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The size of a picture when a page gives none, and the most it may ask for.
const (
	DefaultWidth  = 1600
	DefaultHeight = 1200
	maxSide       = 4000
)

// Quality is the JPEG quality of a picture.
const Quality = 82

// Limit is the longest one picture may take.
const Limit = 30 * time.Second

// settle is how much of the page's own time passes before the picture: its scripts fetch parts after loading.
const settle = 4 * time.Second

// ErrNoBrowser is returned by Find when the machine has no browser pictures can be taken with.
var ErrNoBrowser = errors.New("a picture needs Google Chrome or Chromium on this machine, and none was found on PATH")

// browsers are the commands Find looks for, in order.
var browsers = []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge"}

// Find returns the path of the first browser look finds (exec.LookPath), or ErrNoBrowser.
func Find(look func(string) (string, error)) (string, error) {
	for _, b := range browsers {
		if p, err := look(b); err == nil {
			return p, nil
		}
	}
	return "", ErrNoBrowser
}

// Page is what to take a picture of.
type Page struct {
	Path          string   // the path and query of the page, such as /overview?range=7d
	Width, Height int      // of the picture in pixels; 0: the defaults
	Selector      string   // the id of the one element to show; empty: the page from its top
	Leave         []string // the ids of elements inside Selector's to leave out
}

// Taker takes pictures with Browser.
type Taker struct {
	Browser string // the browser's command, from Find
	// Run runs the browser and waits for it; it must end the browser and its children when ctx is done.
	// Nil: run, which does.
	Run func(ctx context.Context, name string, args ...string) error

	limit time.Duration // of one picture; 0: Limit
}

// Take opens base+p.Path in the browser and returns the picture as a JPEG. Its errors never name the address.
func (t Taker) Take(ctx context.Context, base string, p Page) ([]byte, error) {
	if t.Browser == "" {
		return nil, ErrNoBrowser
	}
	from, missing := base, func() bool { return false }
	if p.Selector != "" {
		r, miss, stop, err := relay(base, p)
		if err != nil {
			return nil, err
		}
		defer stop()
		from, missing = r, miss
	}
	addr, err := address(from, p.Path)
	if err != nil {
		return nil, err
	}
	w, h := side(p.Width, DefaultWidth), side(p.Height, DefaultHeight)
	dir, err := os.MkdirTemp("", "wavego-shot-")
	if err != nil {
		return nil, fmt.Errorf("a folder for the picture: %w", err)
	}
	defer removeAll(dir)
	file := filepath.Join(dir, "page.png")
	limit := t.limit
	if limit <= 0 {
		limit = Limit
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	start := t.Run
	if start == nil {
		start = run
	}
	err = start(ctx, t.Browser,
		"--headless=new",
		"--hide-scrollbars",
		"--user-data-dir="+filepath.Join(dir, "profile"),
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--disable-background-networking",
		"--disable-sync",
		"--disable-breakpad",
		"--disable-gpu",
		"--force-device-scale-factor=1",
		"--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1",
		fmt.Sprintf("--window-size=%d,%d", w, h),
		fmt.Sprintf("--virtual-time-budget=%d", settle.Milliseconds()),
		"--screenshot="+file,
		addr)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("the browser took longer than %s to draw the page", limit)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("the browser %s failed: %s", filepath.Base(t.Browser), hide(err.Error(), addr, from, base))
	}
	if missing() {
		return nil, ErrNoElement
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("the browser %s wrote no picture", filepath.Base(t.Browser))
	}
	return toJPEG(b)
}

// address joins base and the page's path; the path may not lead to another host.
func address(base, path string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "", errors.New("the page server gave no address")
	}
	ref, err := url.Parse(path)
	if err != nil || ref.IsAbs() || ref.Host != "" || !strings.HasPrefix(path, "/") {
		return "", fmt.Errorf("%q is not the path of a page", path)
	}
	return u.ResolveReference(ref).String(), nil
}

// side returns n within what a picture may have, def when it is not given.
func side(n, def int) int {
	if n <= 0 {
		return def
	}
	return min(n, maxSide)
}

// hide takes the page's address out of a message.
func hide(s string, addrs ...string) string {
	for _, a := range addrs {
		if a = strings.TrimSuffix(a, "/"); a != "" {
			s = strings.ReplaceAll(s, a, "the page")
		}
	}
	return s
}

// margin is how many of the empty rows at the bottom of a picture stay.
const margin = 24

// trim cuts the rows at the bottom that have one colour only, but for margin.
func trim(img image.Image) image.Image {
	b := img.Bounds()
	sub, ok := img.(interface {
		SubImage(image.Rectangle) image.Image
	})
	if !ok || b.Empty() {
		return img
	}
	empty := img.At(b.Min.X, b.Max.Y-1)
	y := b.Max.Y
rows:
	for ; y > b.Min.Y; y-- {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.At(x, y-1) != empty {
				break rows
			}
		}
	}
	if y == b.Min.Y {
		return img // a page of one colour: left as it is
	}
	return sub.SubImage(image.Rect(b.Min.X, b.Min.Y, b.Max.X, min(y+margin, b.Max.Y)))
}

// toJPEG turns the browser's PNG into a JPEG without the empty rows at its bottom.
func toJPEG(b []byte) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("the browser's picture does not read: %w", err)
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, trim(img), &jpeg.Options{Quality: Quality}); err != nil {
		return nil, fmt.Errorf("make the JPEG: %w", err)
	}
	return out.Bytes(), nil
}

// removeAll removes the folder; a browser process that was just killed may still write into its profile for a
// moment, so it tries a few times.
func removeAll(dir string) {
	for range 10 {
		if os.RemoveAll(dir) == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}
