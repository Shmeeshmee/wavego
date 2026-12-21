package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// bodyDecoder is the decoder of a JSON body the page posts, bounded by limit: past it, Decode answers an
// *http.MaxBytesError, which refuseTooLarge turns into the 413. Every JSON POST reads its body through it.
func bodyDecoder(w http.ResponseWriter, r *http.Request, limit int64) *json.Decoder {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
}

// tooLargeText is the refusal of a body over limit bytes, in whole KB.
func tooLargeText(limit int64) string {
	return fmt.Sprintf("Nothing was done: the request body is over %d KB.", limit>>10)
}

// refuseTooLarge answers 413 with the limit when err is a body over its limit, and says whether it did; a
// caller then answers any other error with its own 400.
func refuseTooLarge(w http.ResponseWriter, err error) bool {
	var mb *http.MaxBytesError
	if !errors.As(err, &mb) {
		return false
	}
	writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": tooLargeText(mb.Limit)})
	return true
}

// readJSON decodes the body into v within limit; it answers 413 over the limit, or 400 when the body is not
// the JSON object v reads, and reports whether v was read.
func readJSON(w http.ResponseWriter, r *http.Request, limit int64, v any) (ok bool) {
	err := bodyDecoder(w, r, limit).Decode(v)
	if err == nil {
		return true
	}
	if !refuseTooLarge(w, err) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Nothing was done: the request body is not the JSON object this action reads."})
	}
	return false
}
