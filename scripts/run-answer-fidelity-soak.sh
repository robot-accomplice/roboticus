#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────
# run-answer-fidelity-soak.sh — Answer-fidelity INVERSE soak for Roboticus
#
# A normal behavioral soak varies the prompt and checks the answer, so it
# measures the MODEL. This INVERTS it: it fixes a battery of known-correct
# answers and drives them through the real post-generation framework seams,
# asserting the framework preserves them. That isolates the answer-fidelity
# defect class (the framework discards / corrupts / degrades a correct model
# answer — an identified v1.2.0 defect class) from model quality.
#
# It is deterministic and free: no model or cloud round-trip, so it never burns
# provider tokens and can run anywhere (including CI). It covers the four known
# degradation modes at their real seams:
#   - compaction-corruption  (compaction.Engine.Compact -> consumeDigest)
#   - raw-tool-noise         (Loop.finalizeContent)
#   - persist-drop           (persistAssistantMessage under a cancelled context)
#   - guard-overwrite        (DefaultGuardChain on correct answers)
#
# A build-tagged `soak` test that SKIPs or fails to run is treated as a FAILURE
# (the soak did not actually exercise the seam), matching run-embedder-soak.sh.
#
# Usage:
#   bash scripts/run-answer-fidelity-soak.sh
# ─────────────────────────────────────────────────────────────────
set -euo pipefail

# Each entry: "Package=TestName".
SOAK_TESTS=(
  "./internal/agent/=TestAnswerFidelitySoak_CompactionPreservesCorrectAnswer"
  "./internal/agent/=TestAnswerFidelitySoak_FinalizePreservesCorrectAnswer"
  "./internal/pipeline/=TestAnswerFidelitySoak_PersistSurvivesCancelledContext"
  "./internal/pipeline/=TestAnswerFidelitySoak_GuardsDoNotOverwriteCorrectAnswers"
)

echo "Answer-fidelity inverse soak starting (deterministic, no model/cloud)"

soak_log="$(mktemp)"
trap 'rm -f "${soak_log}"' EXIT

echo ""
echo "1) Running answer-fidelity inverse soaks (-tags soak)"
set +e
go test -tags soak -count=1 -v -run '^TestAnswerFidelitySoak_' \
  ./internal/agent/ ./internal/pipeline/ >"${soak_log}" 2>&1
go_exit=$?
set -e
cat "${soak_log}"

# ── Surface the per-seam scorecard (quantitative) ────────────────
echo ""
echo "2) Fidelity scorecard"
grep -E "ANSWER-FIDELITY-SOAK" "${soak_log}" || true

# ── Verify every target actually PASSED (SKIP / no-run is a failure) ─
echo ""
echo "3) Verdict"
failed=0
for entry in "${SOAK_TESTS[@]}"; do
  tc="${entry#*=}"
  if grep -qE -- "--- FAIL: ${tc}\b" "${soak_log}"; then
    echo "  FAIL  ${tc} (failed)"
    failed=1
  elif grep -qE -- "--- SKIP: ${tc}\b" "${soak_log}"; then
    echo "  FAIL  ${tc} (SKIPPED — seam not exercised)"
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
  echo "ANSWER-FIDELITY SOAK: FAIL (go_exit=${go_exit})"
  exit 1
fi
echo ""
echo "ANSWER-FIDELITY SOAK: PASS — all ${#SOAK_TESTS[@]} seams preserved correct answers"
