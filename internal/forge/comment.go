package forge

import (
	"errors"
	"strconv"
	"strings"
)

// Comment posts a conversation comment on a pull request (v1.8). The body is one argument of gh, never
// read by a shell, so quotes, newlines and a leading dash reach GitHub as written.
func (g *gh) Comment(number int, body string) error {
	if strings.TrimSpace(body) == "" {
		return errors.New("forge: a comment needs a body; nothing was posted")
	}
	_, err := g.run("pr", "comment", strconv.Itoa(number), "--body="+body)
	return err
}
