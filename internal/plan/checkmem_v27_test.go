package plan

import (
	"strings"
	"testing"
)

// TestCheckMemHeader: "# check-mem:" is kept as written, "-" or no header leaves it empty, a bad size is an
// error that names the line.
func TestCheckMemHeader(t *testing.T) {
	const rows = "# package\ttickets\ttitle\thold\n1.1\t-\tOne\t\n"
	for header, want := range map[string]string{"# check-mem: 6G\n": "6G", "# check-mem: off\n": "off", "# check-mem: 0\n": "0",
		"# check-mem: -\n": "", "": ""} {
		p, err := Parse([]byte("# prefix: ab1\n" + header + rows))
		if err != nil || p.CheckMem != want {
			t.Errorf("%q: %q %v, want %q", header, p.CheckMem, err, want)
		}
	}
	if _, err := Parse([]byte("# prefix: ab1\n# check-mem: lots\n" + rows)); err == nil || !strings.Contains(err.Error(), "line 2: check-mem") {
		t.Errorf("bad size: %v", err)
	}
}
