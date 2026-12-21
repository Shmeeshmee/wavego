package prsize

// Batch is one batch of a run as the split sees it: its number, its integration commit, its real-code lines
// (from the previous batch's integration commit, or the base) and its packages.
type Batch struct {
	N        int
	Commit   string
	Lines    int
	Packages []string
}

// Part is one pull request of a split run: consecutive batches whose lines stay at or under the limit.
type Part struct {
	Batches []Batch
	Lines   int
	Over    bool // one batch alone above the limit
}

// Split groups consecutive batches into parts of at most max real-code lines each; a batch alone over the
// limit is its own part.
//
// A stub until the planner lands: it returns nil.
func Split(batches []Batch, max int) []Part {
	return nil
}
