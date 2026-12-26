# Tests

A repository that wants its app tested keeps a plan of tests in `.wavego/TESTS.md`. `wavego test` (or the MCP tool
`wave_test`) then starts one headless session per area of that file, each testing the running app like a careful
person would, and files what it finds as issues. Tests run only against `local` or `staging`, never production.

## The file

Header lines, `key: value`, come first, before the first `##`:

| Key | Meaning |
| --- | --- |
| `staging` | the staging app's base URL |
| `local` | the base URL of the app run on this machine |
| `local-start` | the command that starts it; wavego runs it in the test worktree and waits up to 3 minutes for `local` to answer |
| `browser` | how a session drives a headless browser, for example `npx playwright` or a script of the repository |
| `browser-runs` | `every-deploy` (default) or `on demand`: whether browser areas run after each staging deploy |
| `accounts` | names of environment variables that hold test credentials, separated by commas |
| `seed` | one line: how test data is set up, for the session to read |

`accounts` holds names only. wavego passes those variables from its own environment to the sessions and refuses a
file with a value written in it (a URL with a user or password is refused too). Then one `## <area>` section per
area, whose first line is `kind: api` or `kind: browser`, followed by free text: the flows to check and what good
looks like. A full example:

```markdown
staging: https://staging.example.test
local: http://127.0.0.1:8080
local-start: make run
browser: npx playwright
browser-runs: every-deploy
accounts: SHOP_USER, SHOP_PASSWORD
seed: make seed loads the demo catalogue and one customer

## orders
kind: api
Create an order through /api/orders, read it back, cancel it. A cancelled order must not appear in the open list.
Good: every call answers 2xx or a clear 4xx, totals add up.

## checkout
kind: browser
Sign in with the account, add two items, pay with the test card, see the confirmation page.
Good: no console errors, the total on the page matches the cart.
```

`wavego test --check` reports the file's problems, each with its line: an unknown key, an area with no kind, a
credential value, `browser` areas with no `browser:` command. `wavego doctor` shows the same on its `tests` line.

## What a test run does

A test run is a run of kind `test`, with one package per area, all in one batch, started through the machine's queue
like any session (estimated at 2 GB until measured).

- Each session starts in a fresh, detached worktree of the commit under test and is told not to commit or push.
  A session that changes tracked files is reported as a warning and its changes are dropped.
- Its brief holds the area's text, the base URL, the names of the accounts, the seed line, the browser command for
  browser areas, and the change under test: the commits and changed files since the previous tested (or deployed)
  commit, so it starts with what changed.
- `local` tests the app at the `local:` URL, after `local-start` when given; `staging` tests the `staging:` URL.
- One test run at a time per repository and place. A request while one runs waits, and a newer commit replaces one
  still waiting.

Start one by hand with `wavego test [--local|--staging] [--area <name>]... [--commit <sha>] [--detach]`, or from a
chat with `wave_test` (`repo`; optional `where` and `areas`). A successful staging deploy of a repository with a
TESTS.md starts one by itself: the API areas, plus the browser areas when `browser-runs` is `every-deploy`.

## Findings

A session writes `findings.json` in the folder its brief names (no findings is a valid result) and a short report
ending `STATUS: done`:

```json
[{"title": "Cancelled order still listed", "area": "orders", "severity": "medium",
  "steps": ["create an order", "cancel it", "GET /api/orders?open=1"],
  "expected": "the order is not listed", "actual": "it is listed with status cancelled",
  "evidence": ["orders-open.json"]}]
```

`severity` is `high`, `medium` or `low`; `evidence` lists relative paths of screenshots or logs saved beside the file.

Each finding, up to `tests.max_findings` per run, is filed: a GitHub issue through the repository's forge, or, for a
repository in `tickets.jira_projects`, a Jira ticket. The title is `[test] <title>`; the body has the area, where it
ran, the commit, steps, expected, actual, the evidence (logs inline, cut to 8 KB each; screenshots named, with a note
that they are on the wavego page) and links to the deploy, land, flow and plan run it followed, when known. It ends
with a marker `<!-- wavego-test: <fingerprint> -->`, the sha256 of area and normalised title. An open issue with the
same marker is not filed again: it gets one comment, "Seen again in <run> at <commit>". The issues carry no label,
unless `tests.tickets` is on: then the ticket label (`tickets.label`), so ticket mode picks them up. A failure to
file is a warning in the run's report, never a failure of the run.

## The Tests tab

`Tests` in the page's navigation (between Tickets and Overview) opens `/tests`: recent test runs, newest first, with
what each tested, the run it followed (deploy, land, flow or plan), the commit, the result in words ("2 findings,
all filed", "stopped after 4 min"), the areas and when. An ended test run can be [removed from the
board](PAGE.md#removing). `/tests/<run>` shows all findings first, the worst severity first, then each area with its
session's report; the findings have their
evidence: screenshots inline, logs as text, served from the run folder at `/tests/<run>/files/<area>/<path>`, and
the issue or ticket each became. `/api/tests` and `/api/tests/<run>` give the same as JSON.

## Settings

| Key | Default | Meaning |
| --- | --- | --- |
| `tests.timeout` | `30m` | how long one area's session may take, 1m to 24h |
| `tests.tickets` | `false` | give the filed issues the ticket label |
| `tests.max_findings` | `10` | findings filed per run; the rest are listed on the page only |

See [Settings](SETTINGS.md), [Deploying](DEPLOY.md) and [Tickets](tickets.md).
