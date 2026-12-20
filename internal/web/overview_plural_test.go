package web

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/filterq"
)

// TestOverviewPluralSteps shows bucket=hours|days|weeks are read as hour|day|week, and every link of the page
// writes the singular.
func TestOverviewPluralSteps(t *testing.T) {
	for plural, one := range map[string]string{"hours": "hour", "days": "day", "weeks": "week"} {
		s := ovServer(t, sampleQuery())
		resolveRange = filterq.Range
		body := getOK(t, s, "/overview?q=status:stopped&range=30d&bucket="+plural)
		j := apiOK(t, s, "/api/overview?range=30d&bucket="+plural)
		if j.Bucket != one {
			t.Errorf("%s: JSON bucket %q", plural, j.Bucket)
		}
		resolveRange = fakeRange
		getOK(t, s, "/overview?range=30d&bucket="+plural)
		if lastRange.bucket != one {
			t.Errorf("%s: range resolved with bucket %q", plural, lastRange.bucket)
		}
		bar := block(t, body, "ov-bar")
		if !strings.Contains(bar, `<input type="hidden" name="bucket" value="`+one+`">`) {
			t.Errorf("%s: hidden field not singular: %s", plural, bar)
		}
		if label := plural; !strings.Contains(bar, "<strong>"+label+"</strong>") {
			t.Errorf("%s: the step chosen is not marked: %s", plural, bar)
		}
		if u := linkWith(t, bar, "last 7 days"); u.Query().Get("bucket") != "" {
			t.Errorf("%s: preset link %s", plural, u)
		}
		for _, u := range linksTo(t, body) {
			if b := u.Query().Get("bucket"); strings.HasSuffix(b, "s") {
				t.Errorf("%s: link with a plural bucket: %s", plural, u)
			}
		}
		if !strings.Contains(body, "bucket="+one) {
			t.Errorf("%s: no link keeps bucket=%s", plural, one)
		}
	}
}

// TestOverviewUnknownStep shows a step that is neither singular nor plural is still refused with the same message.
func TestOverviewUnknownStep(t *testing.T) {
	s := ovServer(t, sampleQuery())
	resolveRange = filterq.Range
	for _, b := range []string{"months", "hourss", "Hours"} {
		want := `This range cannot be shown: bucket "` + b + `" is not one of auto, hour, day, week.`
		rec := get(t, s, "/api/overview?range=30d&bucket="+url.QueryEscape(b))
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusBadRequest || body["error"] != want {
			t.Errorf("%s: %d %s", b, rec.Code, rec.Body.String())
		}
	}
}
