#!/bin/bash
# Run golangci-lint, but only on the version CI runs.
#
# The Lint job is the gate every later CI job depends on, so a local run on a DIFFERENT linter
# build is worse than no run: it reports findings CI will not report, or misses findings CI will.
# v2.15.0 reported 3 errcheck issues on this tree that v2.14.0 did not; v2.16.0 reported 9 more.
#
# The version is READ from .github/workflows/ci.yml, never written here, so the workflow stays the
# single source of truth and this check cannot drift from it. CI runs "latest", which this script
# resolves to the newest release tag with `go list`. With no network it says so and lints with
# what is installed, because then it cannot know what CI will run.
#
# This runs in the CURRENT directory and does not cd to its own repo root. local-ci.sh can check a
# worktree other than the one holding this script, and cd-ing here would read that other tree's
# version but lint this one.
set -uo pipefail
if [ ! -f .github/workflows/ci.yml ]; then
  echo "run this from a worktree root: no .github/workflows/ci.yml in $PWD" >&2
  exit 1
fi

want=$(sed -n '/golangci-lint-action/,/^ *- /p' .github/workflows/ci.yml |
       sed -En 's/^ *version: *(latest|v?[0-9][0-9.]*).*/\1/p' | head -1)
want=${want#v}
if [ -z "$want" ]; then
  echo "cannot read the golangci-lint version from .github/workflows/ci.yml" >&2
  exit 1
fi

have=$(golangci-lint --version 2>/dev/null | sed -n 's/.*has version \([0-9][0-9.]*\).*/\1/p')
if [ "$want" = latest ]; then
  if newest=$(go list -m -f '{{.Version}}' github.com/golangci/golangci-lint/v2@latest 2>/dev/null); then
    want=${newest#v}
  else
    echo "cannot resolve the newest golangci-lint release (no network?); linting with ${have:-nothing}" >&2
    want=$have
  fi
fi
if [ "$have" != "$want" ]; then
  echo "golangci-lint is ${have:-not installed}, CI runs $want" >&2
  echo "install it: go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v$want" >&2
  exit 1
fi

exec golangci-lint run --timeout 10m "$@"
