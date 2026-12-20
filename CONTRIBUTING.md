# Contributing

## Checks

```
make check                               # the fast set: gofmt, go vet, go test -short
make check PKG=./internal/plan/...       # the fast set for one package
make check-full                          # the full set: gofmt, go vet, go test with every end-to-end test
make check-full PKG=./internal/e2e/...   # the full set for one package
```

Use the fast set while you work on a package; run the full set before a merge and after an integration. There
is no separate build step: go vet and go test compile every package. `make build-check` still runs `go build`
for whoever wants it alone.

Under `-short` a test that takes more than a second skips itself and says why, and `internal/e2e` runs only its
smoke tests and `TestNoPersonalStrings`; a new end-to-end test starts with `fullSet(t)`, and a test checks that
each one does. The end-to-end harness builds wavego, fakeclaude and fakegh once per test binary, and every
program a test writes and then runs is written under a temporary name and renamed into place
(`Harness.WriteExecutable`), so no run fails with "text file busy".

The checks are quiet: one line per step when it passes; on failure the last 40 lines and the path of the full
log under `.check/`. Read the log only when a step fails. Every change keeps both sets passing; CI runs the
workflow in `.github/workflows/check.yml`.

A test of the supervisor gives no `TriageExec`, so triage starts no process.

Tests of the page's scripts need `node`. Every one starts it through `internal/nodetest` (`nodetest.Run(t, dir,
args...)`), never with `exec.Command("node", ...)`; a test fails on any other. The helper finds node on PATH,
then under nvm (`$NVM_DIR`, then `~/.nvm`, the highest version), then in `/usr/local/bin` and
`/opt/homebrew/bin`, and runs it with a 256 MB heap, a 30-second timeout and a 1G memory cap in a systemd scope
when one can be made. When node is found nowhere the tests fail with `node not found on PATH or under nvm;
install node or set WAVEGO_SKIP_NODE=1 to skip the script tests`; set `WAVEGO_SKIP_NODE=1` only on a machine
without node, and the script tests then skip with that reason. In a script, compare DOM elements with
`assert.ok(a === b)`, never `assert.strictEqual` or `deepStrictEqual` on an element: a failing one prints the
whole fake DOM, which is circular; a test greps the scripts for it.

Tests need no Claude account, no network, no Docker, no systemd and no terminal. The `claude` command is
replaced by `cmd/fakeclaude` through `WAVE_CLAUDE`, and every test sets `WAVEGO_HOME` to a temporary folder. A
test that could use Docker or systemd skips when they are missing. No test sleeps longer than 200 ms; use the
fake clock.

## Rules

- **No new dependency.** The standard library and `github.com/spf13/cobra` are all wavego uses; a test checks
  that `go.mod` requires nothing else. A change that seems to need a library writes the small part it needs.
- Facts about the `claude` command (flags, output lines) come only from the captured samples described in
  `docs/CLAUDE_CLI.md`. `internal/session` is the only package that builds a `claude` command line or reads its
  output.
- Nothing in the repository names a person, a machine, a private project, a ticket or a home path. In examples
  use `/home/user`, `example-app`, `feat/demo`. A test enforces it.
- The command list in [docs/COMMANDS.md](docs/COMMANDS.md) is the list `wavego --help` shows; a test compares
  them. `README.md` stays at most 12 000 bytes (a test); reference goes into `docs/`.
- Every relative link in a Markdown file points at a file that exists; a test checks it.

## Layout

`cmd/wavego` is the binary, `cmd/fakeclaude` the stand-in for `claude` in tests, `internal/` one package per
part (see [docs/DESIGN.md](docs/DESIGN.md)), `internal/e2e` the end-to-end tests that run the real binary.

`make module MODULE=example.com/you/wavego` renames the Go module: it rewrites the `module` line of `go.mod` and
every import.
