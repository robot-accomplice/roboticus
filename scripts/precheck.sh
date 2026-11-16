#!/usr/bin/env bash
# Fast pre-batch check. Runs the generators and the cheap guards, in about a minute.
#
# Why this exists: the repo has three generated artifacts, each guarded by a byte-diff
# drift test inside the main test suite. When one goes stale, the thing that tells you
# is `go test -race ./...`, half an hour into a full local-ci run. The information was
# available in seconds. This recipe collects it in seconds.
#
# Usage: bash scripts/precheck.sh [worktree]
set -uo pipefail
self=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd) || exit 1
cd "${1:-$self/..}" || exit 1
# shellcheck source=scripts/ci-common.sh
. "$self/ci-common.sh"
ci_strip_python_shim

work=$(mktemp -d) || exit 1
keep=${PRECHECK_LOG_DIR:-${TMPDIR:-/tmp}/precheck-$(date +%Y%m%d-%H%M%S)-$$}
mkdir -p "$keep"
trap 'rm -rf "$work"' EXIT

fail=0

# The generated artifacts, and the drift test that fails when one is stale.
#   docs/CONFIG.md                      TestConfigDocIsNotStale
#   internal/productknowledge/embedded  TestEmbeddedPackMatchesManifest
#   docs/release-runbook.md             TestReleaseRunbookIsNotStale
generated=(docs/CONFIG.md internal/productknowledge/embedded docs/release-runbook.md)

# Record what the tree looked like before the generators ran, so the staleness report
# names only the files THIS run changed, not whatever was already uncommitted.
before=$(git status --porcelain -- "${generated[@]}" 2>/dev/null)

# ORDER MATTERS. gen-embedded-pack copies docs/CONFIG.md into the embedded pack, so the
# config doc must be regenerated FIRST. Run them the other way round and the pack embeds
# the stale copy, the config-doc gate goes green, and the pack gate goes red instead.
step "generate: config doc"     go run ./cmd/gen-config-doc -write
step "generate: embedded pack"  bash scripts/gen-embedded-pack.sh
step "generate: release runbook" uv run python scripts/release_gates.py --emit-runbook

# The generators write in place, so a changed file IS the staleness the drift tests
# catch. Report it as a failure and leave the regenerated content in the tree: the fix
# is to commit it, and it is already written.
after=$(git status --porcelain -- "${generated[@]}" 2>/dev/null)
if [ "$before" != "$after" ]; then
  echo "::: drift: generated artifacts were stale"
  echo "    FAIL  the generators changed these files; commit them:"
  git status --porcelain -- "${generated[@]}" | sed 's/^/      /'
  fail=1
else
  echo "::: drift: generated artifacts"
  echo "    PASS  drift: generated artifacts"
fi

step "lint: gofmt"             bash -c 'test -z "$(gofmt -l $(git ls-files "*.go"))" || { echo "unformatted:"; gofmt -l $(git ls-files "*.go"); exit 1; }'
step "build: all packages"     go build ./...
step "lint: go vet"            go vet ./...
step "lint: test-sleeps guard" bash scripts/check-test-sleeps.sh
step "lint: soak guards"       bash scripts/run-soak-guards.sh
step "lint: release-gate parity" python3 scripts/release_gates.py --parity

echo
if [ "$fail" -eq 0 ]; then
  echo "PRECHECK: ALL PASS"
else
  echo "PRECHECK: FAILURES ABOVE  (logs: $keep)"
fi
exit "$fail"
