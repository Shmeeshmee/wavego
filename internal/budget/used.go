package budget

// Used splits the inlined reads of a brief (repository-relative paths) into those the session's tool calls or
// its report referred to and those it never used (SPEC U1).
//
// A stub of the contracts package: it returns the zero Use until the matching is written.
func Used(inlined []string, worktree, repoRoot string, tools []ToolInput, report string) Use {
	return Use{}
}
