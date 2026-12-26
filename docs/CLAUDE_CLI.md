# The installed Claude CLI

What wavego relies on in the `claude` command, captured on 4 December 2026 from `claude` 2.1.337 (Claude Code) on
Linux. The files it cites are in `testdata/claude-cli/`:

- `claude-version.txt`, `claude-help.txt` (`claude --help`, then `claude auto-mode --help`), as printed.
- `stream-sample.jsonl`: one headless session. Run in a fresh folder holding `a.txt` ("plum jam is sweet") with
  `claude -p --permission-mode auto --permission-prompts none --output-format stream-json --verbose
  --model claude-opus-5-5 --effort low --session-id <uuid> --add-dir <dir> --name wavego-sample "<prompt>"`
  and stdin closed. The prompt made it run `echo hello` and have a subagent read the first word of `a.txt`.
- `resume-sample.jsonl`: the same session resumed with `--resume <uuid> --effort high` and a new prompt.
- `error-sample.jsonl`: a session started with `--model no-such-model-xyz` (exit status 1).
- `mcp-help.txt`: not captured; the `claude mcp` commands written from the Claude Code docs (see MCP servers).
- `rate-limit-sample.jsonl`: two `rate_limit_event` lines of that session's shape, one that allows the session
  (`status: "allowed"`, as in the stream sample) and one that says the limit was hit (`status: "rejected"`).

The JSON samples are invented data in the shape of a real capture: every line type, field name and line order is
kept, while session ids, message and tool ids, paths, the tool, skill, plugin, agent and server lists, the
commands, the texts and the costs are made up. Token counts and durations are left as they were, so the sums below
still hold.

Source: **help** = `claude-help.txt`; **sample** = seen in the sample files or in a test run described here;
**not available** = neither shows it.

## Command line

| Fact | Value | Source |
|---|---|---|
| Print (headless) flag | `-p` / `--print` | help |
| Streaming JSON output | `--output-format stream-json` **and** `--verbose`. Without `--verbose`, print mode refuses: `Error: When using --print, --output-format=stream-json requires --verbose`. | help, sample |
| Model | `--model <model>` (alias or full name). An alias (`opus`, `sonnet`, `haiku`, `fable`) means the latest model of its family. Echoed in the stream: `init.model`, `assistant.message.model`, keys of `result.modelUsage`. An unknown model is not refused at start: the session runs and ends with an API error (see Errors). | help, sample |
| Newest models | Opus 5.6 and Sonnet 5.6 need Claude Code 2.1.354 or newer, later than the version captured here. | not available (not tried) |
| Effort, flag | `--effort <level>`, one of `low, medium, high, xhigh, max`. Applied: the session transcript (`~/.claude/projects/<dir>/<id>.jsonl`) records `"effort":"low"`, and `"effort":"high"` after a resume with `--effort high`. An unknown value prints a warning on stderr (`Warning: Unknown --effort value 'bogus' — ignoring it and using the default effort...`) and the session runs at the default, exit 0. | help, sample |
| Effort, environment | `CLAUDE_CODE_EFFORT_LEVEL=<level>` also works (transcript recorded `"effort":"max"`). A bad value is ignored silently. | sample |
| Prompt cache lifetime, environment | `CLAUDE_CODE_PROMPT_CACHE_TTL=5m` or `1h` sets how long the prompt cache lives. Needs Claude Code 2.1.242 or newer. wavego passes `run.cache` this way. | not available (not tried) |
| Effort, setting | `effortLevel` in settings (string found in the binary; not tried). | not available (not tried) |
| Effort in the stream | Not echoed. `init` only has `per_turn_effort_active: true`. wavego must record the effort it passed. | sample |
| Session id for a new session | `--session-id <uuid>` (must be a valid UUID); `init.session_id` and every line's `session_id` equal it. | help, sample |
| Resume by id with a new prompt | `claude -p ... --resume <session-id> "<new prompt>"`. Keeps the same `session_id` (unless `--fork-session`). `-c/--continue` is "most recent in this directory" and is not needed. | help, sample |
| Permission flags | `--permission-mode auto --permission-prompts none`. Modes: `acceptEdits, auto, bypassPermissions, manual, dontAsk, plan`; `--permission-prompts none`: anything that would prompt is denied. `init.permissionMode` echoes the mode. Each tool result carries `tool_result_meta[].permission_decision`. | help, sample |
| Extra allowed directories | `--add-dir <directories...>`; echoed as `init.additional_directories`. | help, sample |
| Name | `-n, --name <name>`; echoed as the first line, `system/session_title_changed` with `title`. | help, sample |
| Stdin | Closed (`</dev/null`) works with the prompt as the last argument. | sample |
| Exit status | 0 on success; 1 on the API error sample. | sample |

## The stream (`--output-format stream-json --verbose`)

One JSON object per line. Every line has `type` and `session_id`; most have `uuid`. Times: `system` lines have
`written_at`, `user` lines `timestamp`, `assistant` lines none (use arrival time).

| Fact | Value | Source |
|---|---|---|
| Line types (sample) | `system` with `subtype` `session_title_changed`, `init`, `commands_changed`, `task_started`, `task_progress`, `task_updated`, `task_notification`; `assistant`; `user`; `rate_limit_event`; `result` (last line). | sample |
| First line | Not always `init`: with `--name` the first line is `system/session_title_changed`; `init` is second. | sample |
| Session id | `session_id` on every line; `init.session_id`. | sample |
| Model | `init.model`; also `assistant.message.model` per message (`"<synthetic>"` on a CLI-generated error message). | sample |
| Tool call | In an `assistant` line, `message.content[]` item with `type: "tool_use"`: `id` (`toolu_...`), `name` (`Bash`, `Agent`, `Read`, ...), `input` (object, e.g. `{"command": "echo hello", "description": ...}`). One tool call per `assistant` line; several lines can share `message.id`. | sample |
| Tool result | In a `user` line, `message.content[]` item with `type: "tool_result"`: `tool_use_id`, `content` (string or list of `{type:"text",text}`), `is_error` (present on the Bash result as `false`; absent on others, so absent = ok). Main-thread results also carry `tool_use_result` (Bash: `stdout`, `stderr`, `interrupted`). | sample |
| Tool failed | `tool_result.is_error: true` (not seen in the sample; the field is shown as `false`). Per-tool duration is not given: compute from line arrival. | sample (field), not available (a failing case) |
| Subagent | The `Agent` tool call (`input.subagent_type`, `description`, `prompt`) starts it. Its own tool calls and results appear in the stream with `parent_tool_use_id` = the Agent call's id and `agent_id` set, even without `--forward-subagent-text`. Main-thread lines have `parent_tool_use_id: null`. `system/task_*` lines (`task_id`, `tool_use_id`, `usage.total_tokens`, `usage.duration_ms`, `status`) track it. Note: `init.tools` lists `Task`, but the call is named `Agent`. | sample |
| Final result text | `result.result` (`"hello plum"`). | sample |
| Error marker | `result.is_error: true`. **`result.subtype` stayed `"success"` on the API error**; also `terminal_reason: "api_error"` (`"completed"` when fine), `api_error_status: 404`, the error message in `result.result`, and the synthetic assistant line has top-level `error: "model_not_found"`. stderr: `[claude-code:unrecognized_model] {...}`. Exit 1. | sample |
| Duration | `result.duration_ms` (6415), `result.duration_api_ms` (6174). | sample |
| Turns | `result.num_turns` (3; 1 after the resume). | sample |
| Token usage | `result.usage`: `input_tokens`, `output_tokens`, `cache_read_input_tokens`, `cache_creation_input_tokens` (+ `output_tokens_details.thinking_tokens`). **Main thread only** (see below). Per message: `assistant.message.usage`, same names. | sample |
| Cost | `result.total_cost_usd` (0.2871904), includes the subagent. | sample |
| Usage per model | `result.modelUsage.<model>`: `inputTokens`, `outputTokens`, `cacheReadInputTokens`, `cacheCreationInputTokens`, `costUSD`, `thinkingTokens`, `webSearchRequests`, `contextWindow`, `maxOutputTokens`. Also `model_usage_since_last_result` (same shape). | sample |
| Subagent tokens in totals | `modelUsage` and `total_cost_usd` **include** the subagent; `result.usage` does **not**. In the sample: `usage.cache_creation_input_tokens` 24081 = the main thread's 12564 + 11517; `modelUsage...cacheCreationInputTokens` 50199 = 24081 + the subagent's 22888 + 3230; `modelUsage...costUSD` = `total_cost_usd`. Sum `modelUsage` for totals. | sample |
| Subagent stats | `result.subagent_stats` (`spawned`, `completed`, `failed`, `by_type`). | sample |
| Permission denials | `result.permission_denials` (list, empty in the sample). | sample |
| Rate limit | `rate_limit_event` lines carry `rate_limit_info`: `status` (`allowed` while the session may go on, `rejected` when the limit is hit), `resetsAt` (Unix seconds), `rateLimitType` (`seven_day` in the samples), `overageStatus`, `isUsingOverage`, and `unifiedWindows.<type>` with `utilization`, `resetsAt`, `status`. How a session that hit its limit ends is not captured; wavego also counts a synthetic assistant line with `error: "rate_limit"` and a failed result with `api_error_status: 429` or `api_error_type: "rate_limit_error"` as a hit. | sample (`rate-limit-sample.jsonl`), not available (the end of a limited session) |

## MCP servers (`claude mcp`)

`wavego setup` registers wavego's MCP server with Claude Code through three subcommands. They are **not
captured** from the installed `claude`: they are written from the Claude Code 2.x documentation, and
`testdata/claude-cli/mcp-help.txt` is a help text written from it, marked as such. The command lines are built
only in `internal/session` (`MCPGet`, `MCPAdd`, `MCPRemove`).

| Fact | Value | Source |
|---|---|---|
| Is it registered | `claude mcp get <name>`: exit 0 and the server's details, its command among them, when it exists; non-zero when it does not. wavego reads the command from a `Command: <path>` line, and otherwise looks for its path anywhere in the output. | docs (`mcp-help.txt`) |
| Register | `claude mcp add --scope user <name> -- <command> [args...]`; `--` keeps the server's own flags from being read as claude's; the user scope makes it seen from every project. wavego: `claude mcp add --scope user wavego -- <absolute path of wavego> mcp`. | docs (`mcp-help.txt`) |
| Unregister | `claude mcp remove --scope user <name>`. | docs (`mcp-help.txt`) |
| In tests | `cmd/fakeclaude` answers the three, keeping its servers in `$FAKECLAUDE_DIR/mcp.json`; the output of its `get` is its own shape, with a `Command:` line. | fakeclaude |

MCP: wavego speaks JSON-RPC on stdio itself (internal/mcp/wire.go); no SDK.
