package plan

import (
	"reflect"
	"strings"
	"testing"
)

const issuePlan = "# prefix: iss1\n# title: Fix the thing\n# issue: 12\n1.1\t\tOne\t\n"

func TestIssueHeaderParsed(t *testing.T) {
	for _, v := range []string{"12", "#12", " 12 "} {
		data := []byte(strings.Replace(issuePlan, "# issue: 12", "# issue: "+v, 1))
		if _, err := Parse(data); err != nil {
			t.Errorf("%q: %v", v, err)
		}
		if n, err := IssueOf(data); err != nil || n != 12 {
			t.Errorf("%q: IssueOf %d %v", v, n, err)
		}
	}
	src := memSource{name: "issue-12", files: map[string][]byte{
		RunFile:     []byte(issuePlan),
		"README.md": []byte("\n# Make the export keep the column order.\n\nMore text.\n"),
	}}
	n, sum, err := Issue(src)
	if err != nil || n != 12 || sum != "Make the export keep the column order." {
		t.Errorf("Issue: %d %q %v", n, sum, err)
	}
	delete(src.files, "README.md")
	if n, sum, err := Issue(src); err != nil || n != 12 || sum != "" {
		t.Errorf("Issue without README: %d %q %v", n, sum, err)
	}
}

func TestIssueHeaderRefused(t *testing.T) {
	for _, v := range []string{"", "0", "-3", "twelve", "1.5", "12 13"} {
		data := []byte(strings.Replace(issuePlan, "# issue: 12", "# issue: "+v, 1))
		_, err := Parse(data)
		if err == nil || !strings.Contains(err.Error(), "line 3: issue:") {
			t.Errorf("Parse %q: %v", v, err)
		}
		if _, err := IssueOf(data); err == nil || !strings.Contains(err.Error(), "line 3: issue:") {
			t.Errorf("IssueOf %q: %v", v, err)
		}
		if _, _, err := Issue(memSource{files: map[string][]byte{RunFile: data}}); err == nil {
			t.Errorf("Issue %q: no error", v)
		}
	}
}

// TestNoIssueHeaderUnchanged: the header changes nothing else of the plan, and a plan without it, such as the
// sample plans, has issue 0 and no summary even when it has a README.md.
func TestNoIssueHeaderUnchanged(t *testing.T) {
	with, err := Parse([]byte(issuePlan))
	if err != nil {
		t.Fatal(err)
	}
	without, err := Parse([]byte(strings.Replace(issuePlan, "# issue: 12\n", "", 1)))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(with, without) {
		t.Errorf("the header changed the plan:\n%+v\n%+v", with, without)
	}
	src := memSource{files: map[string][]byte{RunFile: []byte(strings.Replace(issuePlan, "# issue: 12\n", "", 1)),
		"README.md": []byte("# A plan\n")}}
	if n, sum, err := Issue(src); n != 0 || sum != "" || err != nil {
		t.Errorf("no header: %d %q %v", n, sum, err)
	}
	demo := Dir(repoRoot(t) + "/testdata/plans/demo")
	if n, sum, err := Issue(demo); n != 0 || sum != "" || err != nil {
		t.Errorf("demo plan: %d %q %v", n, sum, err)
	}
}

const jiraPlan = "# prefix: i10042\n# title: Fix the thing\n# jira: APP-12 https://example.atlassian.net/browse/APP-12\n1.1\t\tOne\t\n"

func TestJiraHeaderParsed(t *testing.T) {
	for _, tc := range []struct{ val, key, url string }{
		{"APP-12 https://example.atlassian.net/browse/APP-12", "APP-12", "https://example.atlassian.net/browse/APP-12"},
		{" APP-12 ", "APP-12", ""},
		{"AB2_X-7 http://127.0.0.1/browse/AB2_X-7", "AB2_X-7", "http://127.0.0.1/browse/AB2_X-7"},
	} {
		data := []byte(strings.Replace(jiraPlan, "APP-12 https://example.atlassian.net/browse/APP-12", tc.val, 1))
		if _, err := Parse(data); err != nil {
			t.Errorf("%q: %v", tc.val, err)
		}
		if k, u, err := JiraOf(data); err != nil || k != tc.key || u != tc.url {
			t.Errorf("%q: JiraOf %q %q %v", tc.val, k, u, err)
		}
	}
	src := memSource{name: "issue-10042", files: map[string][]byte{
		RunFile: []byte(jiraPlan), "README.md": []byte("# Keep the column order.\n"),
	}}
	k, u, sum, err := Jira(src)
	if err != nil || k != "APP-12" || u != "https://example.atlassian.net/browse/APP-12" || sum != "Keep the column order." {
		t.Errorf("Jira: %q %q %q %v", k, u, sum, err)
	}
	if n, sum, err := Issue(src); err != nil || n != 0 || sum != "" {
		t.Errorf("Issue of a Jira plan: %d %q %v", n, sum, err)
	}
	// A GitHub plan has no Jira issue.
	gh := memSource{files: map[string][]byte{RunFile: []byte(issuePlan), "README.md": []byte("Sum.\n")}}
	if k, u, sum, err := Jira(gh); err != nil || k != "" || u != "" || sum != "" {
		t.Errorf("Jira of a GitHub plan: %q %q %q %v", k, u, sum, err)
	}
}

func TestJiraHeaderRefused(t *testing.T) {
	for _, v := range []string{"", "12", "app-12", "APP-0", "APP12", "APP-12 example.atlassian.net", "APP-12 https://a https://b"} {
		data := []byte(strings.Replace(jiraPlan, "APP-12 https://example.atlassian.net/browse/APP-12", v, 1))
		if _, err := Parse(data); err == nil || !strings.Contains(err.Error(), "line 3: jira:") {
			t.Errorf("Parse %q: %v", v, err)
		}
		if _, _, err := JiraOf(data); err == nil || !strings.Contains(err.Error(), "line 3: jira:") {
			t.Errorf("JiraOf %q: %v", v, err)
		}
		if _, _, _, err := Jira(memSource{files: map[string][]byte{RunFile: data}}); err == nil {
			t.Errorf("Jira %q: no error", v)
		}
	}
}

// TestIssueAndJiraRefused: a plan never has both lines; it is refused when it loads, naming both lines.
func TestIssueAndJiraRefused(t *testing.T) {
	data := []byte(strings.Replace(jiraPlan, "# title:", "# issue: 12\n# title:", 1))
	_, err := Parse(data)
	if err == nil || !strings.Contains(err.Error(), "line 4:") || !strings.Contains(err.Error(), "line 2)") ||
		!strings.Contains(err.Error(), "both") {
		t.Fatalf("Parse: %v", err)
	}
	src := memSource{name: "both", files: map[string][]byte{RunFile: data}}
	if _, err := Load(src); err == nil {
		t.Fatal("Load accepted a plan with both lines")
	}
}
