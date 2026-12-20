#!/usr/bin/env bash
# quiet.sh <step-name> <command...>
# Runs a command with its output captured to .check/<step>.log.
# Success: one line. Failure: the lines that mark a failure (--- FAIL, FAIL, panic:, <file>_test.go:<line>:, each
# with the line after it, at most 80), the last 40 lines, on GitHub Actions the whole log in a folded group,
# and the log path; exits with the command's status.
set -u
name=$1; shift
dir=${CHECK_DIR:-.check}
mkdir -p "$dir"
log="$dir/$(printf '%s' "$name" | tr -c 'A-Za-z0-9._-' '-').log"
start=$(date +%s)
"$@" >"$log" 2>&1
status=$?
secs=$(( $(date +%s) - start ))
# gofmt -l succeeds even when files need formatting: any output is a failure.
if [ "$status" -eq 0 ] && [ "${QUIET_FAIL_ON_OUTPUT:-0}" = 1 ] && [ -s "$log" ]; then
	status=1
fi
if [ "$status" -eq 0 ]; then
	printf 'ok  %s  (%ss)\n' "$name" "$secs"
	exit 0
fi
printf 'FAIL %s (exit %s, %ss)\n' "$name" "$status" "$secs"
failures=$(awk '
	/^[[:space:]]*--- FAIL|^FAIL|^panic:|[A-Za-z0-9_.-]+_test\.go:[0-9]+:/ { print; after = 1; next }
	after { print; after = 0 }
' "$log" | head -n 80)
if [ -n "$failures" ]; then
	printf 'failures:\n%s\n' "$failures"
	printf 'last lines:\n'
fi
tail -n 40 "$log"
if [ "${GITHUB_ACTIONS:-}" = true ]; then
	echo "::group::$name full log"
	cat "$log"
	echo "::endgroup::"
fi
printf 'log: %s\n' "$log"
exit "$status"
