#!/usr/bin/env bash
# Deterministic fuzz-gate wrapper.
#
# The short CI fuzz gate exists to "catch panics and obvious crashes" in a fixed
# time budget. Deciding pass/fail on `go test -fuzz`'s raw exit code conflates two
# very different outcomes:
#
#   1. A real crash/hang — the engine writes the offending input to
#      testdata/fuzz/<target>/ and prints a panic / "Failing input written to ..."
#      / "test timed out". This MUST fail the build.
#   2. The fuzzing coordinator's own shutdown deadline — under CI-runner
#      contention a worker RPC can miss the coordinator's context deadline after
#      the fuzztime elapses, so `go test` exits non-zero with a bare
#      "context deadline exceeded" and NO reproducer written. This is a known
#      non-deterministic harness condition, not a code defect.
#
# RCA (2026-07-07): FuzzIsValidCronExpression failed CI with "context deadline
# exceeded" at 482 execs/sec (collapsed from ~6900/sec = runner contention) on a
# package UNCHANGED in the release, that had passed on develop minutes earlier and
# reproduced clean locally at ~58,000 execs/sec over 3.4M execs. Case 2.
#
# This wrapper fails on case 1 (any reproducer / panic / timeout) and only
# tolerates a bare case-2 "context deadline exceeded" with no reproducer. It never
# masks a real crash: those always write a reproducer and/or panic, which we detect
# independently of the coordinator shutdown race.
set -uo pipefail

target="${1:?usage: ci-fuzz.sh <FuzzTarget> <package> [fuzztime]}"
pkg="${2:?usage: ci-fuzz.sh <FuzzTarget> <package> [fuzztime]}"
fuzztime="${3:-10s}"

pkgdir="${pkg#./}"; pkgdir="${pkgdir%/}"
crasher_dir="${pkgdir}/testdata/fuzz/${target}"

# Snapshot the pre-run corpus so only NEW files count as discovered crashers.
before="$(ls -1 "${crasher_dir}" 2>/dev/null | sort)"

out="$(mktemp)"
go test -run='^$' -fuzz="${target}" -fuzztime="${fuzztime}" "${pkg}" 2>&1 | tee "${out}"
code="${PIPESTATUS[0]}"

if [ "${code}" -eq 0 ]; then
  echo "::notice::fuzz ${target}: clean over ${fuzztime}"
  exit 0
fi

after="$(ls -1 "${crasher_dir}" 2>/dev/null | sort)"
new_crashers="$(comm -13 <(printf '%s\n' "${before}") <(printf '%s\n' "${after}") | sed '/^$/d')"

# Case 1: a real crash or hang. Always fail.
if [ -n "${new_crashers}" ] || grep -qE 'panic:|Failing input written to|test timed out' "${out}"; then
  echo "::error::fuzz ${target}: crash/hang found — reproducer written, see log above" >&2
  exit 1
fi

# Case 2: only the coordinator's shutdown deadline under load, no reproducer.
if grep -qE 'context deadline exceeded' "${out}"; then
  echo "::warning::fuzz ${target}: no crash found in ${fuzztime}; tolerating Go fuzzing shutdown 'context deadline exceeded' (transient CI-runner contention, no reproducer written)"
  exit 0
fi

# Anything else is an unrecognized failure — fail loud rather than guess.
echo "::error::fuzz ${target}: failed (exit ${code}) with no recognized transient signature" >&2
exit "${code}"
