# Deploying to staging

After `wavego land` merges a pull request into a repository's default branch, wavego can deploy that commit to
staging by itself, through the repository's own GitHub Actions workflow, and follow the workflow run to its end.
**Production is never deployed by wavego**: only the workflow file you name runs, in the environment you name
(`staging` unless you say otherwise), and wavego has no setting that points it anywhere else.

## Turning it on

A repository deploys only when it is listed in `deploy.targets` in the config file, as
`<repository path>=<workflow file>`, optionally `=<workflow file>@<environment>`:

```toml
[deploy]
targets = ["/home/user/src/app=deploy-staging.yml"]
timeout = "30m"               # how long a deploy's workflow run is followed
rounds = 2                    # fix sessions per failed deploy of one commit, 0 to 10
```

The repository must also be in `mcp.allow_repos` (`wavego allow <path>`); a list that is not is refused when the
config is read. A repository that is not listed never deploys. The Settings page shows the list, read only.
`wavego doctor` prints a `deploy` line per listed repository: the workflow file exists on the default branch, it
has a `push` trigger on that branch or `workflow_dispatch`, and `gh` can read its runs. See
[Settings](SETTINGS.md).

## What a deploy does

A deploy is a run of kind `deploy` with one package, `deploy-<short sha>`, and has a status, a report,
notifications and a page like a land. It starts by itself when a land merges a pull request into the default branch
of a listed repository, after the land's own run has finished (a land of several pull requests deploys its last
merge once). A merge into any other branch, a flow branch or the base of a stacked pull request, does not deploy.
By hand: `wavego deploy [--commit <sha>] [--detach]`, by default the head of the default branch.

1. It looks for the newest run of the workflow file for the commit on the default branch, every 15 seconds.
2. When none has appeared after 2 minutes and the workflow has `workflow_dispatch`, wavego dispatches it
   (`gh workflow run <file> --ref <default branch>`) and takes the run that appears. With neither a push trigger
   nor `workflow_dispatch`, the deploy ends `waiting`: "the workflow did not start for <sha>; it needs a push
   trigger on <branch> or workflow_dispatch".
3. It follows the run every 15 seconds until it completes or `deploy.timeout` passes. On `success` the deploy is
   done and a notification says "Deployed <sha> to staging" with the run's link. A run that was `cancelled` or
   `skipped` ends the deploy `waiting`, with the reason.

One deploy of a repository runs at a time. A newer merge while one runs waits for it, and of several waiting
only the newest commit is deployed. `wave_status` and `wave_report` show a deploy as a run with its one
package; they do not give it a land's view of pull requests.

## A failed deploy

When the workflow run fails, wavego reads the failed jobs' logs (the last 16 KB of each) and starts a fix
session through the queue, as kind `deploy`, in a worktree of the default branch (`../<repo>-deploy-<sha>`, branch
`fix/deploy-<short sha>`). Its brief holds the commit, the workflow file, the failed jobs and their logs, and the
rules: fix only what makes the deploy fail, and commit once.

The fix is pushed and a pull request "Fix the staging deploy of <short sha>" is opened into the default branch
with Copilot requested; its body names the failed run and what was changed. **The deploy does not merge it**: you
land it, or a flow does, and that merge deploys again. At most `deploy.rounds` fix sessions run for one commit.

A session that finds the failure is not in the repository (a secret, an expired token, the server down) ends
without a commit and says so. The deploy ends `waiting` with that reason and a notification.

## Billing

When the workflow run never started for an account reason (payments, spending limit, billing, minutes), nothing
is run locally: a deploy is the repository's own workflow, and wavego does not stand in for it. The deploy ends
`waiting`, stage `billing`, and one notification per blocked period says "GitHub billing is blocking the staging
deploy of <repo>; nothing was deployed. Add funds or raise the limit, then run wavego deploy." with the billing
link. Compare [Landing](LANDING.md#copilot-and-billing), where CI is replaced by local checks.

## Tests after a deploy

When a staging deploy succeeds and the repository has a `.wavego/TESTS.md`, wavego starts a test run of that commit
against the file's `staging:` URL: the API areas, plus the browser areas when `browser-runs` is `every-deploy`. A
failed deploy starts none. See [Tests](TESTS.md).
