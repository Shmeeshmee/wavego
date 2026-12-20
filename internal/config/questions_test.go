package config

import "testing"

// TestNotifyQuestions shows notify.questions: true by default, parsed from [notify], shown in the
// Notifications group of the Settings page and changeable there (v2.12 SPEC Q8).
func TestNotifyQuestions(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if !c.Notify.Questions {
		t.Fatal("notify.questions is not true by default")
	}
	if err := Parse(&c, "[notify]\nquestions = false\n"); err != nil || c.Notify.Questions {
		t.Fatalf("parse: %v %+v", err, c.Notify)
	}
	if err := Parse(&c, "[notify]\nquestions = \"no\"\n"); err == nil {
		t.Fatal("a string for notify.questions was accepted")
	}
	var found bool
	for _, s := range Settings(Default()) {
		if s.Key == "notify.questions" {
			found = true
			if s.Group != GroupNotify || s.Kind != "bool" || !s.Editable || s.Default != "true" || s.Value != "true" {
				t.Errorf("setting %+v", s)
			}
		}
	}
	if !found {
		t.Fatal("notify.questions is not on the Settings page")
	}
	if err := Validate("notify.questions", "false", 0); err != nil {
		t.Errorf("validate false: %v", err)
	}
}
