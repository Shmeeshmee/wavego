# Setting up wavego

Three ways to install wavego, then `wavego setup`, the one command that makes a machine ready to drive wavego from
a chat. Every step of it can also be done by hand, and each has its undo; both are below.

## Install

1. **The install script** (Linux, amd64 or arm64):

   ```
   curl -fsSL https://raw.githubusercontent.com/Shmeeshmee/wavego/main/install.sh | sh
   ```

   It downloads the release archive and `SHA256SUMS`, checks the archive against it (a mismatch installs nothing),
   and puts `wavego` in `$HOME/.local/bin` with mode 0755. Three variables change it: `WAVEGO_VERSION` (a tag;
   default the latest release), `WAVEGO_INSTALL_DIR` (default `$HOME/.local/bin`) and `WAVEGO_INSTALL_BASE` (the
   download base; it exists for tests). It ends with the installed version, a warning when the folder is not on
   PATH, and the next step. Undo: delete the installed file, `rm "$HOME/.local/bin/wavego"`.

2. **`go install`** (Go is needed, only to build):

   ```
   go install github.com/Shmeeshmee/wavego/cmd/wavego@latest
   ```

   The binary lands in `$(go env GOBIN)`, else `$(go env GOPATH)/bin`. Undo: delete it there.

3. **From source**:

   ```
   git clone https://github.com/Shmeeshmee/wavego
   cd wavego
   make build          # bin/wavego
   make install        # copies it to $HOME/.local/bin
   ```

   Undo: delete the installed file and the clone.

After upgrading, run `wavego tickets timer install` again if you use the tickets timer: it rewrites the installed
service file, which an upgrade does not touch ([tickets.md](tickets.md#turning-tickets-on)).

Put the binary's folder on PATH when it is not (`wavego setup` warns when it is not). Claude Code (`claude`) and git
must be installed; `gh` is needed only for pull requests.

## wavego setup

```
wavego setup [--allow <path>] [--parent] [--no-code] [--no-desktop] [--no-skill]
             [--desktop-config <file>] [--skill-zip <file>] [--dry-run]
```

It runs the steps below in order and prints one line per step: the name, `ok`, `changed`, `skipped` or `failed`, and
a detail; a `failed` step, or a `skipped` one with something to do, has an indented `fix:` line under it. It never
asks a question. Every step runs even after one failed, and the exit status is 1 only when a step failed. Run
twice, every line is `ok` or `skipped` the second time. The last line says what to do next: restart Claude Desktop
when its config changed, then ask the chat for a plan, or `wavego init docs/demo` for the terminal.

| Step | Does |
|---|---|
| `wavego` | shows the absolute path of the running binary (symlinks resolved); warns when its folder is not on PATH |
| `git` | finds git on PATH (`failed` when missing) |
| `claude` | finds the Claude Code CLI on PATH (`failed`, with the install hint, when missing) |
| `gh` | finds the GitHub CLI and checks that it is signed in (`skipped` with a hint when not; only pull requests need it) |
| `allow` | adds `--allow <path>` (with `--parent`, a folder of repositories), or else the current folder when it is a git repository, to `[mcp]` in wavego's config file, as `wavego allow` does; `skipped` with the command when neither applies |
| `claude code mcp` | registers `wavego mcp` with Claude Code in the user scope |
| `claude desktop mcp` | adds the `wavego` entry to Claude Desktop's config file |
| `skill (claude code)` | copies the skill to `~/.claude/skills/wavego/SKILL.md` |
| `skill zip` | writes the skill as a zip you can upload in a Claude app |

### Flags

| Flag | Meaning |
|---|---|
| `--allow <path>` | the repository to allow for the MCP server; default the current one when it is a git repository |
| `--parent` | `--allow` names a folder of repositories: every git repository directly inside it is allowed, now and later |
| `--no-code` | do not register wavego with Claude Code (`claude code mcp` is `skipped`) |
| `--no-desktop` | do not register wavego with Claude Desktop (`claude desktop mcp` is `skipped`) |
| `--no-skill` | do not install the skill or write its zip (both `skill` steps are `skipped`) |
| `--desktop-config <file>` | the Claude Desktop config file; default `$XDG_CONFIG_HOME/Claude/claude_desktop_config.json`, with `$XDG_CONFIG_HOME` defaulting to `~/.config` |
| `--skill-zip <file>` | where to write the skill's zip; default `$WAVEGO_HOME/wavego-skill.zip` |
| `--dry-run` | print what each step would do (`would change: ...`) and change nothing |

### What setup never does

- It never changes a file without a backup when the file existed: `<file>.bak-<YYYYMMDD-HHMMSS>` next to it, then an
  atomic write (a temporary file in the same folder, renamed).
- It never touches another MCP server's entry, another skill, or a key it does not own.
- It never creates Claude Desktop's config folder when Claude Desktop is not installed.
- It needs no network, and runs nothing but `claude mcp` subcommands, `git` and `gh auth status`.

### A browser for pictures (optional)

The chat tool `wave_look`, and the pictures in a progress report, need Google Chrome, Chromium or Microsoft Edge on
PATH. Everything else works without one; `wavego doctor` says which it found on its `pictures` line.

## Sharing a database between packages

Without this every package that needs a database starts its own server. With a committed file,
`.wavego/services.conf`, the packages of one run use one server, each with a database or a key prefix of its own.
`wavego init --services` writes a first file from the compose file; `wavego doctor` checks it (line `shared`).

**The file.** Lines such as `# key: value`. A comment starts with `#` too, but not with one word and a colon
("# Note: ..." is refused as an unknown key).

| Key | Meaning |
|---|---|
| `shared` | the compose services that are shared, such as `db cache`; needed when there is any other key |
| `env` | `NAME=value`, one line per variable, set for a check that uses a shared service. `{name}` is the package's own name, `{port:<service>:<port>}` the port on this machine, `$NAME` a variable of the environment |
| `create` | makes what one package needs, at its first check; optional |
| `drop` | removes it, when the package ends or for `--fresh`; optional |
| `prepare` | runs after the services start and before the first `create`, once per start; optional |

`{name}` is `wgo_<prefix>_<package>` in small letters, digits and `_`, at most 48 characters: package `1.2` of
prefix `demo` is `wgo_demo_1_2`. An id that loses more than its dots, such as `join-1`, and a name that is cut end
in eight characters made from the whole name (`wgo_demo_join_1_` and eight more).

**Where the commands run.** `create`, `drop` and `prepare` run with `sh -c` from a worktree, on this machine, with
the `env` variables, so the clients they call (`psql`, `redis-cli`) must be installed here. `create` and `prepare`
have 10 minutes, `drop` at a package's end one. A variable with `{name}` is the calling package's also in
`prepare`. `WAVEGO_RUN_CHECKOUT` is the run checkout, which holds the feature branch; `WAVEGO_SHARED` lists what
the run shares. wavego sets both for a session when something is shared.

**What uses it.** `wavego check --services db -- <command>` in a package, join or finishing session of a plan that
sets [`services`](PLAN_FORMAT.md#services). Everywhere else, such as your terminal, a land or a plan without the
setting, the check starts the worktree's own stack and sets none of these variables: give the tests a default
address for that case. The server has a compose project of its own with free ports on 127.0.0.1 and volumes of its
own; it needs Docker Compose 2.24 or newer (older: a warning, and every package gets its own). It and its data are
removed when no package left may use it, and at the run's end. A service with `network_mode: host` cannot be
shared.

A repository has one file. To share both services below, put their lines into one file with one `shared` line.

### Postgres: a template database

The compose file:

```yaml
services:
  db:
    image: postgres:17
    environment: { POSTGRES_USER: app, POSTGRES_PASSWORD: app }
    ports: ["5432:5432"]
    healthcheck: { test: ["CMD", "pg_isready", "-U", "app"], interval: 2s, retries: 30 }
```

`.wavego/services.conf` (the password is that of a throwaway server; a real secret goes in as `$NAME`):

```
# shared: db
# env: DATABASE_URL=postgres://app:app@127.0.0.1:{port:db:5432}/{name}
# env: ADMIN_URL=postgres://app:app@127.0.0.1:{port:db:5432}/postgres
# env: TEMPLATE_URL=postgres://app:app@127.0.0.1:{port:db:5432}/app_template
# prepare: scripts/test-db.sh template
# create: scripts/test-db.sh create {name}
# drop: scripts/test-db.sh drop {name}
```

`scripts/test-db.sh`, executable, with `make migrate` standing for the repository's migration command:

```sh
#!/bin/sh
set -eu
sql() { psql "$ADMIN_URL" -v ON_ERROR_STOP=1 -qc "$1"; }
case "$1" in
template)
  sql 'CREATE DATABASE app_template'
  # The feature branch's migrations, not those a package is still writing.
  DATABASE_URL="$TEMPLATE_URL" make -C "$WAVEGO_RUN_CHECKOUT" migrate
  ;;
create)
  sql "CREATE DATABASE $2 TEMPLATE app_template"
  make migrate # what this worktree has beyond the template
  ;;
drop) sql "DROP DATABASE IF EXISTS $2 WITH (FORCE)" ;;
esac
```

A package that changes a migration runs its check with `--fresh`: the database is dropped, copied from the template
and migrated again. The migration command must write nothing into the folder it runs in.

### Redis: a prefix per package

Nothing has to be made: each package writes its keys under its own name, and `drop` removes them. The code under
test must put `CACHE_PREFIX` in front of every key.

```yaml
services:
  cache:
    image: redis:7
    ports: ["6379:6379"]
    healthcheck: { test: ["CMD", "redis-cli", "ping"], interval: 2s, retries: 30 }
```

```
# shared: cache
# env: CACHE_URL=redis://127.0.0.1:{port:cache:6379}
# env: CACHE_PREFIX={name}:
# drop: redis-cli -u "$CACHE_URL" --scan --pattern "$CACHE_PREFIX*" | xargs -r redis-cli -u "$CACHE_URL" del
```

## Doing each step by hand, and undoing it

**Allow a repository** (`allow`). From inside the repository, `wavego allow`; for a folder of repositories,
`wavego allow /home/user/src --parent`. `wavego allow --list` shows the list.
Undo: `wavego allow --remove` (from the repository), or `wavego allow --remove /home/user/src --parent`; or restore
the backup `config.toml.bak-<time>` that setup left next to wavego's config file.

**Claude Code** (`claude code mcp`):

```
claude mcp add --scope user wavego -- /home/user/.local/bin/wavego mcp
claude mcp get wavego
```

Use the absolute path of the binary. When `wavego` is registered with another path, run `claude mcp remove --scope
user wavego` first. Undo: `claude mcp remove --scope user wavego`.

**Claude Desktop** (`claude desktop mcp`). Add the entry to `claude_desktop_config.json` (on Linux
`~/.config/Claude/claude_desktop_config.json`), keeping everything else in the file:

```json
{
  "mcpServers": {
    "wavego": { "command": "/home/user/.local/bin/wavego", "args": ["mcp"] }
  }
}
```

Restart Claude Desktop. Undo: delete the `wavego` entry from `mcpServers` (or copy back the
`claude_desktop_config.json.bak-<time>` file that setup left), then restart Claude Desktop. A file that is not valid
JSON, or whose `mcpServers` is not an object, is left untouched by setup, which says so; repair it, or pass
`--desktop-config` with another file.

**The skill in Claude Code** (`skill (claude code)`):

```
mkdir -p ~/.claude/skills/wavego
cp skills/wavego/SKILL.md ~/.claude/skills/wavego/SKILL.md
```

Undo: `rm -r ~/.claude/skills/wavego`, or copy back `SKILL.md.bak-<time>` when setup replaced an older file.

**The skill in a Claude app** (`skill zip`). `wavego setup` writes `$WAVEGO_HOME/wavego-skill.zip` (or the
`--skill-zip` path) with one entry, `wavego/SKILL.md`. By hand: put `SKILL.md` in a folder named `wavego` and zip
that folder. Then, in your Claude app, upload the zip as a custom skill. Undo:
remove the skill in the same settings page and delete the zip file.

After any of this, the seventeen tools appear under the `wavego` server; see [MCP.md](MCP.md) for them and their limits.
