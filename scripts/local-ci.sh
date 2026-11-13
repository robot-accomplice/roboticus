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

# Drop developer PATH shims that wrap python3. A shim that intercepts bare `python3` and
# demands `uv run python3` makes CI-passing code fail here: the release-gate parity check and
# the behavior-soak verifier both invoke `python3` the way CI does, and the shim exits 1 before
# they run. The failures read as code defects and are not. CI has no shim, so neither do we.
if python3 --version >/dev/null 2>&1; then :; else
  clean=$(echo "$PATH" | tr ':' '\n' | grep -v '/\.claude/plugins/' | paste -sd: -)
  if PATH="$clean" python3 --version >/dev/null 2>&1; then
    echo "note: removed a plugin PATH shim that was intercepting python3"
    export PATH="$clean"
  fi
fi

# One run at a time on this machine. Two concurrent runs share the CPU, and the race suites then
# hit their timeouts (internal/db reached its 45m limit under load). A second run waits here.
# mkdir is atomic and macOS has no flock. A lock whose holder PID is dead is stale: take it over.
lock="${KOPOS_LOCAL_CI_LOCK:-/tmp/kopos-local-ci.lock}"
until mkdir "$lock" 2>/dev/null; do
  holder=$(cat "$lock/pid" 2>/dev/null)
  if [ -n "$holder" ] && ! kill -0 "$holder" 2>/dev/null; then
    echo "note: removing stale lock $lock (PID $holder is not running)"
    rm -rf "$lock"
    continue
  fi
  echo "waiting: local CI PID ${holder:-unknown} holds $lock ($(date +%H:%M:%S))"
  sleep "${KOPOS_LOCAL_CI_LOCK_POLL:-30}"
done
echo $$ >"$lock/pid"

# Per-run scratch, so one run's output and binaries never overwrite another's (for example a
# run with its own KOPOS_LOCAL_CI_LOCK).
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
step() {
  local name="$1"; shift
  echo "::: $name"
  if "$@" >"$work/step.out" 2>&1; then
    echo "    PASS  $name"
  else
    echo "    FAIL  $name"
    # Keep the whole thing first: the diagnosis must not depend on what the
    # console shows.
    local slug log
    slug=$(echo "$name" | tr -c 'A-Za-z0-9' '-')
    log="$keep/$slug.log"
    cp "$work/step.out" "$log"
    # Surface the failure lines themselves, not just the tail. `go test ./...`
    # names the failing package on a FAIL line that the tail can miss.
    echo "      --- failure lines ---"
    grep -E '^(FAIL|---? FAIL|ok +[^ ]+ +\[build failed\])|^[[:space:]]*--- FAIL' "$log" |
      head -40 | sed 's/^/      /'
    echo "      --- last 40 lines ---"
    tail -40 "$log" | sed 's/^/      /'
    echo "      full output: $log"
    fail=1
  fi
}
step "lint: go vet"            go vet ./...
step "lint: test-sleeps guard" bash scripts/check-test-sleeps.sh
step "lint: soak guards"       bash scripts/run-soak-guards.sh
step "lint: release-gate parity" python3 scripts/release_gates.py --parity
# Same version guard the `just lint` recipe uses, so the two entry points cannot disagree.
step "lint: golangci-lint"     bash "$self/golangci-pin.sh"
# Same split as ci.yml: internal/db runs alone with 45m, everything else with 30m.
# One combined ./... run applied 30m to db and timed it out (see ci.yml db shard note).
step "test: race, all packages except internal/db" \
  bash -c "go test -race -timeout 30m \$(go list ./... | grep -v '^kopos/internal/db')"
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
step "build: linux/amd64" env CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o "$work/kopos-linux-amd64" .
for t in linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
  step "cross-compile: $t" env CGO_ENABLED=0 GOOS="${t%%/*}" GOARCH="${t#*/}" go build -trimpath -o "$work/kopos-xc" .
done
step "build: host + binary runs" bash -c "go build -trimpath -o '$work/kopos-host' . && '$work/kopos-host' version"
step "security: govulncheck"   govulncheck ./...
echo
if [ "$fail" -eq 0 ]; then echo "LOCAL CI: ALL PASS"; else echo "LOCAL CI: FAILURES ABOVE"; fi
exit "$fail"
