package config

import (
	"strings"
	"testing"
	"time"
)

func TestRetentionPlansDefaultAndOverride(t *testing.T) {
	c, err := parse(t, "")
	if err != nil || c.Retention.Plans != 720*time.Hour {
		t.Fatalf("default: %s, %v", c.Retention.Plans, err)
	}
	for in, want := range map[string]time.Duration{`"30d"`: 720 * time.Hour, `"48h"`: 48 * time.Hour, `"0"`: 0, `"0s"`: 0} {
		c, err := parse(t, "[retention]\nplans = "+in+"\n")
		if err != nil || c.Retention.Plans != want {
			t.Errorf("%s: got %s, %v", in, c.Retention.Plans, err)
		}
	}
	for _, in := range []string{`"-1h"`, `"soon"`} {
		_, err := parse(t, "[retention]\nplans = "+in+"\n")
		if err == nil || !strings.Contains(err.Error(), "retention.plans") {
			t.Errorf("%s: want an error naming retention.plans, got %v", in, err)
		}
	}
	if _, err := parse(t, "[retention]\nplans = 3\n"); err == nil {
		t.Error("a number without a unit: want an error")
	}
}

func TestRetentionPlansSettingReadOnly(t *testing.T) {
	c := Default()
	c.Retention.Plans = 48 * time.Hour
	for _, s := range Settings(c) {
		if s.Key != "retention.plans" {
			continue
		}
		if s.Editable || s.Group != GroupReadOnly || s.Kind != "duration" || s.Default != "720h" || s.Value != "48h" ||
			!strings.Contains(s.How, "[retention]") {
			t.Fatalf("%+v", s)
		}
		return
	}
	t.Fatal("retention.plans is not among the settings")
}
