package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/pair"
	"github.com/Shmeeshmee/wavego/internal/qr"
	"github.com/Shmeeshmee/wavego/internal/web"
)

// The paired devices (internal/pair) and the QR code encoder (internal/qr) come in through these two, so the
// commands and their tests depend only on the signatures.
var (
	// openPairing opens the paired devices kept at path (a pair.Store); nil: this build has none.
	openPairing func(path string) web.Pairing
	// qrEncode draws text as a QR code (qr.Encode); nil: the address is shown as text only.
	qrEncode func(text string) (qrImage, error)
)

func init() {
	qrEncode = func(text string) (qrImage, error) {
		c, err := qr.Encode(text)
		if err != nil {
			return nil, err
		}
		return c, nil
	}
	openPairing = func(path string) web.Pairing {
		return pairAdapter{&pair.Store{Path: path, Now: time.Now}}
	}
}

// pairAdapter is a pair.Store seen as a web.Pairing: it turns pair.Device into web.Device.
type pairAdapter struct{ *pair.Store }

func webDevice(d pair.Device) web.Device {
	return web.Device{Name: d.Name, Paired: d.Paired, LastSeen: d.LastSeen}
}

func (a pairAdapter) Check(token, from string) (web.Device, bool) {
	d, ok := a.Store.Check(token, from)
	return webDevice(d), ok
}

func (a pairAdapter) Devices() ([]web.Device, error) {
	ds, err := a.Store.Devices()
	out := make([]web.Device, 0, len(ds))
	for _, d := range ds {
		out = append(out, webDevice(d))
	}
	return out, err
}

// qrImage is a QR code drawn for the terminal and for the page (*qr.Code).
type qrImage interface {
	Terminal() string
	SVG(px int) string
}

// qrPixels is the size of the QR code on the Settings page.
const qrPixels = 240

// devicesFile is where the paired devices are kept, in WAVEGO_HOME.
const devicesFile = "devices.json"

// pairing opens the paired devices of home.
func pairing(home string) (web.Pairing, error) {
	if openPairing == nil {
		return nil, errors.New("this wavego is built without paired devices; pairing a phone is not available")
	}
	return openPairing(filepath.Join(home, devicesFile)), nil
}

// remoteDir is where the remote listener's certificate is kept: remote/ beside the config file.
func remoteDir() (string, error) {
	p := config.Path()
	if p == "" {
		return "", errors.New("serve: no folder for the remote listener's certificate: set WAVEGO_CONFIG or a home folder")
	}
	return filepath.Join(filepath.Dir(p), "remote"), nil
}

// remoteState is what a running `wavego serve --remote` writes into WAVEGO_HOME for `wavego pair` and
// `wavego doctor`; it is removed when serve stops.
type remoteState struct {
	Addr        string    `json:"addr"`   // the remote listener's bound address
	Public      string    `json:"public"` // host:port a phone opens
	Fingerprint string    `json:"fingerprint"`
	NotAfter    time.Time `json:"not_after"`
	PID         int       `json:"pid"`
	Started     time.Time `json:"started"`
}

const remoteStateFile = "remote.json"

func writeRemoteState(home string, st remoteState) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(home, remoteStateFile), append(b, '\n'), 0o600)
}

// readRemoteState reads the state of the running `serve --remote`; ok is false when none runs.
func readRemoteState(home string) (st remoteState, ok bool) {
	b, err := os.ReadFile(filepath.Join(home, remoteStateFile))
	if err != nil || json.Unmarshal(b, &st) != nil || st.PID <= 0 || st.Public == "" {
		return remoteState{}, false
	}
	return st, processAlive(st.PID)
}

// processAlive reports whether process pid runs.
var processAlive = func(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func newPairCmd() *cobra.Command {
	var (
		list   bool
		remove string
	)
	cmd := &cobra.Command{
		Use:   "pair [--list | --remove <name>]",
		Short: "Pair a phone with the page's remote listener",
		Long: "pair makes a pairing code for a phone while `wavego serve --remote` runs: a QR code of\n" +
			"https://<public>/pair#<code>, the same address as text and the certificate's fingerprint to compare.\n" +
			"The code works once, for 10 minutes. --list shows the paired devices; --remove ends one at once.",
		Args: usageArgs(0, 0),
		RunE: func(cmd *cobra.Command, args []string) error {
			if list && remove != "" {
				return core.UsageErr(errors.New("pair: give --list or --remove, not both"))
			}
			cfg, err := config.Load()
			if err != nil {
				return core.UsageErr(err)
			}
			p, err := pairing(cfg.Home)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			switch {
			case list:
				return printDevices(out, p)
			case remove != "":
				if err := p.Remove(remove); err != nil {
					return core.UsageErr(fmt.Errorf("pair: %w", err))
				}
				fmt.Fprintf(out, "removed %s: it is signed out at once\n", remove)
				return nil
			}
			st, ok := readRemoteState(cfg.Home)
			if !ok {
				return core.UsageErr(errors.New("pair needs a running `wavego serve --remote <host:port>` (for example 0.0.0.0:7443); start it first"))
			}
			code, expires, err := p.NewCode()
			if err != nil {
				return err
			}
			url := "https://" + st.Public + "/pair#" + code
			if qrEncode != nil {
				if img, err := qrEncode(url); err == nil {
					fmt.Fprint(out, img.Terminal())
				} else {
					fmt.Fprintf(cmd.ErrOrStderr(), "wavego pair: no QR code (%v); open the address on the phone\n", err)
				}
			}
			fmt.Fprintf(out, "Open on the phone: %s\n", url)
			fmt.Fprintf(out, "Certificate SHA-256: %s\n", st.Fingerprint)
			fmt.Fprintf(out, "The code works once, until %s.\n", expires.Local().Format("15:04"))
			return nil
		},
	}
	cmd.Flags().BoolVar(&list, "list", false, "list the paired devices")
	cmd.Flags().StringVar(&remove, "remove", "", "remove the paired device of this name")
	return cmd
}

// printDevices writes the paired devices, one per line: name, paired, last seen.
func printDevices(w io.Writer, p web.Pairing) error {
	ds, err := p.Devices()
	if err != nil {
		return err
	}
	if len(ds) == 0 {
		fmt.Fprintln(w, "no phone is paired")
		return nil
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i].Paired.Before(ds[j].Paired) })
	fmt.Fprintf(w, "%-24s  %-16s  %s\n", "NAME", "PAIRED", "LAST SEEN")
	for _, d := range ds {
		seen := "never"
		if !d.LastSeen.IsZero() {
			seen = d.LastSeen.Local().Format("2006-01-02 15:04")
		}
		fmt.Fprintf(w, "%-24s  %-16s  %s\n", d.Name, d.Paired.Local().Format("2006-01-02 15:04"), seen)
	}
	return nil
}
