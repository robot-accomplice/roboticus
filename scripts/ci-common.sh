#!/usr/bin/env bash
# Shared helpers for the CI entry points (scripts/local-ci.sh, scripts/precheck.sh).
# Sourced, never executed. The caller sets $work (a scratch dir) and $keep (a dir
# that survives the run) before sourcing, and reads $fail afterwards.

# Drop developer PATH shims that wrap python3. A shim that intercepts bare `python3` and
# demands `uv run python3` makes CI-passing code fail here: the release-gate parity check and
# the behavior-soak verifier both invoke `python3` the way CI does, and the shim exits 1 before
# they run. The failures read as code defects and are not. CI has no shim, so neither do we.
ci_strip_python_shim() {
  if python3 --version >/dev/null 2>&1; then return 0; fi
  local clean
  clean=$(echo "$PATH" | tr ':' '\n' | grep -v '/\.claude/plugins/' | paste -sd: -)
  if PATH="$clean" python3 --version >/dev/null 2>&1; then
    echo "note: removed a plugin PATH shim that was intercepting python3"
    export PATH="$clean"
  fi
}

# step NAME CMD... runs one check, reports PASS/FAIL, and on failure keeps the step's
# FULL output in $keep. Keeping it is the point: `go test ./...` prints one line per
# package, so a FAIL early in the list scrolls past any fixed-size tail, and a runner
# that shows only the tail reports a failure nobody can name.
step() {
  local name="$1"; shift
  echo "::: $name"
  if "$@" >"$work/step.out" 2>&1; then
    echo "    PASS  $name"
    return 0
  fi
  echo "    FAIL  $name"
  local slug log
  slug=$(echo "$name" | tr -c 'A-Za-z0-9' '-')
  log="$keep/$slug.log"
  cp "$work/step.out" "$log"
  # The failure lines come before the tail, so the failing package name shows
  # whatever the output length.
  echo "      --- failure lines ---"
  grep -E '^(FAIL|--- FAIL)|\[build failed\]|^[[:space:]]*--- FAIL' "$log" |
    head -40 | sed 's/^/      /'
  echo "      --- last 40 lines ---"
  tail -40 "$log" | sed 's/^/      /'
  echo "      full output: $log"
  fail=1
  return 1
}
