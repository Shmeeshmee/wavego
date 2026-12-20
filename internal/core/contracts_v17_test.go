package core

import (
	"encoding/json"
	"testing"
)

// TestPkgQueuedBriefBytes: a pkg.queued line reads with and without the brief sizes of v1.7, and zero sizes
// are left out when it is written.
func TestPkgQueuedBriefBytes(t *testing.T) {
	var old, sized PkgQueuedData
	if err := json.Unmarshal([]byte(`{"lease":"l1","estimate":2048,"class":"bare"}`), &old); err != nil ||
		old.BriefBytes != 0 || old.BriefInlinedBytes != 0 || old.Lease != "l1" || old.Estimate != 2048 {
		t.Fatalf("old line: %+v %v", old, err)
	}
	if err := json.Unmarshal([]byte(`{"lease":"l2","estimate":1,"brief_bytes":9000,"brief_inlined_bytes":30000}`), &sized); err != nil ||
		sized.BriefBytes != 9000 || sized.BriefInlinedBytes != 30000 || sized.Lease != "l2" {
		t.Fatalf("new line: %+v %v", sized, err)
	}
	if b, _ := json.Marshal(PkgQueuedData{Lease: "l1", Estimate: 1}); string(b) != `{"lease":"l1","estimate":1}` {
		t.Fatal(string(b))
	}
}
