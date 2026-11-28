#!/bin/sh
# Managed by build-pipelines. Fails when go.mod or go.sum are not tidy. Writes nothing.
# Exit: 0 tidy, 1 not tidy (a diff is printed), 2 go mod tidy could not run.
set -u
if out=$(go mod tidy -diff 2>&1); then
  echo "go.mod and go.sum are tidy"
  exit 0
fi
echo "$out"
if echo "$out" | grep -q '^--- '; then
  echo "go.mod/go.sum are not tidy: run 'go mod tidy'"
  exit 1
fi
exit 2
