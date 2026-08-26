#!/usr/bin/env bash
# ci-genuine-run.sh — the single source of the "heavy jobs genuinely ran" rule.
#
# A ci.yml run can conclude `success` while its heavy matrix was SKIPPED: the
# develop->main promotion guard (and the main-push tree-reuse gate this script
# enables) skip Lint/Test/Build/etc via their `if:`, and a workflow whose every
# job is skipped or successful still records conclusion=success. Reusing such a
# run as CI evidence would cite a run that TESTED NOTHING — a false green.
#
# This script is the one place that decides whether a run's heavy jobs genuinely
# executed. Both reuse filters call it:
#   - the main-push tree-reuse gate in .github/workflows/ci.yml, and
#   - the release preflight candidate builder in .github/workflows/release.yml,
# so the honest-evidence rule can never drift between them (DRY).
#
# Usage:
#   ci-genuine-run.sh < run-jobs.json
# where stdin is the `gh run view <id> --json jobs` payload (an object with a
# `.jobs` array of {name, conclusion}). Exits 0 iff every required heavy job is
# present with conclusion=success; exits 1 otherwise (including malformed input,
# missing jobs, or any heavy job skipped/failed). Fail-safe: any uncertainty
# means "not genuine", so the caller runs the full matrix rather than reuse.
set -euo pipefail

# The heavy jobs whose execution defines a genuine CI run. These are the matrix
# job NAMES as they appear in `gh run view --json jobs` (job `name:` values, with
# the matrix os interpolated for Test). Kept in lockstep with ci.yml's heavy
# jobs and release.yml's required-job list.
REQUIRED_JOBS=(
  "Lint"
  "Test (ubuntu-latest, db)"
  "Test (ubuntu-latest, rest-1)"
  "Test (ubuntu-latest, rest-2)"
  "Test (macos-latest)"
  "Test (windows-latest)"
  "Integration (Smoke)"
  "Fuzz Crash Gate"
  "Soak + Extended Fuzz"
  "Architecture"
  "Build"
  "Security (govulncheck)"
)

jobs_json="$(cat)"
[ -n "${jobs_json}" ] || exit 1

for job in "${REQUIRED_JOBS[@]}"; do
  # Count this job's successful conclusions. A skipped/failed/missing heavy job
  # yields 0 and disqualifies the run.
  matched="$(printf '%s' "${jobs_json}" \
    | jq --arg n "${job}" '[.jobs[]? | select(.name == $n and .conclusion == "success")] | length' \
    2>/dev/null || echo 0)"
  if [ -z "${matched}" ] || [ "${matched}" -lt 1 ] 2>/dev/null; then
    exit 1
  fi
done

exit 0
