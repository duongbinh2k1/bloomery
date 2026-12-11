#!/usr/bin/env bash
# Turns the failing lines of a CI log into GitHub error annotations, which
# are readable through the public API without signing in. Usage:
#   annotate-failures.sh LOG
set -euo pipefail
log=${1:?log file}
[ -f "$log" ] || exit 0
# Lines worth reading: test failures, panics, compiler and make errors,
# plus two lines of context after each.
grep -v 'go: downloading' "$log" \
  | grep -n -A2 -E -- '--- FAIL|^FAIL|panic:|fatal error:|DATA RACE|\.go:[0-9]+:[0-9]*:? |^make: \*\*\*|^go: |[Ee]rror:' \
  | grep -v -E '^--$|go: downloading' | head -120 > /tmp/annotate.txt || true
[ -s /tmp/annotate.txt ] || tail -n 30 "$log" > /tmp/annotate.txt
# GitHub keeps at most 10 error annotations per step: send 12-line chunks.
split -l 12 /tmp/annotate.txt /tmp/annotate.part.
n=0
for f in /tmp/annotate.part.*; do
  n=$((n + 1)); [ "$n" -le 10 ] || break
  body=$(sed -e 's/%/%25/g' "$f" | awk 'BEGIN{ORS="%0A"} {print}')
  echo "::error title=${GITHUB_JOB:-ci} log ${n}::${body}"
done
