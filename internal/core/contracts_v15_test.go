package core

import (
	"encoding/json"
	"reflect"
	"testing"
)

// TestFoldIgnoresSettingsChanged shows that settings.changed is a known event that changes nothing in the
// folded state.
func TestFoldIgnoresSettingsChanged(t *testing.T) {
	known := false
	for _, typ := range EventTypes {
		known = known || typ == EvSettingsChanged
	}
	if !known || EvSettingsChanged != "settings.changed" {
		t.Fatalf("settings.changed is not in EventTypes")
	}
	base := []Event{started(),
		ev(1, EvBatchStarted, 1, "", BatchStartedData{Packages: []PackageID{"1.1"}, BaseHead: "a"}),
	}
	changed := ev(2, EvSettingsChanged, 0, "", SettingsChangedData{Keys: []string{"memory.max_sessions"}})
	if with, without := Fold(append(append([]Event{}, base...), changed)), Fold(base); !reflect.DeepEqual(with, without) {
		t.Fatalf("settings.changed changed the state:\n%+v\n%+v", with, without)
	}
	var d SettingsChangedData
	if err := changed.Decode(&d); err != nil || !reflect.DeepEqual(d.Keys, []string{"memory.max_sessions"}) {
		t.Fatalf("%v %+v", err, d)
	}
	if b, _ := json.Marshal(d); string(b) != `{"keys":["memory.max_sessions"]}` {
		t.Fatal(string(b))
	}
}
