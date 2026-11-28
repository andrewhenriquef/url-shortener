#!/bin/sh
# Managed by build-pipelines. Fails when line coverage is below the minimum.
# Usage: coverage-gate.sh <simplecov|go|istanbul|coveragepy> <report> <minimum>
# Exit: 0 at or above the minimum, 1 below it, 2 when the report cannot be read or is stale.
# PIPELINES_SINCE (epoch seconds, optional): the report must be newer, so a crashed test run
# cannot pass on an old report. run-pipelines sets it; 0 or unset skips the check.
# No `set -e`: a failed read must exit 2 below, never 1.
set -u
kind=$1 report=$2 min=$3
[ -f "$report" ] || { echo "coverage report not found: $report (run the test check first)" >&2; exit 2; }
since=${PIPELINES_SINCE:-0}
if [ "$since" -gt 0 ] && [ "$(stat -c %Y "$report")" -lt "$since" ]; then
  echo "coverage report is older than this run: $report (the test check did not write it)" >&2; exit 2
fi
case $kind in
  simplecov)  pct=$(ruby -rjson -e 'r = JSON.parse(File.read(ARGV[0]))["result"]; puts r["line"] || r["covered_percent"]' "$report") ;;
  go)         pct=$(go tool cover -func="$report" | awk '/^total:/ { sub(/%/, "", $3); print $3 }') ;;
  istanbul)   pct=$(node -e 'console.log(require(require("path").resolve(process.argv[1])).total.lines.pct)' "$report") ;;
  coveragepy) pct=$(python -c 'import json, sys; print(json.load(open(sys.argv[1]))["totals"]["percent_covered"])' "$report") ;;
  *) echo "unknown report kind: $kind" >&2; exit 2 ;;
esac
[ -n "$pct" ] || { echo "no line coverage in $report" >&2; exit 2; }
echo "line coverage: ${pct}% (minimum ${min}%)"
awk -v p="$pct" -v m="$min" 'BEGIN { exit !(p + 0 >= m + 0) }' || { echo "coverage ${pct}% is below the minimum ${min}%"; exit 1; }
