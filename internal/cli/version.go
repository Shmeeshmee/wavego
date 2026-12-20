package cli

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/buildinfo"
)

// buildInfo is buildinfo.Get; tests replace it.
var buildInfo = buildinfo.Get

// versionOut is what `wavego version --json` prints: every field of the build, its short form and its line.
type versionOut struct {
	buildinfo.Info
	Short string `json:"short"`
	Line  string `json:"line"`
}

func newVersionCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print which build of wavego this is",
		Long: "version prints one line: wavego <version> (<revision>, <commit time>), with +dirty after the\n" +
			"revision when the tree it was built from had changes not committed. All of it is read from the\n" +
			"binary itself. --json prints the fields.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error {
			i := buildInfo()
			if !asJSON {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), i.Line())
				return err
			}
			b, err := json.MarshalIndent(versionOut{Info: i, Short: i.Short(), Line: i.Line()}, "", "  ")
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), string(b))
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the fields as JSON")
	return cmd
}
