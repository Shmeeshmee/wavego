package report

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Clipboard copies text with wl-copy (Wayland), else xclip (X11), as the shell version did. Its fields are
// seams for tests; the zero value uses the real environment.
type Clipboard struct {
	Getenv   func(string) string
	LookPath func(string) (string, error)
	Pipe     func(input, name string, args ...string) error
}

// Copy copies text and returns one line saying what happened. A missing display or tool is not an error: the
// copy is skipped and the line says so. err is set only when the tool ran and failed.
func (c Clipboard) Copy(text string) (string, error) {
	getenv, look, pipe := c.Getenv, c.LookPath, c.Pipe
	if getenv == nil {
		getenv = os.Getenv
	}
	if look == nil {
		look = exec.LookPath
	}
	if pipe == nil {
		pipe = runPipe
	}
	type tool struct {
		env, name string
		args      []string
	}
	tools := []tool{{"WAYLAND_DISPLAY", "wl-copy", nil}, {"DISPLAY", "xclip", []string{"-selection", "clipboard"}}}
	display := false
	for _, t := range tools {
		if getenv(t.env) == "" {
			continue
		}
		display = true
		if _, err := look(t.name); err != nil {
			continue
		}
		if err := pipe(text, t.name, t.args...); err != nil {
			return fmt.Sprintf("clipboard: %s failed; the report is printed above", t.name),
				fmt.Errorf("copy the report with %s: %w", t.name, err)
		}
		return fmt.Sprintf("clipboard: report copied with %s", t.name), nil
	}
	if !display {
		return "clipboard: skipped, no display (WAYLAND_DISPLAY and DISPLAY are unset)", nil
	}
	return "clipboard: skipped, neither wl-copy nor xclip is installed", nil
}

func runPipe(input, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin = strings.NewReader(input)
	return cmd.Run()
}
