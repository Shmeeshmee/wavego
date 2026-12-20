package cli

import (
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/setup"
)

// runSetup runs the setup steps with the parsed options. Tests replace it to see what setup parsed.
var runSetup = func(cmd *cobra.Command, o setup.Options) error {
	if _, err := setup.Run(cmd.Context(), setupEnv(o), cmd.OutOrStdout()); err != nil {
		return &core.ExitError{Code: core.ExitStopped}
	}
	return nil
}

// setupEnv fills the options that come from the machine: the binary, the home and config folders, wavego's
// home and config file, and the working directory.
func setupEnv(o setup.Options) setup.Options {
	if exe, err := os.Executable(); err == nil {
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			exe = r
		}
		if abs, err := filepath.Abs(exe); err == nil {
			o.Exe = abs
		}
	}
	o.Home, _ = os.UserHomeDir()
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		o.ConfigHome = x
	} else if o.Home != "" {
		o.ConfigHome = filepath.Join(o.Home, ".config")
	}
	o.WavegoHome, _ = config.Home()
	o.Cwd, _ = os.Getwd()
	o.ConfigPath = config.Path()
	return o
}

// newSetupCmd builds `wavego setup [--allow <path>] [--parent] [--no-code] [--no-desktop] [--no-skill]
// [--desktop-config <file>] [--skill-zip <file>] [--dry-run]`.
func newSetupCmd() *cobra.Command {
	var o setup.Options
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Make this machine ready to drive wavego from a chat",
		Long: "setup checks git, claude and gh, allows a repository for the MCP server, registers wavego\n" +
			"with Claude Code and Claude Desktop, and installs the skill. It prints one line per step\n" +
			"(ok, changed, skipped or failed) and never asks a question; a changed file is backed up first.\n" +
			"--dry-run prints what each step would do and changes nothing. Exits 1 only when a step failed.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSetup(cmd, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Allow, "allow", "", "the repository to allow for the MCP server (default: the current one)")
	f.BoolVar(&o.Parent, "parent", false, "--allow names a folder of repositories")
	f.BoolVar(&o.NoCode, "no-code", false, "do not register wavego with Claude Code")
	f.BoolVar(&o.NoDesktop, "no-desktop", false, "do not register wavego with Claude Desktop")
	f.BoolVar(&o.NoSkill, "no-skill", false, "do not install the skill or write its zip")
	f.StringVar(&o.DesktopConfig, "desktop-config", "", "the Claude Desktop config file (default: $XDG_CONFIG_HOME/Claude/claude_desktop_config.json)")
	f.StringVar(&o.SkillZip, "skill-zip", "", "where to write the skill's zip (default: $WAVEGO_HOME/wavego-skill.zip)")
	f.BoolVar(&o.DryRun, "dry-run", false, "print what each step would do and change nothing")
	return cmd
}
