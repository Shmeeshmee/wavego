package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Shmeeshmee/wavego/internal/deploy"
	bg "github.com/Shmeeshmee/wavego/internal/detach"
)

// TestDeployCommand: wavego deploy takes --commit and --detach, no argument, and hands them to the deploy.
func TestDeployCommand(t *testing.T) {
	cmd, _, err := NewRoot("test").Find([]string{"deploy"})
	if err != nil || cmd.Name() != "deploy" {
		t.Fatalf("%v %v", cmd, err)
	}
	if !cmd.Hidden || cmd.Flags().Lookup("commit") == nil || cmd.Flags().Lookup("detach") == nil {
		t.Errorf("hidden %v, flags %v", cmd.Hidden, cmd.Flags())
	}
	var got []deploy.Options
	old := startDeploy
	startDeploy = func(_ *cobra.Command, o deploy.Options) error { got = append(got, o); return nil }
	t.Cleanup(func() { startDeploy = old })
	if _, errOut, code := run(t, "deploy", "--commit", " abc ", "--detach"); code != 0 {
		t.Fatalf("code %d: %q", code, errOut)
	}
	if _, errOut, code := run(t, "deploy"); code != 0 {
		t.Fatalf("code %d: %q", code, errOut)
	}
	if want := []deploy.Options{{Commit: "abc", Detach: true}, {}}; !reflect.DeepEqual(got, want) {
		t.Errorf("options %+v, want %+v", got, want)
	}
	if _, errOut, code := run(t, "deploy", "extra"); code == 0 || errOut == "" {
		t.Errorf("an argument: code %d %q", code, errOut)
	}
	if a := deployArgs(deploy.Options{Commit: "abc", Detach: true}); !reflect.DeepEqual(a, []string{"deploy", "--commit", "abc"}) {
		t.Errorf("args %v", a)
	}
	if a := deployArgs(deploy.Options{}); !reflect.DeepEqual(a, []string{"deploy"}) {
		t.Errorf("args %v", a)
	}
	if deployActions(nil) != nil {
		t.Error("a forge without the Actions calls gave some")
	}
}

// TestDeployDetach: a detached deploy prints its run once the background process names it; a commit left to
// the deploy that runs prints the background's line.
func TestDeployDetach(t *testing.T) {
	for _, c := range []struct{ log, want string }{
		{"10:00:00 deploy deploy-20261220-100000: abc1234 of main to staging\n", "deploy deploy-20261220-100000 started in the background (unit "},
		{"10:00:00 deploy: a deploy of /src/app runs (deploy-1); abc1234 waits for it\n", "abc1234 waits for it"},
	} {
		t.Setenv("WAVEGO_HOME", t.TempDir())
		t.Setenv("WAVEGO_CONFIG", filepath.Join(t.TempDir(), "none.toml"))
		var got []bg.Options
		old, oldActive := startDetached, landUnitActive
		startDetached = func(o bg.Options) (string, string, error) {
			got = append(got, o)
			_ = os.WriteFile(o.LogPath, []byte(c.log), 0o644)
			return bg.HowUnit, "", nil
		}
		landUnitActive = func(string) bool { return false }
		cmd, out := landCmd()
		err := detachDeploy(cmd, deploy.Options{Commit: "abc1234", Detach: true})
		startDetached, landUnitActive = old, oldActive
		if err != nil || !strings.Contains(out.String(), c.want) {
			t.Errorf("%v %q lacks %q", err, out.String(), c.want)
		}
		o := got[0]
		if !strings.HasPrefix(o.Unit, "wavego-deploy-") || strings.Contains(o.Unit, ".") || !contains(o.Env, deployChildEnv+"=1") ||
			!reflect.DeepEqual(o.Argv[1:], []string{"deploy", "--commit", "abc1234"}) {
			t.Errorf("options %+v", o)
		}
	}
}
