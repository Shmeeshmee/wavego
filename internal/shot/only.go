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
	"strings"
)

// A page grows while its scripts fetch parts, so scrolling to an element once shows the wrong place. Instead
// the browser gets the page through a relay on a loopback port that adds a style leaving only the element.

var elementID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

// onlyStyle hides everything but the element id, what it is in and what is in it. A page without the element
// stays whole.
func onlyStyle(id string) string {
	return fmt.Sprintf(`<style>html:has(#%[1]s) body *:not(:has(#%[1]s)):not(#%[1]s):not(#%[1]s *){display:none!important}</style>`, id)
}

// relay serves base with the style of element id in every page, and returns its address and its end.
func relay(base, id string) (addr string, stop func(), err error) {
	if !elementID.MatchString(id) {
		return "", nil, fmt.Errorf("%q is not the id of an element", id)
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "", nil, errors.New("the page server gave no address")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, fmt.Errorf("a port for the picture: %w", err)
	}
	p := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(u) // also the Host header, which the page server checks
			r.Out.Header.Del("Accept-Encoding")
		},
		ErrorLog: log.New(io.Discard, "", 0),
		ModifyResponse: func(r *http.Response) error {
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "text/html") {
				return nil
			}
			b, err := io.ReadAll(r.Body)
			r.Body.Close()
			if err != nil {
				return err
			}
			b = bytes.Replace(b, []byte("</head>"), []byte(onlyStyle(id)+"</head>"), 1)
			r.Body = io.NopCloser(bytes.NewReader(b))
			r.ContentLength = int64(len(b))
			r.Header.Set("Content-Length", strconv.Itoa(len(b)))
			return nil
		},
	}
	srv := &http.Server{Handler: p}
	go func() { _ = srv.Serve(ln) }()
	return "http://" + ln.Addr().String() + "/", func() { _ = srv.Close() }, nil
}
