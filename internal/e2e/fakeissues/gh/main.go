// Command gh is the gh of the ticket end-to-end tests: GitHub issues from internal/e2e/fakeissues, and
// cmd/fakegh for everything else.
package main

import (
	"os"

	"github.com/Shmeeshmee/wavego/internal/e2e/fakeissues"
)

func main() { os.Exit(fakeissues.Main(os.Args[1:], os.Stdout, os.Stderr)) }
