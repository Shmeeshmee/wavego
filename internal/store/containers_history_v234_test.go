package store_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/store/storetest"
)

// v2.34 SPEC C6: the history line keeps the times of each package's containers, and says nothing for one without.
func TestContainersInHistory(t *testing.T) {
	home := t.TempDir()
	storetest.SeedContainers(t, home, true)
	b, err := os.ReadFile(filepath.Join(home, "history.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var l store.HistoryLine
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	type times struct {
		waited, up time.Duration
		peak       int64
	}
	got := map[core.PackageID]times{}
	for _, p := range l.Packages {
		got[p.ID] = times{p.ContainersWaited, p.ContainersUp, p.ContainersPeak}
	}
	want := map[core.PackageID]times{"1.1": {2 * time.Minute, 10 * time.Minute, 3 << 29},
		"1.2": {30 * time.Second, 7 * time.Minute, 2 << 30}, "1.3": {}, "1.4": {}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("history: %+v, want %+v", got, want)
	}
	if n := strings.Count(string(b), "ContainersUp"); n != 2 {
		t.Errorf("%d packages with the time of containers, want 2: %s", n, b)
	}
}

// A stack left by a killed supervisor counts until the last event before the resume, one that is up until the end.
func TestContainerTimesOfResumedRun(t *testing.T) {
	at := func(min int, typ string, pkg core.PackageID, data any) core.Event {
		e := core.NewEvent(typ, data)
		e.Time, e.Pkg = storetest.Start.Add(time.Duration(min)*time.Minute), pkg
		return e
	}
	evs := []core.Event{
		at(0, core.EvRunStarted, "", core.RunStartedData{}),
		at(1, core.EvContainers, "1.1", core.ContainersData{State: core.ContainersUp, Services: []string{"db"}, WaitedMS: 1000}),
		at(5, core.EvWarning, "", core.WarningData{Text: "x"}),
		at(60, core.EvRunStarted, "", core.RunStartedData{}),
		at(61, core.EvContainers, "1.1", core.ContainersData{State: core.ContainersUp, Services: []string{"cache"}, WaitedMS: 2000}),
	}
	got := store.ContainerTimesOf(evs, storetest.Start.Add(64*time.Minute))
	want := map[core.PackageID]store.ContainerTimes{"1.1": {Services: []string{"cache", "db"}, Waited: 3 * time.Second, Up: 7 * time.Minute}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, want %+v", got, want)
	}
}
