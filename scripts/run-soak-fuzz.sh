#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────
# run-soak-fuzz.sh — Deterministic soak + bounded fuzzing for Roboticus
#
# Runs specific test cases in a loop to surface flaky behavior,
# then exercises Go's native fuzzer on security-critical inputs.
#
# Usage:
#   bash scripts/run-soak-fuzz.sh
#   SOAK_ROUNDS=10 FUZZ_SECONDS=60 bash scripts/run-soak-fuzz.sh
# ─────────────────────────────────────────────────────────────────
set -euo pipefail

SOAK_ROUNDS="${SOAK_ROUNDS:-5}"
FUZZ_SECONDS="${FUZZ_SECONDS:-45}"

echo "Soak/fuzz run starting (rounds=${SOAK_ROUNDS}, fuzz_seconds=${FUZZ_SECONDS})"

# ── Stage 1: Deterministic soak loops ────────────────────────────
echo ""
echo "1) Deterministic soak loops"
for i in $(seq 1 "$SOAK_ROUNDS"); do
  echo "  - soak round ${i}/${SOAK_ROUNDS}"
  go test -run TestArchitecture ./internal/api/
  go test -run '^TestSmoke_' -timeout 120s .
done

# ── Stage 2: Bounded fuzz targets ────────────────────────────────
echo ""
echo "2) Bounded fuzz targets (${FUZZ_SECONDS}s per target)"

FUZZ_TARGETS=(
  "FuzzInjectionDetector_CheckInput:./internal/agent/"
  "FuzzInjectionDetector_Sanitize:./internal/agent/"
  "FuzzWebSourceFingerprint:./internal/agent/tools/"
  "FuzzWebEvidenceSummaryLineNeverLeaksMarkup:./internal/pipeline/"
  "FuzzTelegramFormatter:./internal/channel/"
  "FuzzSignalFormatter:./internal/channel/"
  "FuzzWhatsAppFormatter:./internal/channel/"
  "FuzzValidateE164:./internal/channel/"
  "FuzzIsValidCronExpression:./internal/schedule/"
  "FuzzMatchesCron:./internal/schedule/"
)

# Route through the deterministic fuzz-gate wrapper (scripts/ci-fuzz.sh) so a bare
# "context deadline exceeded" from the fuzzing coordinator's shutdown race under
# CI-runner contention is tolerated, while real crashers/panics still fail. Without
# it, the raw `go test -fuzz` here flaked this job on an unchanged tree (v1.4.4 main,
# FuzzTelegramFormatter, 2026-07-09). Same guard the fast Fuzz job uses -> one
# wrapper for all CI fuzzing (DRY).
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
for target_spec in "${FUZZ_TARGETS[@]}"; do
  IFS=: read -r target pkg <<< "$target_spec"
  echo "  - fuzzing ${target} in ${pkg} for ${FUZZ_SECONDS}s"
  bash "${SCRIPT_DIR}/ci-fuzz.sh" "${target}" "${pkg}" "${FUZZ_SECONDS}s"
done

echo ""
echo "Soak/fuzz battery PASSED"
