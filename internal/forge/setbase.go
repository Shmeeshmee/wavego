package forge

import "strconv"

// SetBase re-points a pull request to another base branch with `gh pr edit N --base B`. It never forces
// anything; GitHub refuses a base that does not exist.
func (g *gh) SetBase(number int, base string) error {
	_, err := g.run("pr", "edit", strconv.Itoa(number), "--base", base)
	return err
}
