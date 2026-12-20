# Publishing

The steps to publish this repository as a new public one. The history of the working repository is never
pushed: the public repository starts from one commit of the current tree.

1. **Set the module path.** Done: the module path is `github.com/Shmeeshmee/wavego`. To change it for a fork,
   `make module MODULE=example.com/you/wavego` rewrites the `module` line of `go.mod` and every import; run
   `make check-full` and commit the result.

2. **Start a new repository from one commit.** Export the tracked files of the current tree, without history:

   ```
   mkdir /tmp/wavego-public
   git archive HEAD | tar -x -C /tmp/wavego-public
   cd /tmp/wavego-public
   git init -b main
   git add -A
   git commit -m "wavego"
   ```

3. **Check for personal strings and secrets, as a step of its own.** In the new repository, write the words that
   must never appear (names, machine names, private project names, the parts of your home path) into an
   untracked file `.private-words`, one per line, and run the test that looks for them:

   ```
   go test ./... -run TestNoPersonalStrings
   ```

   It fails on `/home/<name>/` paths other than `/home/user`, on e-mail addresses, on ticket-like keys, on
   anything shaped like a secret (API keys and tokens of the common providers, private key blocks, `password=`
   or `token=` with a value, long high-entropy strings in configuration files), and on every word of
   `.private-words`. Fix every finding and amend the one commit until it passes. Then delete `.private-words`
   and check that `git status` shows nothing.

   Remember that only this tree is checked: the old history is not pushed at all, so nothing in it can leak, and
   nothing may be pushed from the working repository.

4. **Run the checks once more**: `make check-full` (the full set; `make check` is the fast set without the
   end-to-end tests).

5. **Push.** Create the empty repository on the hosting site, then:

   ```
   git remote add origin <url>
   git push -u origin main
   ```

   The CI workflow (`.github/workflows/check.yml`) runs `make check-full` on every push and pull request.

6. **Tag the first release.** In the public repository, tag `v1.0.0` and push the tag; that runs the release
   workflow (`.github/workflows/release.yml`), which runs `make check-full` and `make release VERSION=v1.0.0`, then
   creates the GitHub release:

   ```
   git tag v1.0.0
   git push origin v1.0.0
   ```

   To build the files yourself, `make release VERSION=<tag>` writes them to `dist/` (`DIST=` picks another folder).

7. **Check the release.** It must have two archives (`wavego_linux_amd64.tar.gz` and `wavego_linux_arm64.tar.gz`),
   `SHA256SUMS` and `install.sh`. Then try `install.sh` on a clean machine or container, as in
   [SETUP.md](SETUP.md), and run `wavego version` and `wavego setup --dry-run`. A wrong tag is undone with `gh
   release delete v1.0.0 --cleanup-tag` before it is used again.

## Versions

The version of a build comes from the newest git tag reachable from it. `make build` and `make install` pass
the output of `git describe --tags --always --dirty` to the binary with `-ldflags -X`, and `wavego version`
and the page's header show it:

| `git describe` | Shown |
|---|---|
| `v2.6` | `v2.6 (a1b2c3d4e5f6)` |
| `v2.6-3-ga1b2c3d` | `v2.6+3 (a1b2c3d4e5f6)`: three commits past the tag |
| `v2.6-3-ga1b2c3d-dirty` | `v2.6+3 (a1b2c3d4e5f6+dirty)` |
| `a1b2c3d` (no tag) | `dev (a1b2c3d4e5f6)` |

A plain `go build` passes nothing and shows `dev (a1b2c3d4e5f6)`.

**After merging a plan into main, tag it** with the plan's version, then install:

```
git switch main
git merge --no-ff feat/<plan>
git tag v2.6
make install
```

Tagging is the owner's step: the integration of a plan's last batch does not tag.
