package web

import (
	"crypto/sha256"
	"encoding/base64"
)

// jsClassScript is the one inline script of layout.html, in <head> before the stylesheet: it marks <html> with
// the class js, so `.js .nojs` hides the controls meant for the script off before the page is first drawn.
// The text must match the template byte for byte; a test checks it.
const jsClassScript = `document.documentElement.classList.add("js")`

// scriptPolicy is the script-src of the Content-Security-Policy: the page's own scripts and, by its hash,
// the inline jsClassScript and nothing else inline.
var scriptPolicy = func() string {
	h := sha256.Sum256([]byte(jsClassScript))
	return "script-src 'self' 'sha256-" + base64.StdEncoding.EncodeToString(h[:]) + "'"
}()
