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

// Split groups consecutive batches into parts of at most max real-code lines each, in order; a batch alone
// over the limit is its own part, marked Over. A max of 0 or less is no limit: one part with every batch.
func Split(batches []Batch, max int) []Part {
	if len(batches) == 0 {
		return nil
	}
	if max <= 0 {
		p := Part{Batches: append([]Batch(nil), batches...)}
		for _, b := range batches {
			p.Lines += b.Lines
		}
		return []Part{p}
	}
	var parts []Part
	var cur Part
	flush := func() {
		if len(cur.Batches) > 0 {
			parts = append(parts, cur)
			cur = Part{}
		}
	}
	for _, b := range batches {
		if b.Lines > max {
			flush()
			parts = append(parts, Part{Batches: []Batch{b}, Lines: b.Lines, Over: true})
			continue
		}
		if cur.Lines+b.Lines > max {
			flush()
		}
		cur.Batches = append(cur.Batches, b)
		cur.Lines += b.Lines
	}
	flush()
	return parts
}
