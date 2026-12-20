#!/usr/bin/env bash
# quiet.sh <step-name> <command...>
# Runs a command with its output captured to .check/<step>.log.
# Success: one line. Failure: the last 40 lines and the log path; exits with the command's status.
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
tail -n 40 "$log"
printf 'log: %s\n' "$log"
exit "$status"
