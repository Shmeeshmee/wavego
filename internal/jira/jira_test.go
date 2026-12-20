package jira

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const secret = "ATATT-test-token-value"

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func writeToken(t *testing.T, mode os.FileMode, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "jira-token")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestTokenVariableFirst: WAVEGO_JIRA_TOKEN wins over the file, even a loose one.
func TestTokenVariableFirst(t *testing.T) {
	file := writeToken(t, 0o644, "from-file")
	got, err := Token(envOf(map[string]string{TokenEnv: " " + secret + "\n"}), file)
	if err != nil || got != secret {
		t.Errorf("%q %v", got, err)
	}
}

// TestTokenFile: without the variable, the file's content, trimmed.
func TestTokenFile(t *testing.T) {
	file := writeToken(t, 0o600, secret+"\n")
	got, err := Token(envOf(nil), file)
	if err != nil || got != secret {
		t.Errorf("%q %v", got, err)
	}
	t.Setenv(TokenEnv, "")
	if got, err := Token(nil, file); err != nil || got != secret {
		t.Errorf("nil env: %q %v", got, err)
	}
}

// TestTokenRefused: a loose mode, a missing, empty or absent file are errors that say what to do, and none
// holds the token.
func TestTokenRefused(t *testing.T) {
	loose := writeToken(t, 0o644, secret)
	group := writeToken(t, 0o640, secret)
	empty := writeToken(t, 0o600, " \n")
	missing := filepath.Join(t.TempDir(), "jira-token")
	for _, tc := range []struct{ file, want string }{
		{loose, "mode 0644); run chmod 600 " + loose},
		{group, "mode 0640); run chmod 600 " + group},
		{empty, "is empty; run wavego tickets jira login"},
		{missing, "does not exist; run wavego tickets jira login"},
		{"", "set WAVEGO_JIRA_TOKEN"},
		{filepath.Dir(missing), "not a regular file"},
	} {
		got, err := Token(envOf(nil), tc.file)
		if err == nil || got != "" || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %q %v, want %q", tc.file, got, err, tc.want)
			continue
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("%s: the error holds the token", tc.file)
		}
	}
}

// TestStubs: New and Check say they are not built yet.
func TestStubs(t *testing.T) {
	if f, err := New(Config{Token: secret}, nil); f != nil || err == nil || err.Error() != "jira: not built yet" {
		t.Errorf("New: %v %v", f, err)
	}
	if _, err := Check(context.Background(), Config{Token: secret}); err == nil || err.Error() != "jira: not built yet" {
		t.Errorf("Check: %v", err)
	}
}
