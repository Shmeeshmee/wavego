package config

import "testing"

// progress.story is on by default, read from [progress], and changeable on the Settings page (v2.28 SPEC S8).
func TestProgressStory(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if !c.Progress.Story {
		t.Fatal("progress.story is not on by default")
	}
	if err := Parse(&c, "[progress]\nstory = false\n"); err != nil || c.Progress.Story {
		t.Fatalf("parse: %v %+v", err, c.Progress)
	}
	d, ok := defOf("progress.story")
	if !ok || d.group != GroupSessions || d.kind != "bool" || d.get(c) != "false" {
		t.Errorf("setting %+v", d)
	}
	if err := Validate("progress.story", "false", 0); err != nil {
		t.Error(err)
	}
}
