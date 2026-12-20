// Command wavego runs an implementation plan as parallel headless Claude Code sessions.
package main

import (
	"os"

	"github.com/Shmeeshmee/wavego/internal/cli"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "0.0.0-dev"

func main() {
	os.Exit(cli.Main(version, os.Args[1:], os.Stdout, os.Stderr))
}
