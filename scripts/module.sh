#!/usr/bin/env bash
# module.sh <module-path>
# Renames the Go module: rewrites the module line of go.mod and every import of the old path in the .go files
# under the current folder. Run from the repository root (make module MODULE=<path> does).
set -euo pipefail
new=${1:-}
if [ -z "$new" ]; then
	echo "usage: make module MODULE=<path>, such as MODULE=example.com/you/wavego" >&2
	exit 2
fi
if ! printf '%s' "$new" | grep -Eq '^[A-Za-z0-9][A-Za-z0-9._~-]*(/[A-Za-z0-9._~-]+)*$'; then
	echo "module.sh: $new is not a module path" >&2
	exit 2
fi
old=$(sed -n 's/^module[[:space:]]\{1,\}\([^[:space:]]*\).*/\1/p' go.mod)
if [ -z "$old" ]; then
	echo "module.sh: no module line in go.mod" >&2
	exit 1
fi
if [ "$old" = "$new" ]; then
	echo "module is already $new"
	exit 0
fi
sed -i "s#^module[[:space:]].*#module $new#" go.mod
# Imports are "<old>/...": only that quoted form is rewritten, never the bare word (the command's name).
oldre=$(printf '%s' "$old" | sed 's/[.[\*^$/#]/\\&/g')
find . -name '*.go' -not -path './.git/*' -not -path './bin/*' -print0 |
	xargs -0 -r sed -i -e "s#\"$oldre/#\"$new/#g"
# The new path may sort differently among the imports of a block.
gofmt -l . | while read -r f; do gofmt -w "$f"; done
echo "module $old -> $new"
