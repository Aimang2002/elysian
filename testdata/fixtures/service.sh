#!/bin/sh
# Test fixture: a small looping "service" supervised by integration tests.
# It is the only kind of process tests may supervise (see CLAUDE.md).
#
# Environment knobs:
#   FIXTURE_INTERVAL       seconds between ticks (default 0.1)
#   FIXTURE_EXIT_AFTER     exit after N ticks (default 0 = never)
#   FIXTURE_EXIT_CODE      exit code used with FIXTURE_EXIT_AFTER (default 0)
#   FIXTURE_IGNORE_TERM    1 = ignore SIGTERM (forces the KILL escalation)
#   FIXTURE_CHILD_PIDFILE  start a TERM-ignoring child loop and write its pid
#   FIXTURE_PRINT_ENV      name of an environment variable to print once
#   FIXTURE_READY_FILE     file removed at start and created after
#                          FIXTURE_READY_AFTER ticks (a slow start for health checks)
interval="${FIXTURE_INTERVAL:-0.1}"
exit_after="${FIXTURE_EXIT_AFTER:-0}"
exit_code="${FIXTURE_EXIT_CODE:-0}"
if [ "${FIXTURE_IGNORE_TERM:-0}" = 1 ]; then
	trap '' TERM
fi
if [ -n "${FIXTURE_CHILD_PIDFILE:-}" ]; then
	(trap '' TERM; while :; do sleep 0.2; done) &
	echo "$!" > "$FIXTURE_CHILD_PIDFILE"
fi
if [ -n "${FIXTURE_PRINT_ENV:-}" ]; then
	eval "echo env $FIXTURE_PRINT_ENV=\${$FIXTURE_PRINT_ENV:-}"
fi
ready_file="${FIXTURE_READY_FILE:-}"
ready_after="${FIXTURE_READY_AFTER:-0}"
if [ -n "$ready_file" ]; then
	rm -f "$ready_file"
fi
echo "started pid=$$ cwd=$(pwd)"
n=0
while :; do
	n=$((n + 1))
	echo "tick $n"
	if [ -n "$ready_file" ] && [ "$n" -eq "$ready_after" ]; then
		touch "$ready_file"
		echo "ready"
	fi
	if [ "$exit_after" -gt 0 ] && [ "$n" -ge "$exit_after" ]; then
		echo "exiting with $exit_code"
		exit "$exit_code"
	fi
	sleep "$interval"
done
