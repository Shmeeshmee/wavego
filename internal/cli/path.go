package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
)

// pathList prints run.path of the config file at path.
func pathList(out io.Writer, path string) error {
	cfg, err := config.LoadFile(path)
	if err != nil {
		return err
	}
	if len(cfg.Run.Path) == 0 {
		fmt.Fprintf(out, "no folder is put in front of the PATH of sessions (run.path in %s); `wavego path add <folder>` adds one\n", path)
		return nil
	}
	fmt.Fprintf(out, "folders put in front of the PATH of sessions, checks and integrations, in this order (run.path in %s):\n", path)
	for _, d := range cfg.Run.Path {
		fmt.Fprintf(out, "  %s\n", d)
	}
	return nil
}

// pathAdd adds folder to the end of run.path in the config file at path. The folder is made absolute and must
// exist; one already there changes nothing.
func pathAdd(out io.Writer, path, folder string) error {
	if path == "" {
		return errors.New("no config file: set WAVEGO_CONFIG")
	}
	abs, err := filepath.Abs(folder)
	if err != nil {
		return fmt.Errorf("%s: %w", folder, err)
	}
	fi, err := os.Stat(abs)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("%s does not exist; give a folder that does, such as the one `command -v go` names", abs)
	case err != nil:
		return fmt.Errorf("%s cannot be read: %w", abs, err)
	case !fi.IsDir():
		return fmt.Errorf("%s is a file, not a folder; give the folder it is in", abs)
	}
	cfg, err := config.LoadFile(path)
	if err != nil {
		return err
	}
	for _, d := range cfg.Run.Path {
		if d == abs {
			fmt.Fprintf(out, "%s is already in run.path (%s); nothing changed\n", abs, path)
			return nil
		}
	}
	dirs := append(append([]string{}, cfg.Run.Path...), abs)
	if err := config.Set(path, map[string]string{"run.path": config.ListValue(dirs)}); err != nil {
		return err
	}
	fmt.Fprintf(out, "added %s to run.path (%s); sessions started from now on find its programs\n", abs, path)
	return nil
}

// pathRemove takes folder out of run.path in the config file at path.
func pathRemove(out io.Writer, path, folder string) error {
	if path == "" {
		return errors.New("no config file: set WAVEGO_CONFIG")
	}
	abs, err := filepath.Abs(folder)
	if err != nil {
		return fmt.Errorf("%s: %w", folder, err)
	}
	cfg, err := config.LoadFile(path)
	if err != nil {
		return err
	}
	kept := []string{}
	for _, d := range cfg.Run.Path {
		if d != abs {
			kept = append(kept, d)
		}
	}
	if len(kept) == len(cfg.Run.Path) {
		return fmt.Errorf("%s is not in run.path (%s); `wavego path` lists the folders that are", abs, path)
	}
	if err := config.Set(path, map[string]string{"run.path": config.ListValue(kept)}); err != nil {
		return err
	}
	fmt.Fprintf(out, "removed %s from run.path (%s)\n", abs, path)
	return nil
}

// newPathCmd builds `wavego path`, `wavego path add <folder>` and `wavego path remove <folder>`.
func newPathCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "path",
		Short: "List, add or remove the folders put in front of the PATH of sessions",
		Long: "path lists run.path of the config file: folders put, in order, in front of the PATH of every\n" +
			"session, check and integration wavego starts, so they find tools such as go that are not on the\n" +
			"default PATH. `path add <folder>` adds one at the end, `path remove <folder>` takes one out. Only\n" +
			"that key is rewritten; the rest of the file, comments included, stays as it was.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error { return pathList(cmd.OutOrStdout(), config.Path()) },
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "add <folder>",
		Short: "Put a folder in front of the PATH of sessions",
		Args:  usageArgs(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return pathAdd(cmd.OutOrStdout(), config.Path(), args[0])
		},
	}, &cobra.Command{
		Use:   "remove <folder>",
		Short: "Take a folder out of run.path",
		Args:  usageArgs(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return pathRemove(cmd.OutOrStdout(), config.Path(), args[0])
		},
	})
	return cmd
}
