package web

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/nodetest"
)

// TestViewsAskBeforeReplace: saving a view under a name already saved asks first (v2.0 SPEC §8): views.js
// holds the question and its two answers, and taken finds a saved name as the server compares it.
func TestViewsAskBeforeReplace(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("static", "views.js"))
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	for _, want := range []string{"is saved already", "Replace it", "Keep it", "data-replace"} {
		if !strings.Contains(js, want) {
			t.Errorf("views.js lacks %q", want)
		}
	}
	abs, err := filepath.Abs(filepath.Join("static", "views.js"))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "taken_test.js")
	src := `'use strict';
const assert = require('assert');
const { taken } = require(process.argv[2]);
assert.strictEqual(taken(['mine', 'all of it'], 'mine'), true);
assert.strictEqual(taken(['mine'], '  mine '), true);
assert.strictEqual(taken(['mine'], 'other'), false);
assert.strictEqual(taken([], 'mine'), false);
assert.strictEqual(taken(['mine'], ''), false);
console.log('ok');
`
	if err := os.WriteFile(script, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := nodetest.Run(t, "", script, abs)
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("node: %v\n%s", err, out)
	}
}
