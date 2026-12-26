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
