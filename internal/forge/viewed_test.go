package forge

import "testing"

// The stubs of v2.22 give an error and stand in until the calls behind them are built.
func TestViewedStubs(t *testing.T) {
	_, f := fake()
	if files, err := f.PRFiles(3); err == nil || files != nil {
		t.Fatalf("PRFiles: %v %v", files, err)
	}
	if n, err := f.MarkViewed(3, []string{"a_test.go"}); err == nil || n != 0 {
		t.Fatalf("MarkViewed: %d %v", n, err)
	}
}
