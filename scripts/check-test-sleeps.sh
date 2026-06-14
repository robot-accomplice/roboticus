#!/usr/bin/env bash
# Flaky-test guard: ratchet time.Sleep usage in *_test.go.
#
# A fixed time.Sleep in a test that then asserts on async/background state is the
# #1 source of flaky CI in this repo (it broke #114/#115). The robust pattern is
# assert.Eventually(cond, timeout, tick) — poll the observable condition rather
# than guessing a wait. This guard stops NEW test sleeps from creeping in: it
# fails if any file's *_test.go time.Sleep count exceeds the reviewed baseline in
# scripts/test-sleeps-baseline.txt. Existing sleeps are grandfathered (audited in
# PRs #116-#118). A genuinely-needed new sleep (the duration IS the behavior under
# test: TTL/timeout/debounce/rate-limit) must be added to the baseline via
#   scripts/check-test-sleeps.sh --update
# and committed in the same PR, so the addition is reviewed.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
baseline="scripts/test-sleeps-baseline.txt"

current() {
	git ls-files '*_test.go' | while read -r f; do
		c=$(grep -cE 'time\.Sleep\(' "$f" || true)
		[ "${c:-0}" -gt 0 ] && printf '%s %s\n' "$c" "$f"
	done | sort -k2
}

if [ "${1:-}" = "--update" ]; then
	current >"$baseline"
	echo "wrote $baseline ($(grep -c . "$baseline" || true) files with test sleeps)"
	exit 0
fi

[ -f "$baseline" ] || {
	echo "missing $baseline; run: scripts/check-test-sleeps.sh --update" >&2
	exit 1
}

fail=0
while read -r count path; do
	base=$(awk -v p="$path" '$2==p {print $1}' "$baseline")
	if [ "$count" -gt "${base:-0}" ]; then
		echo "flaky-guard: $path has $count time.Sleep in tests (baseline ${base:-0})" >&2
		fail=1
	fi
done < <(current)

if [ "$fail" -ne 0 ]; then
	cat >&2 <<'MSG'

A test gained a time.Sleep. Prefer assert.Eventually(cond, 10*time.Second, 20*time.Millisecond)
to poll the observable condition instead of a fixed wait (see PRs #116-#118).
If the sleep duration genuinely IS the behavior under test (TTL/timeout/debounce/rate-limit),
run `scripts/check-test-sleeps.sh --update` and commit the baseline change in this PR for review.
MSG
	exit 1
fi
echo "flaky-guard: ok"
