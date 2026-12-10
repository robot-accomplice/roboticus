#!/usr/bin/env bash
# Dead-code guard: ratchet the magma call-graph reachability rows.
#
# magma maps the call graph and lists two kinds of unreachable code:
#   dead       - no caller at all, not even a test.
#   test-only  - a non-test file symbol that only tests reach. It ships but never runs.
# SemanticClassifier sat dead for weeks after #562 removed its last caller, because no
# check counted these rows. This guard fails when a row appears that is not in the
# reviewed baseline scripts/dead-code-baseline.txt. Rows that disappear are fine.
#
# The baseline holds "<kind> <file> <symbol>" lines, without line numbers, so an edit
# above a symbol does not trip the guard. A new row that must stay (for example, a
# function called only through a closure, which magma 0.3.1 cannot see) is added with
#   scripts/check-dead-code.sh --update
# and committed in the same PR, so the addition is reviewed.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
baseline="scripts/dead-code-baseline.txt"

# magma loads packages with GOTOOLCHAIN=local, so it uses the go on PATH even when go.mod asks for a
# newer one. Put the toolchain that go.mod selects first on PATH.
PATH="$(go env GOROOT)/bin:$PATH"
export PATH

command -v magma >/dev/null || {
	echo "dead-code guard: magma is not installed (need magma 0.3.1 or later on PATH)" >&2
	exit 1
}

vault=$(mktemp -d)
trap 'rm -rf "$vault"' EXIT
magma --force . map "$vault" >"$vault/magma.log" 2>&1 || {
	cat "$vault/magma.log" >&2
	echo "dead-code guard: magma failed" >&2
	exit 1
}
out="$vault/map/.magma"

for kind in dead test-only; do
	[ "$(jq -r '.reachability_computable' "$out/_$kind.json")" = "true" ] || {
		echo "dead-code guard: magma could not compute reachability for $kind rows" >&2
		exit 1
	}
done

current() {
	{
		jq -r '.rows[] | "dead \(.file) \(.symbol)"' "$out/_dead.json"
		jq -r '.rows[] | "test-only \(.file) \(.symbol)"' "$out/_test-only.json"
	} | LC_ALL=C sort -u
}

if [ "${1:-}" = "--update" ]; then
	current >"$baseline"
	echo "wrote $baseline ($(grep -c '^dead ' "$baseline" || true) dead, $(grep -c '^test-only ' "$baseline" || true) test-only)"
	exit 0
fi

[ -f "$baseline" ] || {
	echo "missing $baseline; run: scripts/check-dead-code.sh --update" >&2
	exit 1
}

new=$(LC_ALL=C comm -23 <(current) <(LC_ALL=C sort -u "$baseline"))
gone=$(LC_ALL=C comm -13 <(current) <(LC_ALL=C sort -u "$baseline") | grep -c . || true)
[ "$gone" -eq 0 ] || echo "dead-code guard: $gone baseline rows are gone; run --update to tighten the baseline"

if [ -n "$new" ]; then
	echo "dead-code guard: new unreachable code (not in $baseline):" >&2
	echo "$new" >&2
	cat >&2 <<'MSG'

Delete code that nothing calls. If production must call a test-only symbol, wire it in.
If magma is wrong (a call only through a closure), confirm with grep, then run
scripts/check-dead-code.sh --update and commit the baseline in this PR.
MSG
	exit 1
fi
echo "dead-code guard: no new dead or test-only rows"
