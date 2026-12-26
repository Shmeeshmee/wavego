package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/buildinfo"
	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/dockerx"
	"github.com/Shmeeshmee/wavego/internal/hidden"
	"github.com/Shmeeshmee/wavego/internal/mem"
	"github.com/Shmeeshmee/wavego/internal/planstore"
	"github.com/Shmeeshmee/wavego/internal/questions"
	"github.com/Shmeeshmee/wavego/internal/queue"
	"github.com/Shmeeshmee/wavego/internal/store"
	"github.com/Shmeeshmee/wavego/internal/web"
)

func newServeCmd() *cobra.Command {
	var (
		addr           string
		open           bool
		remote, public string
	)
	cmd := &cobra.Command{
		Use:   "serve [--addr 127.0.0.1:7878] [--open] [--remote <host:port> [--public <host[:port]>]]",
		Short: "Serve the web page",
		Long: "serve answers the web page on a loopback address until interrupted: the queue, every run, each\n" +
			"package's report, tools, checks, memory, containers and transcript, the Overview of cost and time over\n" +
			"a range and a filter, and the Settings page, which changes tuning values in the config file (only the\n" +
			"page it served can write). /graphs and /weekly lead to the Overview.\n\n" +
			"--remote adds a second listener with TLS for a phone paired by QR code (Settings, Pair a phone, or\n" +
			"`wavego pair`); every other request on it needs a paired device. --public is the address the phone\n" +
			"opens (a port forward or a dynamic DNS name); default: this machine's first address but loopback.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load()
			if err != nil {
				return core.UsageErr(err)
			}
			printConfigWarnings(cmd, cfg)
			if addr == "" {
				addr = cfg.Serve.Addr
			}
			// Listen first: a refused or busy address fails before anything is opened.
			ln, err := web.Listen(addr)
			if err != nil {
				return core.UsageErr(err)
			}
			defer ln.Close()
			rem, err := startRemote(cfg.Home, remote, public, time.Now())
			if err != nil {
				return err
			}
			if rem != nil {
				defer rem.ln.Close()
			}
			st, err := store.OpenWith(cfg.Home, storeOptions(cfg)) // the page marks runs read
			if err != nil {
				return err
			}
			defer st.Close()
			token, err := newToken()
			if err != nil {
				return err
			}
			repairPlans(cfg.Home, cmd.ErrOrStderr())
			probe := mem.NewProbe()
			opt := web.Options{Store: st, Token: token, ConfigPath: config.Path(),
				RefreshLive: cfg.Serve.RefreshLive, RefreshIdle: cfg.Serve.RefreshIdle, Docker: dockerx.New(),
				Plans: planstore.Open(cfg.Home), Build: buildinfo.Get(), Hidden: hidden.Store{Home: cfg.Home}}
			self, err := os.Executable()
			if err != nil {
				self = "wavego"
			} else if real, err := filepath.EvalSymlinks(self); err == nil {
				opt.BinaryPath = real
			} else {
				opt.BinaryPath = self
			}
			opt.Control = runControl{store: st, runner: core.ExecRunner{}, self: self, inbox: questions.NewEnv(cfg, st, self)}
			if total, err := probe.Total(); err == nil {
				opt.TotalMem = total
			}
			if q, err := queue.Open(cfg.Home, cfg.Memory, probe); err == nil {
				defer q.Close()
				opt.Queue = q
			} else {
				fmt.Fprintf(cmd.ErrOrStderr(), "wavego serve: the queue is not shown: %v\n", err)
			}
			if rem != nil {
				opt.Remote = rem.opt
			}
			h, err := web.New(opt)
			if err != nil {
				return err
			}
			url := "http://" + ln.Addr().String() + "/"
			fmt.Fprintf(cmd.OutOrStdout(), "serving %s (Ctrl-C to stop)\n", url)
			if rem != nil {
				if err := writeRemoteState(cfg.Home, rem.state); err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "wavego serve: `wavego pair` will not find this listener: %v\n", err)
				}
				defer os.Remove(filepath.Join(cfg.Home, remoteStateFile))
				fmt.Fprintf(cmd.OutOrStdout(), "remote on %s for paired phones at https://%s/; certificate SHA-256 %s, valid until %s\n"+
					"pair a phone on the Settings page or with `wavego pair`\n",
					rem.state.Addr, rem.state.Public, rem.state.Fingerprint, rem.state.NotAfter.Local().Format("2006-01-02"))
			}
			if open {
				b := exec.Command("xdg-open", url)
				if err := b.Start(); err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "wavego serve: cannot open a browser (%v); open %s yourself\n", err, url)
				} else {
					go func() { _ = b.Wait() }()
				}
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
			defer stop()
			if rem == nil {
				return web.Serve(ctx, ln, h)
			}
			errc := make(chan error, 2)
			go func() { errc <- web.Serve(ctx, ln, h) }()
			go func() { errc <- web.Serve(ctx, rem.ln, h.RemoteHandler()) }()
			err = <-errc
			stop() // one listener ended: end the other one too
			if err2 := <-errc; err == nil {
				err = err2
			}
			return err
		},
	}
	cmd.Flags().StringVar(&addr, "addr", "", "address to listen on (default: serve.addr of the config, 127.0.0.1:7878)")
	cmd.Flags().BoolVar(&open, "open", false, "open the page in a browser")
	cmd.Flags().StringVar(&remote, "remote", "", "also listen here with TLS for paired phones, for example 0.0.0.0:7443 (default: no remote listener)")
	cmd.Flags().StringVar(&public, "public", "", "the host[:port] a phone opens, for a port forward or a dynamic DNS name (with --remote)")
	return cmd
}

// remoteSetup is the remote listener serve runs beside the loopback one (v2.19 P1).
type remoteSetup struct {
	ln    net.Listener
	opt   *web.Remote
	state remoteState
}

// startRemote listens on addr with TLS for paired phones: it opens the paired devices, works out the public
// address, loads or makes the certificate and listens. Without addr nothing is opened and it returns nil.
func startRemote(home, addr, public string, now time.Time) (*remoteSetup, error) {
	if addr == "" {
		if public != "" {
			return nil, core.UsageErr(errors.New("serve: --public goes with --remote <host:port>"))
		}
		return nil, nil
	}
	p, err := pairing(home)
	if err != nil {
		return nil, err
	}
	pub, err := web.PublicAddr(public, addr)
	if err != nil {
		return nil, core.UsageErr(err)
	}
	dir, err := remoteDir()
	if err != nil {
		return nil, err
	}
	cert, _, err := web.RemoteCert(dir, web.MachineNames(web.PublicHost(pub)), now)
	if err != nil {
		return nil, err
	}
	ln, err := web.ListenRemote(addr, cert.TLS)
	if err != nil {
		return nil, core.UsageErr(err)
	}
	if pub, err = web.PublicAddr(public, ln.Addr().String()); err != nil { // the port bound, when addr asked for any
		ln.Close()
		return nil, core.UsageErr(err)
	}
	opt := &web.Remote{Pairing: p, Public: pub, Fingerprint: cert.Fingerprint, NotAfter: cert.NotAfter}
	if qrEncode != nil {
		opt.QR = func(text string) (string, error) {
			img, err := qrEncode(text)
			if err != nil {
				return "", err
			}
			return img.SVG(qrPixels), nil
		}
	}
	return &remoteSetup{ln: ln, opt: opt, state: remoteState{Addr: ln.Addr().String(), Public: pub, Fingerprint: cert.Fingerprint,
		NotAfter: cert.NotAfter, PID: os.Getpid(), Started: now}}, nil
}

// tokenBytes is how many random bytes the page's write token has.
const tokenBytes = 32

// newToken makes the secret the served page carries and every write must send back: tokenBytes random bytes,
// new at each start, as hex.
func newToken() (string, error) {
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("serve: no random token for the page: %w", err)
	}
	return hex.EncodeToString(b), nil
}

var (
	_ web.Control   = runControl{}
	_ web.Questions = runControl{}
)

// controlWait is how long a page action waits for the wavego command it runs.
const controlWait = 30 * time.Second

// runControl is the run page's web.Control: it runs `wavego stop` and `wavego resume --detach` in the run's
// repository, the commands the chat tools wave_stop and wave_resume run.
type runControl struct {
	store  core.Store
	runner core.Runner
	self   string        // the wavego binary
	inbox  questions.Env // the owner's questions, read and answered as `wavego questions` and `wavego answer` do
}

// state reads the run's folded state.
func (c runControl) state(run string) (core.RunState, error) {
	r, err := c.store.OpenRun(run)
	if err != nil {
		return core.RunState{}, err
	}
	return r.State()
}

// exec runs wavego with args in the run's repository and fails with what it printed.
func (c runControl) exec(st core.RunState, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), controlWait)
	defer cancel()
	out, errOut, exit, err := c.runner.Run(ctx, st.Repo, c.self, args...)
	if err == nil && exit == 0 {
		return nil
	}
	msg := strings.TrimSpace(errOut)
	if msg == "" {
		msg = strings.TrimSpace(out)
	}
	if msg == "" && err != nil {
		msg = err.Error()
	}
	return fmt.Errorf("wavego %s failed (exit %d): %s", args[0], exit, msg)
}

// Stop drains the run, or with now stops its sessions at once; a waiting run is cancelled.
func (c runControl) Stop(run string, now bool) (string, error) {
	st, err := c.state(run)
	if err != nil {
		return "", err
	}
	if st.Status != core.RunRunning && st.Status != core.RunDraining && st.Status != core.RunWaiting {
		return fmt.Sprintf("run %s is %s already; nothing to stop", st.ID, st.Status), nil
	}
	args, what := []string{"stop", st.ID}, "draining: the running sessions finish, no new ones start"
	switch {
	case st.Status == core.RunWaiting:
		what = "cancelled: the run was waiting for " + st.After + " and started nothing"
	case now:
		args, what = append(args, "--now"), "stopping now: every session gets SIGTERM"
	}
	if err := c.exec(st, args...); err != nil {
		return "", err
	}
	return fmt.Sprintf("run %s: %s", st.ID, what), nil
}

// Resume continues a run that ended, in the background.
func (c runControl) Resume(run string) (string, error) {
	st, err := c.state(run)
	if err != nil {
		return "", err
	}
	if st.Status == core.RunRunning || st.Status == core.RunDraining || st.Status == core.RunWaiting {
		return "", fmt.Errorf("run %s is %s; stop it first, or wait for it to end", st.ID, st.Status)
	}
	if err := c.exec(st, "resume", st.ID, "--detach"); err != nil {
		return "", err
	}
	return fmt.Sprintf("run %s: resumed in the background", st.ID), nil
}

// Cancel cancels a run that waits for another; it has started nothing.
func (c runControl) Cancel(run string) (string, error) {
	st, err := c.state(run)
	if err != nil {
		return "", err
	}
	if st.Status != core.RunWaiting {
		return "", fmt.Errorf("run %s is %s; only a waiting run can be cancelled, stop it instead", st.ID, st.Status)
	}
	if err := c.exec(st, "stop", st.ID); err != nil {
		return "", err
	}
	return fmt.Sprintf("run %s: cancelled; it was waiting for %s and started nothing", st.ID, st.After), nil
}

// ListQuestions lists the open questions for the page's Questions view (questions.List).
func (c runControl) ListQuestions(ctx context.Context, all bool) ([]core.Question, error) {
	return questions.List(ctx, c.inbox, all)
}

// AnswerQuestion records the page's answer and continues what waits on it (questions.Answer).
func (c runControl) AnswerQuestion(ctx context.Context, r core.AnswerRequest) (core.AnswerResult, error) {
	return questions.Answer(ctx, c.inbox, r)
}
