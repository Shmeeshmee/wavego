# wavego

**Talk to Claude, and a whole team of Claude Code sessions builds it.** You describe what you want, in voice
mode if you like. The chat turns it into a plan of small packages, and wavego runs those packages side by side
as headless Claude Code sessions, each in its own git worktree with a fresh, small context. It restarts what
stalls, waits out rate limits, opens pull requests with real descriptions, fixes the review comments and
lands them. You never open a terminal.

![The Overview: cost, tokens, time and outcomes across every run](docs/images/overview.jpg)

> **Warning: wavego runs unattended sessions with automatic permissions.** Each session is started with
> `--permission-mode auto --permission-prompts none`: the Claude Code CLI decides by itself which tool calls are
> safe, and anything that would ask a person is refused instead. Nobody watches a session while it runs. A
> session can read any file your user can read, run commands, start containers and use the network, inside and
> outside its worktree. Run wavego only on repositories and machines where you accept that, never with
> credentials in the environment that a session must not use, and read the diff before anything is merged.
> See [SECURITY.md](SECURITY.md).

## How it is meant to be used

This is the whole workflow, start to finish, from a Claude chat (voice mode on the phone works well):

1. **Say what you want.** "Add Jira tickets next to GitHub issues." The chat reads the code, asks you the open
   questions out loud, and writes a plan: packages that touch different files, so as many as possible run at
   the same time, each with the model it needs (Opus for the hard parts, Sonnet for docs).
2. **Say "go".** The chat stores the plan in wavego and starts it. Nothing is written into your repository and
   your checkout is never touched: the run works in a checkout of its own.
3. **Walk away.** wavego runs the packages batch after batch, queued by memory. Each session starts clean with
   only the brief for its package. Stalled sessions are stopped and retried, rate limits pause the queue and
   resume it, and an integration session merges each batch.
4. **Answer when asked.** A session that meets a decision only you can take stops and asks. You get a
   notification and answer from the chat or the page, and that same session carries on.
5. **"I reviewed it."** The run opens a pull request with a description of what was built, and requests a
   GitHub Copilot review. Tell the chat you reviewed it: wavego waits for Copilot, fixes every comment and
   failing check in one session, and merges. Or start several plans as a **flow**: they land one after another
   on their own, side by side where they do not touch the same files.

## Why not just run Claude Code?

One Claude Code session on a big change slowly fills its context, rereads the same files, runs the whole test
suite into its own window, and stops for you every time something goes wrong. wavego is built around the
opposite: many small, short sessions that each do one thing, measured so you can see what every run cost.

### It spends fewer tokens

- **A fresh context per package.** Each package is one session that starts empty and ends with one commit. No
  session drags the history of the others.
- **Briefs instead of exploration.** wavego writes each session's brief: its own section of the plan, the shared
  rules, and the files its package names put inline (whole up to 12 KB, as an outline with line ranges past
  that), followed by "These are in this brief. Do not read them again." A session starts working on its first
  turn instead of searching the repository.
- **The right model per package.** The plan picks a model and effort per package. Docs and simple test packages
  run on a smaller model, and the Overview's "Models by type" shows whether that paid off: how often each model
  finished a package first time, and what it cost.
- **Quiet checks.** Tests run through `wavego check`: one line when they pass, the tail and a log path when they
  fail. Full test output never lands in a session's context.
- **No extra tools.** Sessions start without your MCP servers unless a plan asks for them, so no tool
  definitions are paid for on every turn.
- **Measured, not guessed.** Every run records tokens per model, cache share and context per turn, so a plan that
  read too much shows up on the Overview.

### It runs without you

- **Parallel by design.** Plans are split into batches of packages that touch different files and run at once,
  with an integration session merging each batch. The run page shows the speed-up.
- **Restarts on its own.** A stalled session (no output, no CPU, no file change) is stopped and its package
  queued again. A rate limit pauses the whole machine's queue until it resets, then the sessions it hit are
  resumed by themselves.
- **Never loses work.** Ctrl-C drains: running sessions finish. A stopped run resumes where it stopped. A budget
  drains a run at a set amount instead of killing a session halfway.
- **Tells you why.** A run that ends badly gets one read-only triage session that writes the cause and the next
  step, so you read a diagnosis instead of logs.
- **Keeps the machine usable.** One machine-wide queue starts a session only when its memory fits, and gives each
  session a hard memory cap. Checks share a few slots at low priority with a memory cap of their own. Packages
  start only the containers they need. When memory runs low, the youngest session is stopped and requeued
  before the kernel picks something for you.

### It finishes the job

- **Pull requests with descriptions,** with GitHub Copilot requested as reviewer, one per plan or per batch.
- **Landing.** `wave_land` (or `wavego land`) reads your review: it fixes the comments and failing checks,
  waits for CI and merges. It waits up to 15 minutes for Copilot's review so all of its comments are fixed in
  one session. When GitHub billing blocks CI, it runs the checks locally, says so on the pull request and tells
  you once.
- **Flows.** An ordered list of plans that wavego runs and lands by itself. Plans that do not share files run
  side by side; the others wait for the merged code. One stuck plan holds up only the plans after it.
- **Tickets.** Label a GitHub issue `wavego`, and the hourly poll plans it, runs it and opens a pull request that
  closes it. Add `wavego:merge`, and it lands too.
- **Questions in one place.** Session questions, ticket questions, defaults a run chose and stopped runs all
  arrive in one inbox, on the page and in the chat, with a notification.

### You can see everything

The page (`wavego serve`, then http://127.0.0.1:7878) shows every run on the machine, live.

![Filter the Overview by project, model, status or type](docs/images/overview-filter.jpg)

- **Overview:** cost, packages finished and failed, tokens by model, time by tool and in checks, the most
  expensive packages, forecast against actual, why runs stop, the cost of rework, parallelism and cache share,
  over any range. Type a filter such as `project:app status:failed`, click a day to drill in, and save views.

![One day of the Overview](docs/images/overview-day.jpg)

![More of the Overview: checks, memory estimates, queue wait, outcomes](docs/images/overview-charts.jpg)

- **A run:** batches and packages with model, effort, cost, memory and reports, a timeline of every session and
  check, a forecast of the finish and cost while it runs, and Drain, Stop and Resume buttons.

![A run's packages: model, effort, duration, tokens, cost and peak memory](docs/images/run.jpg)

![A run and its timeline: every session and check, with the speed-up](docs/images/timeline.jpg)

- **A package:** its report, every tool call, its checks with their logs, its transcript, and its containers with
  their logs and errors.

![A package](docs/images/package.jpg)

- **Compare** two runs side by side; **Queue** shows what runs and what waits, and why.

![Two runs compared](docs/images/compare.jpg)

![The queue](docs/images/queue.jpg)

- **Questions, Tickets, Flows and Settings:** answer what waits on you, follow tickets and flows, and change the
  tuning values without editing a file.

![The questions inbox](docs/images/questions.jpg)

![Flows](docs/images/flows.jpg)

![Tickets](docs/images/tickets.jpg)

![Settings](docs/images/settings.jpg)

## Requirements

- Linux.
- git, and the Claude Code CLI (`claude`), logged in.
- Go 1.27 or newer, only to build from source.
- Optional: systemd user scopes with the memory controller (a hard memory cap per session), Docker (the compose
  projects of worktrees are stopped and removed), `gh` (pull requests, landing, tickets).

## Install

Three ways; [docs/SETUP.md](docs/SETUP.md) has each in full.

```
curl -fsSL https://raw.githubusercontent.com/Shmeeshmee/wavego/main/install.sh | sh   # a release binary
go install github.com/Shmeeshmee/wavego/cmd/wavego@latest                            # with Go
make build && make install                                                           # from source: bin/wavego, then ~/.local/bin
```

`wavego doctor` prints one line per item (`ok`, `warning` or `failed`, and what to do) for the build, the config,
git, the `claude` command, `gh`, Docker, systemd memory caps, notifications, the page and the current repository.

After merging a plan into main, tag it (`git tag v1.1.0`), then `make install`: the version that
`wavego version` and the page's header show comes from that tag (a commit later it reads `v1.1.0+1`).

## Quick start

```
wavego setup                          # registers the MCP server with Claude Code and Claude Desktop, installs the skill
wavego allow ~/src/my-app             # the repositories a chat may run in
wavego serve --open                   # the page
```

**From a chat.** Open Claude Code or the Claude app and ask for an implementation plan for what you want built in
an allowed repository. The chat stores the plan with `wave_plan`, starts it with `wave_start` on your word,
follows it with `wave_status` and `wave_report`, and lands it with `wave_land`. See [docs/MCP.md](docs/MCP.md).

**From the terminal.**

```
cd ~/src/my-app
wavego init docs/demo                 # a small working plan: RUN.tsv, IMPLEMENTATION_PLAN.md, README.md
wavego run docs/demo --all --dry-run  # batches, models, memory, briefs: nothing is changed
wavego run docs/demo --all --prepare  # makes feat/demo, commits the plan, runs every batch
wavego report                         # the run report
```

## How a run works

- A run starts from any folder of the repository, on any branch, with any uncommitted files: it never switches
  or changes your checkout. It works in its own checkout, `../<repo>-<prefix>-run`, on the feature branch.
- Each package runs as one headless Claude Code session in its own worktree, from a brief wavego writes.
- Sessions of a batch run at the same time, queued by memory. When every package of a batch is done, one
  integration session merges them, and the next batch starts from there.
- Every tool call, check and cost is recorded; `wavego report`, `wavego watch`, the page and the chat read it.
- With a remote, the feature branch is pushed and pull requests are opened; only `wavego land` merges, and only
  what you reviewed or blessed.

How it works, and why, is in [docs/DESIGN.md](docs/DESIGN.md).

## What it does not do

- It never merges without your review or your blessing, never forces a push and never uses administrator rights.
- It does not run on macOS or Windows, and it has no interactive terminal UI: `wavego watch` only shows.
- It does not decide what to build: the plan does.
- It does not sandbox sessions beyond what the Claude Code CLI's permission mode does (see the warning above).

## The docs

- [docs/SETUP.md](docs/SETUP.md): installing, what `wavego setup` does, and how to undo it.
- [docs/COMMANDS.md](docs/COMMANDS.md): every command and its flags.
- [docs/PLAN_FORMAT.md](docs/PLAN_FORMAT.md): the plan's files and RUN.tsv.
- [docs/LANDING.md](docs/LANDING.md): landing pull requests.
- [docs/FLOWS.md](docs/FLOWS.md): flows of plans that land on their own.
- [docs/tickets.md](docs/tickets.md): GitHub issues as tickets.
- [docs/PAGE.md](docs/PAGE.md): the web page.
- [docs/SETTINGS.md](docs/SETTINGS.md): where things live, every setting, cost and rate limits.
- [docs/MCP.md](docs/MCP.md): the MCP server, its tools and the skill.
- [docs/DESIGN.md](docs/DESIGN.md): how a run works and why.
- [CONTRIBUTING.md](CONTRIBUTING.md), [SECURITY.md](SECURITY.md), [LICENSE](LICENSE).
