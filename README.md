# wavego

`wavego` runs an implementation plan as parallel headless Claude Code sessions: one session per package, each in
its own git worktree and branch, batch after batch, with an integration session between batches that merges the
batch into a feature branch. You write the plan (Markdown files and one `RUN.tsv`, kept in wavego's plan store or
in a folder of the repository); wavego writes each
session's brief, starts and watches the sessions, queues them by memory, records every tool call, and writes a
report you can read in the terminal, on a local web page, or from a chat through its MCP server.

> **Warning: wavego runs unattended sessions with automatic permissions.** Each session is started with
> `--permission-mode auto --permission-prompts none`: the Claude Code CLI decides by itself which tool calls are
> safe, and anything that would ask a person is refused instead. Nobody watches a session while it runs. A
> session can read any file your user can read, run commands, start containers and use the network, inside and
> outside its worktree. Run wavego only on repositories and machines where you accept that, never with
> credentials in the environment that a session must not use, and read the diff before anything is merged.
> wavego itself never merges a pull request and never pushes to the base branch. See [SECURITY.md](SECURITY.md).

## Requirements

- Linux.
- git, and the Claude Code CLI (`claude`), logged in.
- Go 1.27 or newer, only to build from source.
- Optional: systemd user scopes with the memory controller (a hard memory cap per session), Docker (the compose
  projects of worktrees are stopped and removed), `gh` (pull requests).

## Install

Three ways; [docs/SETUP.md](docs/SETUP.md) has each in full.

```
curl -fsSL https://raw.githubusercontent.com/Shmeeshmee/wavego/main/install.sh | sh   # a release binary
go install github.com/Shmeeshmee/wavego/cmd/wavego@latest                            # with Go
make build && make install                                                           # from source: bin/wavego, then ~/.local/bin
```

From source, `make check` is the fast set (gofmt, vet, short tests) and `make check-full` adds the end-to-end
tests, for integrations and before publishing. After merging a plan into main, tag it (`git tag v2.6`), then
`make install`: the version `wavego version` and the page's header show comes from that tag (a commit later it
reads `v2.6+1`).

`wavego doctor` prints one line per item (`ok`, `warning` or `failed`, and what to do) for the build, the config,
git, the `claude` command and the flags wavego passes to it, `gh`, Docker, systemd memory caps, memory against
the configured reserve, notifications, the page's address, the limits of `wavego check`, the store and, for the
current repository, the preconditions of a run and each plan it finds. It exits 1 only when an item failed.

## Quick start

```
wavego setup                          # registers the MCP server with Claude Code and Claude Desktop, installs the skill
```

**From a chat.** Open Claude Code or Claude Desktop in a repository wavego may use (`wavego setup --allow <path>`
or `wavego allow`), and ask for an implementation plan for what you want built. The chat stores the plan with
`wave_plan`, starts it with `wave_start` and follows it with `wave_status` and `wave_report`; nothing is written
into the repository. See [docs/MCP.md](docs/MCP.md).

**From the terminal.**

```
cd /home/user/src/example-app
git switch -c feat/demo
wavego init docs/demo                 # RUN.tsv, IMPLEMENTATION_PLAN.md, INTEGRATE.md, README.md
$EDITOR docs/demo/*                   # describe your packages; every line of the files says what to change
git add docs/demo && git commit -m "demo: plan"
wavego run docs/demo --all --dry-run  # batches, models, memory, briefs: nothing is changed
wavego run docs/demo --all            # or --detach, then wavego status / wavego serve
wavego report                         # the run report
```

A plan that was only written into the repository, by you or by a chat, needs no terminal steps before it:
from the base branch, `wavego run docs/demo --all --prepare` makes the branch `feat/demo` from the current
commit, commits the plan folder alone as `demo(plan): <title>` and starts the run. It refuses when anything
outside the plan folder is uncommitted, during a merge or rebase, and while an unfinished run of the repository
exists; it never merges, pushes, stashes or discards anything. A plan can also live outside the repository, in
wavego's plan store: `wavego plan put <folder>`, then `wavego run <name> --all`
([docs/PLAN_FORMAT.md](docs/PLAN_FORMAT.md#plans-kept-outside-the-repository)). `wavego init` writes a small
working plan of two packages in one batch.

## How a run works

- A run starts from any folder of the repository, on any branch, with any uncommitted files: it never switches
  or changes your checkout. It works in its own checkout, `../<repo>-<prefix>-run`, on the feature branch
  (`feat/<prefix>`, made from the plan's base branch).
- Each package runs as one headless Claude Code session in a worktree beside the checkout
  (`../<repo>-<prefix>-<pkg>`, branch `wt/<prefix>/<pkg>`), from a brief wavego writes.
- Sessions of a batch run at the same time, queued by memory and capped by `--max`; a stalled session is stopped
  and a rate limit pauses the run.
- When every package of a batch reports `STATUS: done`, one integration session merges them into the feature
  branch in the run checkout, and the next batch starts from there.
- The built-in integration prompt is used unless the plan brings its own `INTEGRATE.md`.
- Every tool call, check and cost is recorded; `wavego report`, `wavego watch`, `wavego serve` and the MCP tools
  read it. A failed or stopped run is continued with `wavego resume`.
- A session that meets a decision only you can take ends with a question and waits; `wavego questions`, the page or
  a chat shows it, and your answer resumes that session ([docs/COMMANDS.md](docs/COMMANDS.md#questions)).
- With a remote, the feature branch is pushed and pull requests are opened (`--pr`); `wavego land` merges what a
  reviewer answered.
- Ctrl-C once: no new session starts and running ones finish. Twice: every session stops and the worktrees stay
  for `wavego resume`. `wavego stop` does the same for a run started with `--detach`.

How it works, and why, is in [docs/DESIGN.md](docs/DESIGN.md).

## What it does not do

- A run does not merge pull requests or push to the base branch. With a remote it pushes the feature branch and
  opens pull requests (`--pr`); without one it does neither. Only `wavego land` merges, and only what a
  reviewer answered (a ticket's merge label is your answer for that one pull request, after the guard); it does not review code or choose what to merge, and it works with GitHub only.
- It does not run on macOS or Windows, and it has no interactive terminal UI: `wavego watch` only shows.
- It does not decide what to build: the plan does. It does not check that packages of one batch really touch
  different files; a conflict shows up at integration.
- It does not sandbox sessions beyond what the Claude Code CLI's permission mode does (see the warning above).
- It keeps nothing outside the store, the worktrees, the branches it names and `.git/wavego/` of a repository.

## The docs

- [docs/SETUP.md](docs/SETUP.md): the three ways to install, what `wavego setup` does, each step by hand, and how to undo it.
- [docs/COMMANDS.md](docs/COMMANDS.md): every command and its flags, stalled sessions, checkpoints, memory, triage, notifications.
- [docs/LANDING.md](docs/LANDING.md): landing pull requests.
- [docs/PLAN_FORMAT.md](docs/PLAN_FORMAT.md): the plan's files, stored or in the repository, and RUN.tsv.
- [docs/tickets.md](docs/tickets.md): GitHub issues as tickets, their states and the comments wavego writes.
- [docs/PAGE.md](docs/PAGE.md): the web page.
- [docs/SETTINGS.md](docs/SETTINGS.md): where things live, every setting, cost and rate limits.
- [docs/MCP.md](docs/MCP.md): the MCP server, its tools and the skill.
- [docs/DESIGN.md](docs/DESIGN.md): how a run works and why.
- [CONTRIBUTING.md](CONTRIBUTING.md), [SECURITY.md](SECURITY.md), [LICENSE](LICENSE).
