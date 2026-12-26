package core

import "time"

// Overview is what the Overview page shows for one range and filter.
type Overview struct {
	From, To                  time.Time
	Bucket                    string
	Cards                     Cards
	Previous                  Cards // the period before; zero when the range is "all"
	Buckets                   []Bucket
	Tools                     []NamedDur // time by tool name; checks under the name "check"
	ChecksSlow, ChecksFailing []CheckStat
	Memory                    []MemStat      // per project and class
	Outcomes                  map[string]int // finished, stopped, interrupted, cancelled
	Projects                  []string       // every project present before the project filter was applied, sorted
	Models                    []string
	// Facets are the values of each filter key in the range with their run counts, by key (FacetKeys). A
	// key's counts are taken with every filter term except those of that key.
	Facets map[string][]FacetValue
}

// FacetKeys are the keys of Overview.Facets, in the order a side panel shows them.
var FacetKeys = []string{"project", "model", "type", "status", "kind", "class", "pr", "outcome"}

// FacetValue is one value of a facet: how many runs have it, and whether the filter asks for it (Active) or
// leaves it out (Negated).
type FacetValue struct {
	Value   string `json:"value"`
	Count   int    `json:"count"`
	Active  bool   `json:"active"`
	Negated bool   `json:"negated"`
}

// EmptyFacets is a Facets with every key of FacetKeys and no value.
func EmptyFacets() map[string][]FacetValue {
	m := make(map[string][]FacetValue, len(FacetKeys))
	for _, k := range FacetKeys {
		m[k] = []FacetValue{}
	}
	return m
}

// Cards are the summary numbers at the top of the Overview.
type Cards struct {
	Runs, PackagesDone, PackagesNotDone int
	FailureRate                         float64 // not done / all ended packages
	Cost                                float64
	Tokens                              Usage
	SessionHours                        float64
	MergedPRs                           int
	CostPerMergedPR                     float64
	QueueWaitMedian                     time.Duration
	PeakBytes                           int64
}

// Bucket is one step of the Overview's time axis.
type Bucket struct {
	Start         time.Time
	Cost          map[string]float64 // by project
	Done, NotDone int
	Tokens        map[string]int64 // by model: in + out + cache read + cache write
	QueueWaitMean time.Duration
}

// NamedDur is time spent under one name.
type NamedDur struct {
	Name  string
	Total time.Duration
	Count int
}

// CheckStat is how one check name did.
type CheckStat struct {
	Name         string
	Runs, Failed int
	Mean, Max    time.Duration
}

// MemStat is the memory of the sessions of one project and class.
type MemStat struct {
	Project, Class              string
	Sessions                    int
	Estimate, MeanPeak, MaxPeak int64
}

// PackageRow is one package in a top-N table.
type PackageRow struct {
	Run, Project  string
	Pkg           PackageID
	Model, Effort string
	Cost          float64
	Duration      time.Duration
	Tokens        int64
	Title         string // the title of its run (v2.28)
	Packages      int    // of the summed other row only: how many packages it sums (v2.28)
}

// Container is one container of a package's compose project.
type Container struct {
	ID, Name, Service, Project, Image string
	State, Health                     string
	Restarts, ExitCode                int
	MemBytes                          int64
	StartedAt                         time.Time
}
