package config

import (
	"strings"
	"testing"
)

// TestCheckMemory: check.memory defaults to 4G, reads sizes the way the other sizes are read, 0 and off give
// no cap, a bad value is refused, and the Settings page lists it read only.
func TestCheckMemory(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	if m := Default().Check.Memory; m != 4<<30 {
		t.Fatalf("default %d", m)
	}
	for text, want := range map[string]int64{`"6G"`: 6 << 30, `"512M"`: 512 << 20, `"1.5GiB"`: 3 << 29, `"0"`: 0, `"off"`: 0, `"Off"`: 0} {
		c := Default()
		if err := Parse(&c, "[check]\nmemory = "+text+"\n"); err != nil || c.Check.Memory != want {
			t.Errorf("memory = %s: %d %v, want %d", text, c.Check.Memory, err, want)
		}
	}
	for _, bad := range []string{`"lots"`, `"-1G"`, `4`} {
		c := Default()
		if err := Parse(&c, "[check]\nmemory = "+bad+"\n"); err == nil || !strings.Contains(err.Error(), "check.memory") {
			t.Errorf("memory = %s: %v", bad, err)
		}
		if c.Check.Memory != 4<<30 {
			t.Errorf("memory = %s: changed to %d", bad, c.Check.Memory)
		}
	}
	if FormatCheckMemory(0) != "off" || FormatCheckMemory(6<<30) != "6G" {
		t.Error("FormatCheckMemory")
	}
	c := Default()
	c.Check.Memory = 0
	for _, s := range Settings(c) {
		if s.Key == "check.memory" {
			if s.Editable || s.Default != "4G" || s.Value != "off" || !strings.Contains(s.How, "memory under [check]") {
				t.Errorf("setting %+v", s)
			}
			return
		}
	}
	t.Error("check.memory is not listed")
}
