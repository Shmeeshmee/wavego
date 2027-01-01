package session

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shmeeshmee/wavego/internal/config"
	"github.com/Shmeeshmee/wavego/internal/core"
	"github.com/Shmeeshmee/wavego/internal/detach"
	"github.com/Shmeeshmee/wavego/internal/mem"
)

// A run started from the chat begins in an environment that names no user session; its supervisor gets a service of
// its own (v2.37 SPEC S2). Its sessions must survive a child's kill at the cap as any other does.

// TestChatStartSurvivesAChildsKill: with the user's bus only where it belongs, and no variable that names it, the
// systemd version is still found, so the scope gets OOMPolicy=continue, and a child's kill leaves the session alive.
func TestChatStartSurvivesAChildsKill(t *testing.T) {
	k := &fakeKills{}
	f := cappedFixture(t, "sh -c 'kill -9 $$'\necho $? > child.txt\ncat "+sample("stream-sample.jsonl"), false, k)
	bin := t.TempDir()
	// Both answer only to a caller that names the user's session, as the real ones do.
	const asks = "#!/bin/sh\n[ -n \"$XDG_RUNTIME_DIR\" ] && [ -n \"$DBUS_SESSION_BUS_ADDRESS\" ] || exit 1\n"
	for name, script := range map[string]string{
		"systemctl":   asks + "echo 259.1\n",
		"systemd-run": asks + "while [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n",
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runtime := t.TempDir()
	if err := os.WriteFile(filepath.Join(runtime, "bus"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_RUNTIME_DIR", "")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	t.Setenv(mem.RuntimeDirEnv, runtime)

	f.l.survives = NewLauncher(f.l.cfg).(*launcher).survives // the real answer, from systemctl
	k.set(func(k *fakeKills) { k.log = capKills(t, "4231") })
	r := f.wait(f.start(core.SessionSpec{MemMax: 8 << 30}))
	if child, _ := os.ReadFile(filepath.Join(f.dir, "child.txt")); string(child) != "137\n" {
		t.Errorf("the child ended with %q, want 137", child)
	}
	if r.Error != "" || r.OOM || r.Exit != 0 || r.CapKills != 1 {
		t.Errorf("result %+v; want a good end and one kill", r)
	}
	var d core.SessionStartedData
	if evs := f.rec.of(core.EvSessionStarted); len(evs) != 1 || evs[0].Decode(&d) != nil || !slices.Contains(d.Argv, "OOMPolicy=continue") {
		t.Errorf("the session's command %q lacks OOMPolicy=continue", d.Argv)
	}
}

// chatHelperEnv names the folder TestChatStartHelper works in; set only in the service of the next test.
const chatHelperEnv = "WAVEGO_TEST_CHAT_SESSION"

// TestChatStartHelper is the supervisor's part of TestRealChatStartSurvives, in its own service: one capped session.
func TestChatStartHelper(t *testing.T) {
	dir := os.Getenv(chatHelperEnv)
	if dir == "" {
		t.Skip("run by TestRealChatStartSurvives")
	}
	var res core.SessionResult
	l := NewLauncher(config.Config{Home: filepath.Join(dir, "home"), Claude: filepath.Join(dir, "claude"), Memory: config.Memory{Cap: true},
		Run: config.Run{Model: "m", Effort: "low"}})
	s, err := l.Start(t.Context(), core.SessionSpec{Kind: core.KindPackage, Prompt: "brief", Dir: dir, SessionID: sampleSID, MemMax: 64 << 20,
		RequireCap: true, Scope: "wavego-test-chat.scope", StreamPath: filepath.Join(dir, "run", "stream.jsonl"),
		StderrPath: filepath.Join(dir, "run", "stderr.log")}, func(core.Event) {})
	if err != nil {
		res.Error = "start: " + err.Error()
	} else {
		res = s.Wait()
	}
	b, _ := json.Marshal(res)
	if err := os.WriteFile(filepath.Join(dir, ".result"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, ".result"), filepath.Join(dir, "result.json")); err != nil {
		t.Fatal(err)
	}
}

// TestRealChatStartSurvives: the same on a real systemd: a service started with a bare environment, a session in a
// scope of 64M made from it, and a child that grows past the cap.
func TestRealChatStartSurvives(t *testing.T) {
	needsRealScopes(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := "#!/bin/sh\ndd if=/dev/zero of=/dev/null bs=512M count=1\necho $? > child.txt\ncat " + sample("stream-sample.jsonl") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	unit := fmt.Sprintf("wavego-test-chat-%d", os.Getpid())
	log := filepath.Join(dir, "service.log")
	t.Cleanup(func() {
		cmd := exec.Command("systemctl", "--user", "stop", unit+".service") // gone already, unless the test failed
		cmd.Env = mem.SessionEnv(os.Environ())
		_ = cmd.Run()
	})
	how, warning, err := detach.Start(detach.Options{Unit: unit, Argv: []string{exe, "-test.run=^TestChatStartHelper$"}, Dir: dir, LogPath: log,
		Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, chatHelperEnv + "=" + dir}})
	if err != nil || how != detach.HowUnit {
		t.Fatalf("Start = %q %q %v, want a service of its own", how, warning, err)
	}
	var b []byte
	for end := time.Now().Add(30 * time.Second); len(b) == 0 && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		b, _ = os.ReadFile(filepath.Join(dir, "result.json"))
	}
	var r core.SessionResult
	if err := json.Unmarshal(b, &r); err != nil {
		out, _ := os.ReadFile(log)
		t.Fatalf("no result of the service (%v):\n%s", err, out)
	}
	if child, _ := os.ReadFile(filepath.Join(dir, "child.txt")); strings.TrimSpace(string(child)) != "137" {
		t.Errorf("the child ended with %q, want 137", child)
	}
	if r.Error != "" || r.OOM || r.CapKills != 1 {
		t.Errorf("result %+v; want a good end and one kill", r)
	}
}
