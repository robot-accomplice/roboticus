#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────
# run-embedder-soak.sh — Bundled-embedder behavioral soak for Kopos
#
# The behavioral-correction guards depend on a working SEMANTIC embedder. Their
# soaks (TestGuardEmbedderSoak, the guard-margin gates, the pending-action
# divergence calibration) are build-tagged `soak` and SKIP when the embedder is
# unreachable — so a plain `go test -tags soak` exits 0 with everything skipped, a
# false green. This runner treats a SKIP as a FAILURE, so an embedder regression is
# caught.
#
# The embedder: `kopos models embedder-check --hold` runs the soaks with a validated
# bundled sidecar live. It uses the live one if there is one (a running daemon's),
# else it starts the provisioned one and stops it afterwards, and it hands the port
# to the tests in KOPOS_EMBEDDER_PORT. This runner used to boot an isolated daemon of
# its own on the fixed sidecar port and refuse to run beside a live one, while the
# embedder-reachability gate needed a live one: the local gate phase could not pass
# with a daemon up or with one down.
#
# Ollama-free by design: kopos has NO Ollama dependency, so neither does its
# embedder gate. A missing runtime or model fails loud; nothing is downloaded.
#
# Usage:
#   bash scripts/run-embedder-soak.sh
#   EMBEDDER_SOAK_CONFIG=~/.kopos-dev/kopos.toml bash scripts/run-embedder-soak.sh   # another instance's embedder
#   KOPOS_EMBEDDER_PORT=11535 bash scripts/run-embedder-soak.sh                     # another sidecar port
# ─────────────────────────────────────────────────────────────────
set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
# Working dirs live under ~/kopos-tests, never /tmp or TMPDIR: /tmp has a cleanup policy of
# its own and it took a release-gate failure's evidence on 2026-08-14 and again on 2026-08-19.
SOAK_WORK_ROOT="${SOAK_WORK_DIR:-$HOME/kopos-tests/work}"
mkdir -p "$SOAK_WORK_ROOT"
CONFIG_ARGS=()
[ -n "${EMBEDDER_SOAK_CONFIG:-}" ] && CONFIG_ARGS=(--config "$EMBEDDER_SOAK_CONFIG")

# The embedder-dependent soaks that must actually run (not skip).
SOAK_TESTS=(
  TestGuardEmbedderSoak
  TestPendingActionTopicDivergenceSoak
  TestGuardSemanticBenignNoFalsePositive
  TestFinancialGuardGroundingGate
  # The turn classifier's calibrated thresholds, measured on the shipped embedder. They used to probe
  # an Ollama the product does not depend on, so they skipped on every run; the scheduling head's
  # threshold had drifted (a live-web turn and two discussion turns crossed it).
  TestTurnTopicShiftCalibrationSoak
  TestTurnIntentCalibrationSoak
  TestTurnSchedulingVsWebCalibrationSoak
  TestTurnClassifierCalibrationSoak
  # The product-knowledge grounding gate's threshold (internal/productknowledge): it decides whether a
  # documentation passage goes into a turn's prompt, so a drift either starves the 3B of facts it
  # needs or pushes documentation into turns that did not ask for it.
  TestProductKnowledgeGroundingCalibrationSoak
)

fail() { echo ""; echo "EMBEDDER SOAK: FAIL — $1" >&2; exit 1; }

echo "Embedder soak (bundled llama.cpp embedder, no Ollama)"

# ── 1) Build the embedder-check that runs the soaks ──────────────
echo ""
echo "1) Build"
BIN="$SOAK_WORK_ROOT/kopos-embedder-soak-bin"
go build -o "$BIN" "$REPO_ROOT" || fail "go build failed"
echo "  - built $BIN"

# ── 2+3) Run the soaks with a validated embedder live ────────────
echo ""
echo "2) Running embedder-dependent soaks (-tags soak) with the bundled embedder live"
run_re="$(IFS='|'; echo "${SOAK_TESTS[*]}")"
soak_log="$(mktemp)"
(cd "$REPO_ROOT" && "$BIN" "${CONFIG_ARGS[@]+"${CONFIG_ARGS[@]}"}" models embedder-check --hold -- \
  go test -tags soak -count=1 -v -run "^(${run_re})$" ./internal/pipeline/ ./internal/productknowledge/) >"${soak_log}" 2>&1
go_exit=$?
cat "${soak_log}"

# ── 4) Verdict (a SKIP is a FAILURE here) ────────────────────────
echo ""
echo "4) Verdict"
failed=0
for tc in "${SOAK_TESTS[@]}"; do
  if grep -qE -- "--- FAIL: ${tc}\b" "${soak_log}"; then
    echo "  FAIL  ${tc} (failed)"
    failed=1
  elif grep -qE -- "--- SKIP: ${tc}\b" "${soak_log}"; then
    echo "  FAIL  ${tc} (SKIPPED — embedder not exercised)"
    failed=1
  elif grep -qE -- "--- PASS: ${tc}\b" "${soak_log}"; then
    echo "  PASS  ${tc}"
  else
    echo "  FAIL  ${tc} (did not run)"
    failed=1
  fi
done
rm -f "${soak_log}"

if [ "${failed}" -ne 0 ] || [ "${go_exit}" -ne 0 ]; then
  fail "go_exit=${go_exit}"
fi
echo ""
echo "EMBEDDER SOAK: PASS — all ${#SOAK_TESTS[@]} soaks exercised the bundled embedder (no Ollama)"
