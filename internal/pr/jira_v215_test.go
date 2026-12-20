package pr

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestForJiraTitleAndBody(t *testing.T) {
	req := core.PRRequest{Head: "feat/i10042", Base: "main", Title: "Fix the export", Body: "## Fix the export\n\nRun `r1`.\n"}
	url := "https://example.atlassian.net/browse/APP-12"
	got := ForJira(req, "APP-12", url, "Make the export keep the column order.")
	if got.Title != "Fix the export (APP-12)" {
		t.Errorf("title %q", got.Title)
	}
	want := "Jira: [APP-12](" + url + ")\n\nMake the export keep the column order.\n\n" + req.Body
	if got.Body != want {
		t.Errorf("body\n%s\nwant\n%s", got.Body, want)
	}
	if strings.Contains(got.Body, "Closes") || got.Head != req.Head || got.Base != req.Base {
		t.Errorf("request %+v", got)
	}
	if again := ForJira(got, "APP-12", url, ""); again.Title != got.Title {
		t.Errorf("suffix added twice: %q", again.Title)
	}
	if b := ForJira(req, "APP-12", "", "").Body; !strings.HasPrefix(b, "Jira: APP-12\n\n## Fix the export") {
		t.Errorf("body without address or summary %q", b)
	}
	if ti := ForJira(core.PRRequest{}, "APP-3", "", "").Title; ti != "(APP-3)" {
		t.Errorf("empty title %q", ti)
	}
	if same := ForJira(req, "", url, "x"); !reflect.DeepEqual(same, req) {
		t.Errorf("no key changed the request: %+v", same)
	}
}
