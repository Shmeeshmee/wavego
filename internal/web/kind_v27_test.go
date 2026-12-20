package web

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/nodetest"
)

// TestKindIntegrationSuggested (v2.7 SPEC §5): the filter bar suggests the values of the facets the Overview
// sends, so with the store's facets (integration under kind, none under type) it offers kind:integration and
// no longer type:integration.
func TestKindIntegrationSuggested(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("static", "filterbar.js"))
	if err != nil {
		t.Fatal(err)
	}
	script := `
const assert = require('assert');
const fb = require(process.argv[1]);
const facets = {
  kind: [{value: 'plan', count: 9}, {value: 'integration', count: 4}, {value: 'land', count: 0}],
  type: [{value: 'feature', count: 5}, {value: 'none', count: 2}]
};
assert.deepStrictEqual(fb.suggest('kind:', facets).map(s => s.text), ['kind:plan', 'kind:integration', 'kind:land']);
assert.deepStrictEqual(fb.suggest('-kind:int', facets).map(s => [s.text, s.count]), [['-kind:integration', 4]]);
assert.deepStrictEqual(fb.suggest('type:int', facets), []);
console.log('ok');`
	out, err := nodetest.Run(t, "", "-e", script, path)
	if err != nil || strings.TrimSpace(out) != "ok" {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
