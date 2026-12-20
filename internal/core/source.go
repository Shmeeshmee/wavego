package core

// The kinds of plan source (v1.9 INTERFACES §2).
const (
	PlanRepo  = "repo"  // a folder of the repository
	PlanStore = "store" // a plan kept in $WAVEGO_HOME, outside every checkout
)

// PlanSource is where a plan's files are read from: a repository folder or a stored plan.
type PlanSource interface {
	Kind() string                         // "repo" | "store"
	Name() string                         // the folder relative to the repository, or the stored plan's name
	Path() string                         // an absolute folder that holds the files
	ReadFile(name string) ([]byte, error) // name relative to the plan; fs.ErrNotExist when absent
	Files() ([]string, error)             // relative names, sorted
}

// SourceKind is the kind of plan a run was created with: m.PlanKind, or "repo" for an older run that does not
// record it.
func (m RunMeta) SourceKind() string {
	if m.PlanKind == "" {
		return PlanRepo
	}
	return m.PlanKind
}
