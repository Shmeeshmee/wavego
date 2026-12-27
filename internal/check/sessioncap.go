package check

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Shmeeshmee/wavego/internal/config"
)

// GroupLimit returns the memory limit in bytes that holds for this process and everything it starts without a
// scope of its own: the smallest memory.max of its cgroup v2 group and the groups above it; 0 when there is
// none or it cannot be read (SPEC v2.36 S3).
func GroupLimit() int64 {
	return groupLimit(func(name string) (string, error) {
		b, err := os.ReadFile(name)
		return string(b), err
	})
}

// groupLimit is GroupLimit over the files read gives. A group without a memory.max file, such as the root,
// has no limit of its own; any other file that does not read makes the whole answer 0, as the limit that
// holds is then not known.
func groupLimit(read func(name string) (string, error)) int64 {
	text, err := read("/proc/self/cgroup")
	if err != nil {
		return 0
	}
	group, ok := groupPath(text)
	if !ok {
		return 0
	}
	limit := int64(math.MaxInt64)
	for ; ; group = path.Dir(group) {
		text, err := read(filepath.Join("/sys/fs/cgroup", group, "memory.max"))
		if err == nil {
			n, ok := parseMemoryMax(text)
			if !ok {
				return 0
			}
			limit = min(limit, n)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return 0
		}
		if group == "/" {
			break
		}
	}
	if limit == math.MaxInt64 {
		return 0
	}
	return limit
}

// groupPath returns the cgroup v2 path in the text of /proc/<pid>/cgroup: its line "0::<path>".
func groupPath(text string) (string, bool) {
	for _, line := range strings.Split(text, "\n") {
		if p, ok := strings.CutPrefix(line, "0::"); ok && strings.HasPrefix(p, "/") {
			return path.Clean(p), true
		}
	}
	return "", false
}

// parseMemoryMax reads the text of a memory.max file; "max", no limit, is math.MaxInt64.
func parseMemoryMax(text string) (int64, bool) {
	text = strings.TrimSpace(text)
	if text == "max" {
		return math.MaxInt64, true
	}
	n, err := strconv.ParseInt(text, 10, 64)
	return n, err == nil && n >= 0
}

// sessionCapLine says that the session's cap of limit bytes holds for a check without a cap of its own, and
// names a cap to give it: one and a half times the limit, rounded up to a whole gigabyte.
func sessionCapLine(limit int64) string {
	const gig = 1 << 30
	larger := int64(math.Ceil(float64(limit)*1.5/gig)) * gig
	return fmt.Sprintf("wavego check: no memory cap of its own, so the session's cap of %s holds and would end the session; "+
		"give the command a larger cap of its own with --mem %dG", config.FormatSize(limit), larger/gig)
}
