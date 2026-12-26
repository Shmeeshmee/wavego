package shared

// File stands in for the type of file.go until that file is here; delete this file then.
type File struct {
	Shared                []string
	Env                   []string
	Create, Drop, Prepare string
}
