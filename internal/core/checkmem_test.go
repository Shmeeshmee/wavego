package core

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestCheckFinishedMemFields: check.finished carries oom and mem_cap when set, and lines without them read
// as before.
func TestCheckFinishedMemFields(t *testing.T) {
	b, err := json.Marshal(CheckFinishedData{Name: "make test", OOM: true, MemCap: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"oom":true`) || !strings.Contains(string(b), `"mem_cap":1073741824`) {
		t.Errorf("encoded %s", b)
	}
	b, _ = json.Marshal(CheckFinishedData{Name: "make test", OK: true})
	if strings.Contains(string(b), "oom") || strings.Contains(string(b), "mem_cap") {
		t.Errorf("unset fields are written: %s", b)
	}
	var old CheckFinishedData
	if err := json.Unmarshal([]byte(`{"name":"x","ok":true,"exit":0,"duration_ms":5,"log":"l"}`), &old); err != nil || old.OOM || old.MemCap != 0 {
		t.Errorf("an older line: %+v, %v", old, err)
	}
}
