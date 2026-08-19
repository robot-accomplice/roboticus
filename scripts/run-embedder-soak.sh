#!/usr/bin/env bash
# ─────────────────────────────────────────────────────────────────
# run-embedder-soak.sh — Bundled-embedder behavioral soak for Roboticus
#
# The behavioral-correction guards depend on a working SEMANTIC embedder. Their
# soaks (TestGuardEmbedderSoak, the guard-margin gates, the pending-action
# divergence calibration) are build-tagged `soak` and SKIP when the embedder is
# unreachable — so a plain `go test -tags soak` exits 0 with everything skipped, a
# false green. This runner boots the BUNDLED llama.cpp embedder sidecar (the
# in-binary nomic embedder roboticus ships) and treats a SKIP as a FAILURE, so an
# embedder regression is caught.
#
# Ollama-free by design: roboticus has NO Ollama dependency, so neither does its
# embedder gate. The sidecar binds the pinned nomic GGUF via the bundled
# llama-server; the soak fails loud if that runtime is missing. (The old version
# required a running Ollama at :11434 — a dependency the product does not have.)
#
# Usage:
#   bash scripts/run-embedder-soak.sh
# ─────────────────────────────────────────────────────────────────
set -uo pipefail

PORT="${EMBEDDER_SOAK_PORT:-18797}"
SIDECAR_PORT=11435   # llm.DefaultSidecarPort — the soak tests probe this loopback sidecar
SOURCE="${EMBEDDER_SOAK_SOURCE:-$HOME/.roboticus-dev}"   # supplies the embedder binary + nomic gguf
# Working dirs live under ~/roboticus-tests, never /tmp or TMPDIR: /tmp has a cleanup policy of
# its own and it took a release-gate failure's evidence on 2026-08-14 and again on 2026-08-19.
SOAK_WORK_ROOT="${SOAK_WORK_DIR:-$HOME/roboticus-tests/work}"
mkdir -p "$SOAK_WORK_ROOT"
INST_ROOT="${EMBEDDER_SOAK_INSTANCE:-$SOAK_WORK_ROOT/roboticus-embedder-soak}"
INST="$INST_ROOT/.roboticus"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

# The embedder-dependent soaks that must actually run (not skip).
SOAK_TESTS=(
  TestGuardEmbedderSoak
  TestPendingActionTopicDivergenceSoak
  TestGuardSemanticBenignNoFalsePositive
  TestFinancialGuardGroundingGate
)

strip_ansi() { sed 's/\x1b\[[0-9;]*m//g'; }
fail() { echo ""; echo "EMBEDDER SOAK: FAIL — $1" >&2; exit 1; }

echo "Embedder soak (bundled llama.cpp embedder, no Ollama); sidecar :$SIDECAR_PORT"

# ── 0) Preflight: bundled runtime present + sidecar port free ─────
echo ""
echo "0) Preflight"
[ -d "$SOURCE/embedder/bin" ] || fail "bundled embedder runtime not found at $SOURCE/embedder (set EMBEDDER_SOAK_SOURCE)"
pid="$(lsof -nP -iTCP:"$SIDECAR_PORT" -sTCP:LISTEN 2>/dev/null | awk 'NR>1{print $2}' | head -1)"
[ -n "${pid:-}" ] && fail "sidecar port $SIDECAR_PORT held by pid $pid — another roboticus instance is likely running. Stop it and re-run (this soak will not kill it)."
echo "  - bundled embedder runtime present; sidecar port free"

# ── 1) Build + isolated bundled-embedder instance ────────────────
echo ""
echo "1) Build + provision isolated bundled-embedder instance"
BIN="$SOAK_WORK_ROOT/roboticus-embedder-soak-bin"
go build -o "$BIN" "$REPO_ROOT" || fail "go build failed"
rm -rf "$INST_ROOT"; mkdir -p "$INST/workspace"
cp -R "$SOURCE/embedder" "$INST/embedder" || fail "could not copy embedder runtime"
cat > "$INST/roboticus.toml" <<TOML
[agent]
name = "EmbedderSoak"
workspace = "$INST/workspace"

[database]
path = "$INST/state.db"

[server]
port = $PORT
bind = "localhost"

[memory]
# Bundled embedder ONLY — no Ollama, no cloud embedder.
embedding_engine = "bundled"
TOML
echo "  - built $BIN; config written (embedding_engine=bundled)"

# ── 2) Boot daemon (binds the bundled embedder sidecar) ──────────
echo ""
echo "2) Boot daemon (bundled embedder, no Ollama)"
LOG="$(mktemp)"
cleanup() {
  [ -n "${SERVE_PID:-}" ] && kill "$SERVE_PID" 2>/dev/null
  sleep 1
  pkill -f "$INST/embedder/bin/llama-server" 2>/dev/null
  rm -f "$LOG"; rm -rf "$INST_ROOT"
}
trap cleanup EXIT
"$BIN" serve --config "$INST/roboticus.toml" > "$LOG" 2>&1 &
SERVE_PID=$!

wait_for() { # pattern timeout_s
  local pat="$1" timeout="$2" t=0
  while [ "$t" -lt "$timeout" ]; do
    kill -0 "$SERVE_PID" 2>/dev/null || return 2
    strip_ansi <"$LOG" | grep -qiE "$pat" && return 0
    sleep 2; t=$((t+2))
  done
  return 1
}
echo "  - waiting for bundled embedder sidecar to validate…"
if ! wait_for "bundled embedder sidecar validated" 240; then
  echo "--- daemon log tail ---"; tail -30 "$LOG" 2>/dev/null
  fail "bundled embedder sidecar never validated"
fi
echo "    embedder sidecar validated ✓"

# ── 3) Run the soaks (probe the bundled sidecar on :$SIDECAR_PORT) ─
echo ""
echo "3) Running embedder-dependent soaks (-tags soak)"
run_re="$(IFS='|'; echo "${SOAK_TESTS[*]}")"
soak_log="$(mktemp)"
go test -tags soak -count=1 -v -run "^(${run_re})$" ./internal/pipeline/ >"${soak_log}" 2>&1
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
