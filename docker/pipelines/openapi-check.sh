#!/bin/sh
# Fails when api/openapi.yaml does not match the handlers. Writes nothing.
# Exit: 0 matches, 1 stale, 2 the check could not run.
set -u
out=$(go test ./cmd/api -count=1 -run '^TestOpenAPIDocumentMatchesTheHandlers$' 2>&1)
status=$?
printf '%s\n' "$out"
if [ "$status" -eq 0 ]; then
  echo "api/openapi.yaml matches the handlers"
  exit 0
fi
if printf '%s\n' "$out" | grep -q 'api/openapi.yaml is stale'; then
  echo "api/openapi.yaml is stale: run 'make openapi'"
  exit 1
fi
exit 2
