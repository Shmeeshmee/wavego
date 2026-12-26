package store

import "sync"

// stubGraphs stands in for the field HistoryLine.Graph until the history keeps it: the graph of a run, by run
// id. The method has the field's name on purpose, so that the two do not compile together: delete this file
// then, and read the field in graphOf.
var stubGraphs sync.Map

// Graph is what each package of a graph run waits on; nil for a run with batches.
func (l *HistoryLine) Graph() map[string][]string {
	g, _ := stubGraphs.Load(l.ID)
	m, _ := g.(map[string][]string)
	return m
}
