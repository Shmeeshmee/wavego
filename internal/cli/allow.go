package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/mcp"
)

// allowRequest is what the allow command parsed.
type allowRequest struct {
	Path                 string // "": the current repository
	Parent, Remove, List bool
}

// runAllow edits or lists the MCP allow list. Tests replace it to see what allow parsed.
var runAllow = func(cmd *cobra.Command, r allowRequest) error {
	return allow(cmd.OutOrStdout(), config.Path(), r, currentRepo)
}

// allow is the body of the allow command on the config file at path; here returns the repository of the
// working directory ("" outside one).
func allow(out io.Writer, path string, r allowRequest, here func() string) error {
	if path == "" {
		return errors.New("no config file: set WAVEGO_CONFIG")
	}
	if r.List && (r.Path != "" || r.Parent || r.Remove) {
		return core.UsageErr(errors.New("--list takes no path, --parent or --remove"))
	}
	cfg, err := config.LoadFile(path)
	if err != nil {
		return err
	}
	repos, parents := cfg.MCP.AllowRepos, cfg.MCP.AllowParents
	if r.List {
		listAllow(out, path, repos, parents)
		return nil
	}

	target := r.Path
	if target == "" {
		if r.Parent {
			return core.UsageErr(errors.New("--parent needs the folder to allow"))
		}
		if target = here(); target == "" {
			return core.UsageErr(errors.New("not inside a git repository: give the path of the repository to allow"))
		}
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return fmt.Errorf("%s: %w", target, err)
	}
	abs = filepath.Clean(abs)

	if r.Remove {
		var removed []string
		if r.Parent {
			parents, removed = allowWithout(parents, abs)
			if len(removed) == 0 {
				return fmt.Errorf("%s is not in mcp.allow_parents; `wavego allow --list` shows the list", abs)
			}
		} else {
			var fromRepos, fromParents []string
			repos, fromRepos = allowWithout(repos, abs)
			parents, fromParents = allowWithout(parents, abs)
			removed = append(fromRepos, fromParents...)
			if len(removed) == 0 {
				return fmt.Errorf("%s is not on the allow list; `wavego allow --list` shows it", abs)
			}
		}
		if err := config.SetMCP(path, repos, parents); err != nil {
			return err
		}
		fmt.Fprintf(out, "removed %s from the allow list of the MCP server (%s)\n", abs, path)
		return nil
	}

	if r.Parent {
		if fi, err := os.Stat(abs); err != nil || !fi.IsDir() {
			return fmt.Errorf("%s is not a folder", abs)
		}
		if allowHas(parents, abs) {
			fmt.Fprintf(out, "%s is already an allowed parent folder (%s)\n", abs, path)
			return nil
		}
		parents = append(append([]string{}, parents...), abs)
		if err := config.SetMCP(path, repos, parents); err != nil {
			return err
		}
		fmt.Fprintf(out, "allowed every git repository directly inside %s for the MCP server "+
			"(mcp.allow_parents in %s); %d found now; no restart needed\n", abs, path, len(mcp.ReposUnder(abs)))
		return nil
	}

	if _, err := os.Lstat(filepath.Join(abs, ".git")); err != nil {
		return fmt.Errorf("%s is not a git repository; give a repository, or --parent for a folder of them", abs)
	}
	if allowHas(repos, abs) {
		fmt.Fprintf(out, "%s is already allowed (%s)\n", abs, path)
		return nil
	}
	repos = append(append([]string{}, repos...), abs)
	if err := config.SetMCP(path, repos, parents); err != nil {
		return err
	}
	fmt.Fprintf(out, "allowed %s for the MCP server (mcp.allow_repos in %s); no restart needed\n", abs, path)
	return nil
}

// listAllow prints the allow list: the repositories, then each parent with the repositories it covers now.
func listAllow(out io.Writer, path string, repos, parents []string) {
	if len(repos) == 0 && len(parents) == 0 {
		fmt.Fprintf(out, "nothing is allowed for the MCP server (%s); `wavego allow` in a repository adds it\n", path)
		return
	}
	fmt.Fprintf(out, "allow list of the MCP server (%s)\n", path)
	fmt.Fprintln(out, "repositories:")
	if len(repos) == 0 {
		fmt.Fprintln(out, "  (none)")
	}
	for _, r := range repos {
		fmt.Fprintf(out, "  %s\n", r)
	}
	fmt.Fprintln(out, "parent folders:")
	if len(parents) == 0 {
		fmt.Fprintln(out, "  (none)")
	}
	for _, p := range parents {
		fmt.Fprintf(out, "  %s\n", p)
		under := mcp.ReposUnder(p)
		if len(under) == 0 {
			fmt.Fprintln(out, "    (no repository inside)")
		}
		for _, r := range under {
			fmt.Fprintf(out, "    %s\n", r)
		}
	}
}

// allowHas reports whether list holds p, compared as the MCP server compares paths.
func allowHas(list []string, p string) bool {
	n := mcp.Norm(p)
	for _, x := range list {
		if mcp.Norm(x) == n {
			return true
		}
	}
	return false
}

// allowWithout returns list without the entries equal to p (compared as the MCP server compares paths), and the
// entries it took out.
func allowWithout(list []string, p string) (kept, removed []string) {
	n := mcp.Norm(p)
	kept = []string{}
	for _, x := range list {
		if mcp.Norm(x) == n || strings.TrimSpace(x) == p {
			removed = append(removed, x)
			continue
		}
		kept = append(kept, x)
	}
	return kept, removed
}

// newAllowCmd builds `wavego allow [<path>] [--parent] [--remove] [--list]`.
func newAllowCmd() *cobra.Command {
	var r allowRequest
	cmd := &cobra.Command{
		Use:   "allow [<path>]",
		Short: "Allow a repository, or every repository in a folder, for the MCP server",
		Long: "allow adds a repository (default: the current one) to [mcp] allow_repos of the config file.\n" +
			"--parent adds a folder to allow_parents instead: every git repository directly inside it is\n" +
			"allowed. --remove takes the path out of either list; --list prints both, each parent with the\n" +
			"repositories it covers now. Only the [mcp] table is rewritten; the rest of the file stays as it\n" +
			"was. The MCP server reads the list on every call, so a change needs no restart.",
		Args: usageArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				r.Path = args[0]
			}
			return runAllow(cmd, r)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&r.Parent, "parent", false, "allow every repository directly inside the folder")
	f.BoolVar(&r.Remove, "remove", false, "remove the path from the allow list")
	f.BoolVar(&r.List, "list", false, "print the allow list")
	return cmd
}
