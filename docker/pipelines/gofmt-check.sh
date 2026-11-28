#!/bin/sh
# Managed by build-pipelines. Fails when gofmt would change a file. Writes nothing.
# Usage: gofmt-check.sh <path>...
# Exit: 0 all formatted, 1 files need formatting, 2 gofmt could not run or parse a file.
set -u
[ "$#" -gt 0 ] || { echo "usage: gofmt-check.sh <path>..." >&2; exit 2; }
out=$(gofmt -l "$@" 2>&1) || { echo "$out" >&2; exit 2; }
count=$(find "$@" -name '*.go' -type f | wc -l)
if [ -n "$out" ]; then
  echo "$out"
  echo "gofmt: $(echo "$out" | wc -l) of $count files need formatting"
  exit 1
fi
echo "gofmt: $count files formatted"
