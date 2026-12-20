package cli

import (
	"bytes"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
)

func TestPrintConfigWarnings(t *testing.T) {
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetErr(&buf)
	printConfigWarnings(cmd, config.Config{Warnings: []string{"a", "b"}})
	if got, want := buf.String(), "wavego: config: a\nwavego: config: b\n"; got != want {
		t.Fatalf("warnings printed %q, want %q", got, want)
	}
}
