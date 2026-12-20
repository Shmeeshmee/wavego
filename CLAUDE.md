# wavego

`wavego` runs an implementation plan as parallel headless Claude Code sessions, one per package, each in its own
git worktree, batch after batch. Binary `bin/wavego` (`make build`). How it works: `docs/DESIGN.md`.

- Checks run through `make check` (the fast set: gofmt, vet, short tests) or `make check PKG=./internal/<pkg>/...`;
  `make check-full` adds the end-to-end tests, for integrations and before publishing. They are quiet: one line
  per step when it passes; on failure the failing tests, the last 40 lines and the log path under `.check/`.
  Read the log only when a step fails.
- No new dependency: the standard library and cobra. Facts about the `claude` command are only in
  `docs/CLAUDE_CLI.md` and the samples it names.
- Tests never need Claude, a network, Docker, systemd, a terminal or the real home directory; they set
  `WAVEGO_HOME` to a temporary folder.
- Nothing written into the repository names a person, a machine, a private project, a ticket or a home path.
- Never run a real `wavego run` from inside a session on this repository.
