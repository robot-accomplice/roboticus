#!/usr/bin/env bash
# Run the soak-harness grading guards.
#
# ONE implementation, called by the justfile, ci.yml and scripts/release_gates.py. It was
# three copies of the same loop, which is how the justfile and ci.yml drift apart: each copy
# is a place the marker logic can be forgotten.
#
# A guard marked `# soak-guard-scope: operator-host` validates the machine that will RUN the
# soak (fixture roots under $HOME/code, macOS-style /Users paths). It is meaningless on a CI
# runner, where it fails and takes every job that needs `lint` with it. Skips are ANNOUNCED,
# never silent, and the marker lives in the guard so a new host-dependent one declares itself.
set -euo pipefail
cd "$(dirname "$0")/.."

PY=${PYTHON:-}
if [[ -z "$PY" ]]; then
    if [[ -n "${CI:-}" ]]; then PY="python3"; else PY="uv run python"; fi
fi

failed=0
for f in scripts/test_soak_*.py; do
    if grep -q '^# soak-guard-scope: operator-host' "$f" && [[ -n "${CI:-}" ]]; then
        printf '  %-52s SKIPPED (operator-host scope)\n' "$(basename "$f")"
        continue
    fi
    printf '  %-52s ' "$(basename "$f")"
    if out=$($PY "$f" 2>&1); then
        echo ok
    else
        echo FAIL
        echo "$out"
        failed=1
    fi
done
exit $failed
