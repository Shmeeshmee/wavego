package core

import (
	"encoding/json"
	"reflect"
	"testing"
)

// Lines written before v2.1 read as before: no idle reason, no guard name, usage not partial.
func TestV21OlderLines(t *testing.T) {
	var ex SessionExitedData
	if err := json.Unmarshal([]byte(`{"exit":0,"timeout":"idle","duration_ms":5,"usage":{"input":3,"cost_usd":0.5}}`), &ex); err != nil {
		t.Fatal(err)
	}
	if ex.IdleReason != "" || ex.Usage.Partial || ex.Timeout != "idle" || ex.Usage.Input != 3 {
		t.Fatalf("%+v", ex)
	}
	var mp MemPressureData
	if err := json.Unmarshal([]byte(`{"available":1,"floor":2,"stopped_pkg":"1.1","stopped_bytes":3}`), &mp); err != nil {
		t.Fatal(err)
	}
	if mp != (MemPressureData{Available: 1, Floor: 2, StoppedPkg: "1.1", StoppedBytes: 3}) {
		t.Fatalf("%+v", mp)
	}
	// Without the new values nothing new is written, so older readers see the lines they know.
	for _, v := range []any{Usage{Input: 1}, MemPressureData{Floor: 2}} {
		data, _ := json.Marshal(v)
		var m map[string]any
		json.Unmarshal(data, &m)
		for _, k := range []string{"partial", "by", "idle_reason"} {
			if _, ok := m[k]; ok {
				t.Errorf("%s written in %s", k, data)
			}
		}
	}
	data, _ := json.Marshal(SessionExitedData{})
	var m map[string]any
	json.Unmarshal(data, &m)
	if _, ok := m["idle_reason"]; ok {
		t.Errorf("idle_reason written in %s", data)
	}
}

func TestV21NewFieldsRoundTrip(t *testing.T) {
	in := SessionExitedData{Timeout: "idle", IdleReason: "Bash: make test", Usage: Usage{Output: 4, Partial: true}}
	data, _ := json.Marshal(in)
	var out SessionExitedData
	if err := json.Unmarshal(data, &out); err != nil || !reflect.DeepEqual(in, out) {
		t.Fatalf("%s: %+v, %v", data, out, err)
	}
	mp := MemPressureData{StoppedPkg: "2.1", By: "other-run"}
	data, _ = json.Marshal(mp)
	var mp2 MemPressureData
	if err := json.Unmarshal(data, &mp2); err != nil || mp2 != mp {
		t.Fatalf("%s: %+v, %v", data, mp2, err)
	}
}

func TestUsageAddKeepsPartial(t *testing.T) {
	if (Usage{Input: 1}).Add(Usage{Input: 2}).Partial {
		t.Error("whole + whole is partial")
	}
	if s := (Usage{Input: 1}).Add(Usage{Input: 2, Partial: true}); !s.Partial || s.Input != 3 {
		t.Errorf("whole + partial = %+v", s)
	}
}
