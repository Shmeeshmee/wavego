// Command docker is the docker of the end-to-end tests of containers (internal/e2e/fakedocker).
package main

import (
	"os"

	"github.com/Shmeeshmee/wavego/internal/e2e/fakedocker"
)

func main() { os.Exit(fakedocker.Main(os.Args[1:], os.Stdout, os.Stderr)) }
