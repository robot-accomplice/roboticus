#!/usr/bin/env bash
# ci-reuse-match.sh — the single source of the CI-reuse decision.
#
# Reuse a prior green CI run's evidence IFF that run's commit git-tree is
# byte-identical to the candidate tree we are about to test. Exact tree equality
# is the only safe key: a develop->main merge commit (or a doc-only delta that
# already rode through develop CI) gets a brand-new commit SHA but the SAME tree,
# so SHA-keyed reuse re-runs the full race for no gain. A real code change yields
# a different tree, so the matrix still runs — no false skip is possible.
#
# Usage:
#   ci-reuse-match.sh <target_tree_sha>  < candidates
# where each candidate line on stdin is "<tree_sha>\t<run_url>".
# Prints the first run_url whose tree equals <target_tree_sha> and exits 0;
# exits 1 with no output when nothing matches.
set -euo pipefail

target="${1:-}"
# An empty/unresolved target tree must never match — refuse to reuse rather than
# risk skipping the matrix on a tree we could not resolve.
[ -n "${target}" ] || exit 1

while IFS=$'\t' read -r tree url || [ -n "${tree}" ]; do
  if [ -n "${tree}" ] && [ "${tree}" = "${target}" ]; then
    printf '%s\n' "${url}"
    exit 0
  fi
done

exit 1
