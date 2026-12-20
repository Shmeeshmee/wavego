package config

import (
	"strings"
	"testing"
	"time"
)

// TestRetentionQuestions: retention.questions defaults to 14 days, takes a duration above 0, and is listed
// read only.
func TestRetentionQuestions(t *testing.T) {
	c, err := parse(t, "")
	if err != nil || c.Retention.Questions != 336*time.Hour {
		t.Fatalf("default: %s, %v", c.Retention.Questions, err)
	}
	for in, want := range map[string]time.Duration{`"7d"`: 168 * time.Hour, `"48h"`: 48 * time.Hour} {
		c, err := parse(t, "[retention]\nquestions = "+in+"\n")
		if err != nil || c.Retention.Questions != want {
			t.Errorf("%s: got %s, %v", in, c.Retention.Questions, err)
		}
	}
	for _, in := range []string{`"0"`, `"-1h"`, `"soon"`} {
		if _, err := parse(t, "[retention]\nquestions = "+in+"\n"); err == nil || !strings.Contains(err.Error(), "retention.questions") {
			t.Errorf("%s: want an error naming retention.questions, got %v", in, err)
		}
	}
	for _, s := range Settings(Default()) {
		if s.Key == "retention.questions" {
			if s.Editable || s.Kind != "duration" || s.Default != "336h" {
				t.Fatalf("%+v", s)
			}
			return
		}
	}
	t.Fatal("retention.questions is not among the settings")
}
