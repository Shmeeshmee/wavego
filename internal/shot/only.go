package shot

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"sync/atomic"
)

// A page grows while its scripts fetch parts, so scrolling to an element once shows the wrong place. Instead
// the browser gets the page through a relay on a loopback port that adds a style leaving only the element.

var elementID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

// ErrNoElement is returned by Take when the page does not have the element asked for.
var ErrNoElement = errors.New("the page does not show it")

// onlyStyle hides everything but the element id, what it is in and what is in it, and of that the ids of leave.
func onlyStyle(id string, leave []string) string {
	s := fmt.Sprintf("body *:not(:has(#%[1]s)):not(#%[1]s):not(#%[1]s *)", id)
	for _, l := range leave {
		s += ",#" + l
	}
	return "<style>" + s + "{display:none!important}</style>"
}

// relay serves base with the style of p in its page. It returns its address, whether a page without the
// element was asked for, and its end. Such a page is not passed on: it may show what nobody asked to see.
func relay(base string, p Page) (addr string, missing func() bool, stop func(), err error) {
	id := p.Selector
	for _, e := range append([]string{id}, p.Leave...) {
		if !elementID.MatchString(e) {
			return "", nil, nil, fmt.Errorf("%q is not the id of an element", e)
		}
	}
	page, err := url.Parse(p.Path)
	if err != nil {
		return "", nil, nil, fmt.Errorf("%q is not the path of a page", p.Path)
	}
	var miss atomic.Bool
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "", nil, nil, errors.New("the page server gave no address")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, nil, fmt.Errorf("a port for the picture: %w", err)
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(u) // also the Host header, which the page server checks
			r.Out.Header.Del("Accept-Encoding")
		},
		ErrorLog: log.New(io.Discard, "", 0),
		ModifyResponse: func(r *http.Response) error {
			if r.Request.URL.Path != page.Path {
				return nil // a file, or a part of the page its script fetches
			}
			b, err := io.ReadAll(r.Body)
			r.Body.Close()
			if err != nil {
				return err
			}
			b = bytes.Replace(b, []byte("</head>"), []byte(onlyStyle(id, p.Leave)+"</head>"), 1)
			if !bytes.Contains(b, []byte(`id="`+id+`"`)) {
				miss.Store(true)
				b = nil
			}
			r.Body = io.NopCloser(bytes.NewReader(b))
			r.ContentLength = int64(len(b))
			r.Header.Set("Content-Length", strconv.Itoa(len(b)))
			return nil
		},
	}
	srv := &http.Server{Handler: proxy}
	go func() { _ = srv.Serve(ln) }()
	return "http://" + ln.Addr().String() + "/", miss.Load, func() { _ = srv.Close() }, nil
}
