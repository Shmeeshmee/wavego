package web

import (
	"testing"

	"github.com/Shmeeshmee/wavego/internal/store"
)

// TestCauseWordsFollowTheStore: the Overview names every cause the store counts, in the store's order.
func TestCauseWordsFollowTheStore(t *testing.T) {
	t.Parallel()
	if len(causeWords) != len(store.Causes) {
		t.Fatalf("%d cause words, the store has %d causes", len(causeWords), len(store.Causes))
	}
	for i, c := range store.Causes {
		if causeWords[i].Key != c {
			t.Errorf("cause %d: page has %q, store has %q", i, causeWords[i].Key, c)
		}
	}
}
