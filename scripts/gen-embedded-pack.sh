#!/usr/bin/env bash
# Populate internal/productknowledge/embedded/ with the product-knowledge manifest and every
# doc source it references, preserving repo-relative paths. This committed mirror is go:embed'd
# into the binary so a FRESH, AIR-GAPPED install has complete self-knowledge with NO network
# (KOP-92 (#325) offline-first). It is a GENERATED artifact: a drift test asserts it matches the manifest,
# so it cannot go stale. Re-run after changing the manifest or any referenced doc.
#
# Only `sources` (answer-time docs) are mirrored. `derivations` source_scan paths (code dirs like
# internal/core) are build-time provenance, never read at answer time, so they are NOT embedded.
set -euo pipefail
cd "$(dirname "$0")/.."

MANIFEST="docs/product-knowledge/manifest.json"
DEST="internal/productknowledge/embedded"

rm -rf "$DEST"
mkdir -p "$DEST/docs/product-knowledge"
cp "$MANIFEST" "$DEST/docs/product-knowledge/manifest.json"

while IFS= read -r rel; do
  [ -n "$rel" ] || continue
  mkdir -p "$DEST/$(dirname "$rel")"
  cp "$rel" "$DEST/$rel"
done < <(jq -r '.sources[].path' "$MANIFEST")

echo "embedded pack: manifest + $(jq -r '.sources | length' "$MANIFEST") source docs -> $DEST"
