package billing

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSaveLoadClear(t *testing.T) {
	home := t.TempDir()
	if _, ok, err := Load(home, "example-app"); ok || err != nil {
		t.Fatalf("no mark: ok %v err %v", ok, err)
	}
	at := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	m := Mark{BlockedSince: at, Reason: "spending limit", Link: UserLink, Notified: true,
		MergedLocal: []Merged{{Number: 12, URL: "https://github.com/o/r/pull/12", At: at}}}
	if err := Save(home, "example-app", m); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(home, "billing", "example-app.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"blocked_since"`, `"reason"`, `"link"`, `"notified"`, `"merged_local"`, `"number"`, `"url"`, `"time"`} {
		if !contains(string(b), k) {
			t.Fatalf("%s lacks %s", b, k)
		}
	}
	got, ok, err := Load(home, "example-app")
	if !ok || err != nil || !reflect.DeepEqual(got, m) {
		t.Fatalf("%+v %v %v", got, ok, err)
	}
	if err := Clear(home, "example-app"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := Load(home, "example-app"); ok {
		t.Fatal("cleared mark still there")
	}
	if err := Clear(home, "example-app"); err != nil {
		t.Fatalf("clear twice: %v", err)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func TestTexts(t *testing.T) {
	link := "https://github.com/organizations/acme/settings/billing"
	if got, want := StartText("acme/app", link, false), "GitHub billing is blocking CI on acme/app. wavego is running the checks "+
		"locally and carrying on; pull requests merged this way are marked merged on local checks. Add funds or raise "+
		"the limit when you can; nothing is waiting on you. https://github.com/organizations/acme/settings/billing"; got != want {
		t.Fatalf("start:\n%s\n%s", got, want)
	}
	if got, want := StartText("acme/app", link, true), "GitHub billing is blocking CI on acme/app. acme/app's pull requests "+
		"are waiting on you until CI runs again. https://github.com/organizations/acme/settings/billing"; got != want {
		t.Fatalf("waiting:\n%s\n%s", got, want)
	}
	merged := []Merged{{Number: 12, URL: "https://github.com/acme/app/pull/12"}, {Number: 15, URL: "https://github.com/acme/app/pull/15"}}
	if got, want := EndText("acme/app", merged), "CI runs again on acme/app. Merged on local checks while billing was blocked: "+
		"#12 https://github.com/acme/app/pull/12, #15 https://github.com/acme/app/pull/15."; got != want {
		t.Fatalf("end:\n%s\n%s", got, want)
	}
	if got := EndText("acme/app", nil); got != "CI runs again on acme/app." {
		t.Fatalf("end, none merged: %s", got)
	}
	if got := Title("example-app"); got != "wavego · example-app · billing" {
		t.Fatal(got)
	}
}

func TestLinks(t *testing.T) {
	if got := Link("acme", true); got != "https://github.com/organizations/acme/settings/billing" {
		t.Fatal(got)
	}
	if got := Link("someone", false); got != "https://github.com/settings/billing" {
		t.Fatal(got)
	}
}

func TestCopilotReason(t *testing.T) {
	for body, want := range map[string]string{
		"Copilot could not review: your BILLING details need attention": "billing",
		"You have reached your Spending Limit":                          "spending limit",
		"Monthly quota exceeded":                                        "quota",
		"Out of Premium Requests for this month":                        "premium requests",
		"usage limit reached":                                           "usage limit",
		"The last payment did not go through":                           "payment",
		"Looks good; one nit on line 4":                                 "",
	} {
		if got := CopilotReason(body); got != want {
			t.Errorf("%q: %q, want %q", body, got, want)
		}
	}
	for login, want := range map[string]bool{"copilot-pull-request-reviewer[bot]": true, "Copilot": true,
		"copilot-pull-request-reviewer": true, "someone": false, "copilot-fan": false} {
		if IsCopilot(login) != want {
			t.Errorf("IsCopilot(%q) != %v", login, want)
		}
	}
}
