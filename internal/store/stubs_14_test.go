package store

// withGraph makes l the line of a graph run. With the field HistoryLine.Graph in place its body is l.Graph = g.
func withGraph(l HistoryLine, g map[string][]string) HistoryLine {
	stubGraphs.Store(l.ID, g)
	return l
}
