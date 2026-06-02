#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────
# run-embedder-soak.sh — Real-embedder behavioral soak for Roboticus
#
# The behavioral-correction guards depend on a working semantic embedder.
# Their soaks (TestGuardEmbedderSoak, the guard-margin gates, the pending-action
# divergence calibration) are build-tagged `soak` and SKIP when Ollama is
# unreachable — so they never run in CI (no local embedder) and a plain
# `go test -tags soak` exits 0 with everything skipped, a false green.
#
# This runner closes that gap: it requires a reachable semantic embedder and
# treats a SKIP (embedder not actually exercised) as a FAILURE, so an embedder
# regression or a host that lost Ollama is caught instead of silently passing.
# Intended to run on a host with the embedder provisioned (`roboticus models
# provision-embedder`), on a schedule — NOT in CI.
#
# Usage:
#   bash scripts/run-embedder-soak.sh
#   OLLAMA_URL=http://127.0.0.1:11434 EMBED_MODEL=nomic-embed-text bash scripts/run-embedder-soak.sh
# ─────────────────────────────────────────────────────────────────
set -euo pipefail

OLLAMA_URL="${OLLAMA_URL:-http://127.0.0.1:11434}"
EMBED_MODEL="${EMBED_MODEL:-nomic-embed-text}"

# The embedder-dependent soaks that must actually run (not skip).
SOAK_TESTS=(
  TestGuardEmbedderSoak
  TestPendingActionTopicDivergenceSoak
  TestGuardSemanticBenignNoFalsePositive
  TestFinancialGuardGroundingGate
)

echo "Embedder soak starting (embedder=${OLLAMA_URL}, model=${EMBED_MODEL})"

# ── Preflight: fail loud if no semantic embedder ─────────────────
echo ""
echo "1) Preflight: semantic embedder reachability"
if ! tags="$(curl -fsS --max-time 5 "${OLLAMA_URL}/api/tags" 2>/dev/null)"; then
  echo "FAIL: embedder unreachable at ${OLLAMA_URL}." >&2
  echo "      Start Ollama and run: roboticus models provision-embedder" >&2
  exit 1
fi
if ! printf '%s' "${tags}" | grep -q "${EMBED_MODEL}"; then
  echo "FAIL: embedder model ${EMBED_MODEL} not installed at ${OLLAMA_URL}." >&2
  echo "      Provision it: roboticus models provision-embedder" >&2
  exit 1
fi
echo "  - ${EMBED_MODEL} reachable"

# ── Run the soaks and capture output ─────────────────────────────
echo ""
echo "2) Running embedder-dependent soaks (-tags soak)"
run_re="$(IFS='|'; echo "${SOAK_TESTS[*]}")"
soak_log="$(mktemp)"
trap 'rm -f "${soak_log}"' EXIT
set +e
go test -tags soak -count=1 -v -run "^(${run_re})$" ./internal/pipeline/ >"${soak_log}" 2>&1
go_exit=$?
set -e
cat "${soak_log}"

# ── Verify every target actually PASSED (a SKIP is a failure here) ─
echo ""
echo "3) Verdict"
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

if [ "${failed}" -ne 0 ] || [ "${go_exit}" -ne 0 ]; then
  echo ""
  echo "EMBEDDER SOAK: FAIL (go_exit=${go_exit})"
  exit 1
fi
echo ""
echo "EMBEDDER SOAK: PASS — all ${#SOAK_TESTS[@]} soaks exercised the real embedder"
