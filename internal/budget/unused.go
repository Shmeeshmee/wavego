package budget

import (
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/store"
)

// UnusedReads gives, for each package of reads, the entries that were inlined and never used in each of the
// project's last three runs that inlined them (SPEC U1).
//
// A stub of the contracts package: it returns nil until the history query is written.
func UnusedReads(project string, runs []store.HistoryLine, reads map[core.PackageID][]string) map[core.PackageID][]string {
	return nil
}
