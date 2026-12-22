package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// land.merge_by_repo (v2.27 SPEC M1): entries read like tickets.jira_projects, paths cleaned, blanks left out.
func TestMergeByRepoParsed(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if c.Land.MergeByRepo == nil || len(c.Land.MergeByRepo) != 0 {
		t.Fatalf("default %v", c.Land.MergeByRepo)
	}
	text := "[land]\nmerge = \"rebase\"\nmerge_by_repo = [\" /src/app/=merge \", \"\", \"/src/lib=squash\"]\n"
	if err := Parse(&c, text); err != nil {
		t.Fatal(err)
	}
	if len(c.Land.MergeByRepo) != 2 || c.Land.MergeByRepo["/src/app"] != "merge" || c.Land.MergeByRepo["/src/lib"] != "squash" {
		t.Fatalf("parsed %v", c.Land.MergeByRepo)
	}
	for repo, want := range map[string]string{"/src/app": "merge", "/src/app/": "merge", "/src/lib": "squash", "/src/other": "rebase", "": "rebase"} {
		if got := c.Land.MergeFor(repo); got != want {
			t.Errorf("MergeFor(%q) = %q, want %q", repo, got, want)
		}
	}
	if !c.Land.MergeListed("/src/app/") || c.Land.MergeListed("/src/other") {
		t.Fatal("MergeListed")
	}
	if got := (Land{}).MergeFor("/src/app"); got != "squash" {
		t.Fatalf("nothing set: %q", got)
	}
}

// Each bad entry is refused with an error that names it.
func TestMergeByRepoRefused(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	for entries, want := range map[string]string{
		`["/src/app"]`:                           `land.merge_by_repo: "/src/app": write it like`,
		`["src/app=merge"]`:                      `land.merge_by_repo: "src/app=merge": the repository is not an absolute path`,
		`["/src/app=fast"]`:                      `land.merge_by_repo: "/src/app=fast": "fast" is not a merge method; use one of squash, merge, rebase`,
		`["/src/app=merge", "/src/app/=rebase"]`: `land.merge_by_repo: "/src/app/=rebase" lists /src/app a second time`,
	} {
		c := Default()
		err := Parse(&c, "[land]\nmerge_by_repo = "+entries+"\n")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", entries, err, want)
		}
	}
}

// The Settings page shows land.merge_by_repo under Land as a text area; what it sends is checked, written,
// loads back and is shown again.
func TestMergeByRepoSettingsRoundTrip(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	var s Setting
	for _, x := range Settings(Default()) {
		if x.Key == "land.merge_by_repo" {
			s = x
		}
	}
	if s.Group != GroupLand || s.Kind != "lines" || !s.Editable || s.Default != "" || s.Value != "" {
		t.Fatalf("setting %+v", s)
	}
	for _, ok := range []string{"", "/src/app=merge\n\n/src/lib=rebase\n"} {
		if err := Validate("land.merge_by_repo", ok, 0); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for bad, want := range map[string]string{"/src/app": "write it like", "/src/app=fast": "is not a merge method",
		"src/app=merge": "not an absolute path", "/src/app=merge\n/src/app=squash": "a second time"} {
		if err := Validate("land.merge_by_repo", bad, 0); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("# mine\n[land]\nmerge = \"rebase\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Set(path, map[string]string{"land.merge_by_repo": " /src/lib=squash\r\n\n/src/app/=merge\n"}); err != nil {
		t.Fatal(err)
	}
	c, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Land.Merge != "rebase" || c.Land.MergeFor("/src/app") != "merge" || c.Land.MergeFor("/src/lib") != "squash" {
		t.Fatalf("loaded %+v", c.Land)
	}
	for _, x := range Settings(c) {
		if x.Key == "land.merge_by_repo" && x.Value != "/src/app=merge\n/src/lib=squash" {
			t.Fatalf("shown %q", x.Value)
		}
	}
	if err := Set(path, map[string]string{"land.merge_by_repo": "/src/app=fast"}); err == nil {
		t.Fatal("a bad method was written")
	}
	if err := Set(path, map[string]string{"land.merge_by_repo": "\n"}); err != nil {
		t.Fatal(err)
	}
	if c, err = LoadFile(path); err != nil || len(c.Land.MergeByRepo) != 0 {
		t.Fatalf("emptied: %v %v", err, c.Land.MergeByRepo)
	}
}
