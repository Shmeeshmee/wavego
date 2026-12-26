package cli

import (
	"context"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/buildinfo"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/dockerx"
	"github.com/Shmeeshmee/wavego/internal/forge"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/mcp"
	"github.com/Shmeeshmee/wavego/internal/mem"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/questions"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/web"
)

func newMCPCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Run the MCP server on stdio",
		Long: "mcp speaks MCP on stdin and stdout. Its tools: " + strings.Join(mcp.Tools, ", ") + ".\n" +
			"Only the repositories in [mcp] allow_repos\n" +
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
			d.Hidden = hidden.Store{Home: cfg.Home}
			d.Page = func(ctx context.Context) (string, func(), error) { return picturePage(ctx, st, self) }
			return mcp.Serve(cmd.Context(), d, os.Stdin, os.Stdout)
		},
	}
	return cmd
}

// pictureStore is the run store of a picture's page: opening a run's page there does not mark the run read.
type pictureStore struct{ *store.Store }

func (pictureStore) MarkRead(string) error { return nil }

// picturePage serves the page for one picture of wave_look on a free loopback port and returns its address and
// its end. Nothing can be done through it: every request that could write is refused, whatever token it brings.
// What the owner removed from the board is shown, so a removed flow still has a picture.
func picturePage(ctx context.Context, st *store.Store, self string) (string, func(), error) {
	cfg, err := config.Load()
	if err != nil {
		return "", nil, err
	}
	token, err := newToken()
	if err != nil {
		return "", nil, err
	}
	probe := mem.NewProbe()
	opt := web.Options{Store: pictureStore{st}, Token: token, ConfigPath: config.Path(), RefreshLive: cfg.Serve.RefreshLive,
		RefreshIdle: cfg.Serve.RefreshIdle, Docker: dockerx.New(), Plans: planstore.Open(cfg.Home), Build: buildinfo.Get(),
		Control: runControl{store: st, runner: core.ExecRunner{}, self: self, inbox: questions.NewEnv(cfg, st, self)}}
	if total, err := probe.Total(); err == nil {
		opt.TotalMem = total
	}
	q, qerr := queue.Open(cfg.Home, cfg.Memory, probe)
	if qerr == nil {
		opt.Queue = q
	}
	closeQueue := func() {
		if qerr == nil {
			q.Close()
		}
	}
	h, err := web.New(opt)
	if err != nil {
		closeQueue()
		return "", nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		closeQueue()
		return "", nil, err
	}
	readOnly := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "this page is for a picture; it changes nothing", http.StatusMethodNotAllowed)
			return
		}
		h.ServeHTTP(w, r)
	})
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = web.Serve(ctx, ln, readOnly)
	}()
	return "http://" + ln.Addr().String() + "/", func() {
		cancel()
		<-done
		closeQueue()
	}, nil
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
