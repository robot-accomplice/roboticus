#!/bin/bash
# Local equivalent of .github/workflows/ci.yml for one worktree.
# Covers every CI job that is a code check. Omits: the promotion-control and
# tree-reuse-gate jobs (CI bookkeeping, not code), and the Linux/Windows matrix
# legs (no host).
#
# Usage: bash scripts/local-ci.sh [worktree]
# The worktree defaults to the one holding this script, so a plain run checks
# the tree you are in. Pass a path to check a different worktree.
set -uo pipefail
# Resolve this script's own directory BEFORE the cd. The worktree under test supplies the repo
# scripts that CI runs, but the runner's own helpers come from here: a worktree checked with the
# optional argument may not have them yet.
self=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd) || exit 1
cd "${1:-$self/..}" || exit 1

# The PATH-shim strip and step() live in ci-common.sh, so this runner and scripts/precheck.sh
# cannot drift apart on either one.
# shellcheck source=scripts/ci-common.sh
. "$self/ci-common.sh"
ci_strip_python_shim

# One run at a time on this machine. Two concurrent runs share the CPU, and the race suites then
# hit their timeouts (internal/db reached its 45m limit under load). A second run waits here.
# mkdir is atomic and macOS has no flock. A lock whose holder PID is dead is stale: take it over.
lock="${ROBOTICUS_LOCAL_CI_LOCK:-/tmp/roboticus-local-ci.lock}"
until mkdir "$lock" 2>/dev/null; do
  holder=$(cat "$lock/pid" 2>/dev/null)
  if [ -n "$holder" ] && ! kill -0 "$holder" 2>/dev/null; then
    echo "note: removing stale lock $lock (PID $holder is not running)"
    rm -rf "$lock"
    continue
  fi
  echo "waiting: local CI PID ${holder:-unknown} holds $lock ($(date +%H:%M:%S))"
  sleep "${ROBOTICUS_LOCAL_CI_LOCK_POLL:-30}"
done
echo $$ >"$lock/pid"

# Per-run scratch, so one run's output and binaries never overwrite another's (for example a
# run with its own ROBOTICUS_LOCAL_CI_LOCK).
work=$(mktemp -d) || { rm -rf "$lock"; exit 1; }

# A failed step keeps its FULL output, in a directory that survives the run. The
# previous version kept tail -40 of a step inside $work and deleted $work on exit.
# `go test ./...` prints each package as it finishes, so a FAIL early in the list
# scrolls past 40 lines of trailing `ok` and the failing package name is lost. The
# run then reports a failure nobody can name, which is worse than no report.
# The default is OUTSIDE $work, because $work is deleted on exit and a log that
# dies with the run is the bug this block fixes.
keep=${LOCAL_CI_LOG_DIR:-${TMPDIR:-/tmp}/local-ci-$(date +%Y%m%d-%H%M%S)-$$}
mkdir -p "$keep"
echo "failed-step logs: $keep"
trap 'rm -rf "$work" "$lock"' EXIT

fail=0
step "lint: go vet"            go vet ./...
# Soak tests need a live embedder, so CI never runs them. Vet them so they still build.
step "lint: go vet (soak tag)"  go vet -tags soak ./...
step "lint: test-sleeps guard" bash scripts/check-test-sleeps.sh
# Local only: ci.yml does not run it, because the hosted runner has no magma binary.
step "lint: dead-code guard"   bash scripts/check-dead-code.sh
step "lint: soak guards"       bash scripts/run-soak-guards.sh
step "lint: release-gate parity" python3 scripts/release_gates.py --parity
# Same version guard the `just lint` recipe uses, so the two entry points cannot disagree.
step "lint: golangci-lint"     bash "$self/golangci-pin.sh"
# Same split as ci.yml: internal/db runs alone with 45m, everything else with 30m.
# One combined ./... run applied 30m to db and timed it out (see ci.yml db shard note).
step "test: race, all packages except internal/db" \
  bash -c "go test -race -timeout 30m \$(go list ./... | grep -v '^roboticus/internal/db')"
step "test: race, internal/db" go test -race -timeout 45m ./internal/db/...
step "integration: smoke"      go test -run '^TestSmoke_' -timeout 120s .
for f in "FuzzInjectionDetector_CheckInput ./internal/agent/" "FuzzInjectionDetector_Sanitize ./internal/agent/" \
         "FuzzTelegramFormatter ./internal/channel/" "FuzzSignalFormatter ./internal/channel/" \
         "FuzzWhatsAppFormatter ./internal/channel/" "FuzzValidateE164 ./internal/channel/" \
         "FuzzIsValidCronExpression ./internal/schedule/" "FuzzMatchesCron ./internal/schedule/"; do
  # shellcheck disable=SC2086
  step "fuzz: ${f%% *}" bash scripts/ci-fuzz.sh $f
done
step "soak + extended fuzz"    bash scripts/run-soak-fuzz.sh
step "architecture"            go test -run TestArchitecture ./internal/api/
# Dashboard browser tests need Chrome (docs/decisions/2026-12-16-dashboard-browser-tests.md).
# The vet step always runs, so the tagged file still builds on a host without Chrome.
step "lint: go vet (browser tag)" go vet -tags browser ./internal/api/
if [ -n "${ROBOTICUS_CHROME:-}" ] || [ -x "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" ] \
   || command -v google-chrome >/dev/null || command -v chromium >/dev/null || command -v chromium-browser >/dev/null; then
  step "browser: dashboard"    go test -tags browser -run '^TestBrowser_' -count=1 -timeout 10m ./internal/api/
else
  echo "    SKIP  browser: dashboard (no Chrome found; set ROBOTICUS_CHROME to its binary)"
fi
step "build: linux/amd64" env CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$work/roboticus-linux-amd64" .
for t in linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
  step "cross-compile: $t" env CGO_ENABLED=0 GOOS="${t%%/*}" GOARCH="${t#*/}" go build -trimpath -o "$work/roboticus-xc" .
done
step "build: host + binary runs" bash -c "go build -trimpath -o '$work/roboticus-host' . && '$work/roboticus-host' version"
step "security: govulncheck"   govulncheck ./...
echo
if [ "$fail" -eq 0 ]; then echo "LOCAL CI: ALL PASS"; else echo "LOCAL CI: FAILURES ABOVE"; fi
exit "$fail"
