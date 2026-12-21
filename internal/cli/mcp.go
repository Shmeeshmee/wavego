package cli

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/forge"
	"github.com/Shmeeshmee/wavego/internal/mcp"
	"github.com/Shmeeshmee/wavego/internal/mem"
	"github.com/Shmeeshmee/wavego/internal/questions"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/store"
)

func newMCPCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Run the MCP server on stdio",
		Long: "mcp speaks MCP on stdin and stdout with ten tools: wave_projects, wave_plan, wave_start,\n" +
			"wave_status, wave_report, wave_stop, wave_resume, wave_queue, wave_land and wave_tickets. Only the repositories in [mcp] allow_repos\n" +
			"of ~/.config/wavego/config.toml, and the git repositories directly inside a folder of\n" +
			"allow_parents, are served (`wavego allow` edits both). The list is read again on every tool call,\n" +
			"so a change needs no restart. Runs start detached, and no tool waits for a run.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return core.UsageErr(err)
			}
			st, err := store.OpenWith(cfg.Home, storeOptions(cfg)) // reading a report may purge, as configured
			if err != nil {
				return err
			}
			defer st.Close()
			self, err := os.Executable()
			if err != nil {
				self = "wavego"
			}
			mcp.IssueForge = func(repo string) (core.IssueForge, error) {
				return forge.NewIssues(repo, core.ExecRunner{}), nil
			}
			mcp.QuestionForge = questions.IssueForge
			d := mcp.Deps{
				AllowRepos:   cfg.MCP.AllowRepos,
				AllowParents: cfg.MCP.AllowParents,
				LoadConfig:   loadMCPConfig,
				TurnTooBig:   loadTurnTooBig,
				MaxSessions:  loadMaxSessions,
				Store:        st,
				OpenQueue:    func() (core.Queue, error) { return queue.Open(cfg.Home, cfg.Memory, mem.NewProbe()) },
				Runner:       core.ExecRunner{},
				Self:         self,
				Version:      cmd.Root().Version,
			}
			d.Plans, d.ResolvePlan = MCPPlans(cfg.Home)
			return mcp.Serve(cmd.Context(), d, os.Stdin, os.Stdout)
		},
	}
	return cmd
}

// loadMCPConfig reads the [mcp] table of the config file again, for every tool call of the MCP server.
func loadMCPConfig() (config.MCP, error) {
	c, err := config.Load()
	return c.MCP, err
}

// loadTurnTooBig reads run.turn_too_big of the config file again, for every plan check of the MCP server; 0
// (the default) when the file cannot be read.
func loadTurnTooBig() int {
	c, err := config.Load()
	if err != nil {
		return 0
	}
	return c.Run.TurnTooBig
}

// loadMaxSessions reads memory.max_sessions of the config file again, for every estimate of wave_plan put; 0
// (the default) when the file cannot be read.
func loadMaxSessions() int {
	c, err := config.Load()
	if err != nil {
		return 0
	}
	return c.Memory.MaxSessions
}
