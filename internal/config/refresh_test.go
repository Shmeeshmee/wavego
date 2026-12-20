package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestRefreshDefaultsAndOverride shows the page's refresh periods default to 3s and 15s and that the config
// file overrides them.
func TestRefreshDefaultsAndOverride(t *testing.T) {
	t.Setenv("WAVEGO_HOME", t.TempDir())
	c := Default()
	if c.Serve.RefreshLive != 3*time.Second || c.Serve.RefreshIdle != 15*time.Second {
		t.Fatalf("defaults %+v", c.Serve)
	}
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte("[serve]\nrefresh_live = \"5s\"\nrefresh_idle = \"1m\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Serve.RefreshLive != 5*time.Second || c.Serve.RefreshIdle != time.Minute || c.Serve.Addr != "127.0.0.1:7878" {
		t.Fatalf("loaded %+v", c.Serve)
	}
	if err := Parse(&c, "[serve]\nrefresh_live = \"soon\"\n"); err == nil {
		t.Fatal("a bad refresh_live was accepted")
	}
}
