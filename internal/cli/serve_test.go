package cli

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/Shmeeshmee/wavego/internal/core"
)

func TestServeRefusesNonLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:7878", ":7878", "192.168.1.5:7878"} {
		_, errOut, code := run(t, "serve", "--addr", addr)
		if code != core.ExitUsage || !strings.Contains(errOut, "loopback") {
			t.Fatalf("%s: exit %d, stderr %q", addr, code, errOut)
		}
	}
}

// TestServeTokenIsRandom shows the token serve makes has at least 32 random bytes and differs between starts.
func TestServeTokenIsRandom(t *testing.T) {
	a, err := newToken()
	if err != nil {
		t.Fatal(err)
	}
	b, err := newToken()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := hex.DecodeString(a)
	if err != nil || len(raw) < 32 {
		t.Fatalf("token %q: %d bytes, %v", a, len(raw), err)
	}
	if a == b {
		t.Fatal("two starts made the same token")
	}
}
