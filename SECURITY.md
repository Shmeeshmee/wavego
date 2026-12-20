# Security

## What wavego does on a machine

wavego starts Claude Code sessions that nobody watches. Know what that allows before you run it:

- **Sessions act with your user's rights.** Each one runs the `claude` command with
  `--permission-mode auto --permission-prompts none`: the CLI decides which tool calls are safe, and anything
  that would ask a person is refused. A session can read every file your user can read, write in its worktree
  and the folders it is given, run commands, use the network and start Docker containers. Its working folder is
  a worktree, but nothing confines it there. Do not run wavego where a session must not see a secret your user
  can read, or with credentials in the environment that a session must not use.
- **Sessions start without your MCP servers** unless `run.mcp = "inherit"` or a plan's `# mcp: inherit` says
  otherwise.
- **wavego itself** creates and removes git worktrees and `wt/<prefix>/<pkg>` branches next to the repository,
  commits on the feature branch only through its integration sessions and the purge commit, pushes the feature
  branch and `pr/<prefix>/batch-<n>` branches when the repository has a remote, opens pull requests with `gh`,
  stops and removes the Docker compose projects of its own worktrees, runs sessions in systemd user scopes, and
  writes in its store (`$WAVEGO_HOME`) and in `.git/wavego/` of the repository. It never merges a pull request,
  never pushes to the base branch, never force-pushes and never deletes a worktree that has uncommitted files.
- **The purge** deletes, after a finished run, the session files in the run's folder and the transcripts Claude
  Code kept for that run's sessions, found by session id and nothing else.
- **The web page** (`wavego serve`) has no sign-in and listens on loopback only, unless you pass `--remote`. Do not
  expose the loopback listener: it shows transcripts.
- **The remote listener** (`wavego serve --remote <host:port>`) serves the same page over TLS to phones paired with a
  QR code, and to nobody else: every request but `GET /pair` and `POST /pair` needs a paired device's cookie
  (`Secure`, `HttpOnly`, `SameSite=Strict`; only the token's SHA-256 is kept, in `$WAVEGO_HOME/devices.json`, mode
  0600). The certificate is self-signed, kept in the config folder (`key.pem` mode 0600); phones warn once, so
  compare its fingerprint. A pairing code is 32 random bytes, single use, valid 10 minutes, and travels after `#`,
  so it is never in a request line or a log; ten failed checks from one address in a minute give 429 for ten
  minutes. A paired phone sees everything the page shows, transcripts included: remove a lost one at once
  (`wavego pair --remove <name>`). Port forwarding opens a port on your router to the internet; Tailscale does not.
  On either listener the page can stop and resume runs and answer questions, but never start a plan, land, roll
  back or change the allow list. Details: [docs/REMOTE.md](docs/REMOTE.md).
- **The MCP server** (`wavego mcp`) works only in the repositories listed in `[mcp] allow_repos`. It can start,
  stop and resume runs there, and read reports. It has no rollback, no gc, no config change, and never returns a
  transcript, a brief or a log.
- **`wavego setup`** changes only these: the `[mcp]` table of wavego's config file (the allow list), the `wavego`
  entry of Claude Code's user-scope MCP servers (through `claude mcp add` and `remove`), the `wavego` entry of
  `mcpServers` in Claude Desktop's config file (only when that file or its folder exists, or `--desktop-config`
  names one), `~/.claude/skills/wavego/SKILL.md` and `wavego-skill.zip`. Before it changes a file that existed it
  copies it to `<file>.bak-<YYYYMMDD-HHMMSS>` next to it, then writes through a temporary file and a rename. It
  keeps every other server, skill and key as it was, needs no network, and with `--dry-run` changes nothing.
  Undoing each step is in [docs/SETUP.md](docs/SETUP.md).

## Reporting a problem

Report a security problem privately, through the security advisory form of the repository's hosting page
("Report a vulnerability"), not in a public issue. Say what you ran, what happened and what you expected. You
will get an answer within two weeks.
