#!/usr/bin/env sh
set -eu

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
MANIFEST="${ROOT}/docs/product-knowledge/manifest.json"
OUT="${1:-${ROOT}/product-knowledge.tar.gz}"

if ! command -v jq >/dev/null 2>&1; then
    echo "jq is required to package product knowledge" >&2
    exit 1
fi

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

copy_path() {
    rel="$1"
    case "$rel" in
        ""|/*|..|../*|*/../*)
            echo "unsafe product knowledge path: $rel" >&2
            exit 1
            ;;
    esac
    if [ ! -e "${ROOT}/${rel}" ]; then
        echo "missing product knowledge source: $rel" >&2
        exit 1
    fi
    mkdir -p "${TMP}/$(dirname "$rel")"
    cp -R "${ROOT}/${rel}" "${TMP}/${rel}"
}

copy_path "docs/product-knowledge/manifest.json"

jq -r '
    .sources[].path,
    (.derivations[]?.paths[]? // empty)
' "$MANIFEST" | while IFS= read -r rel; do
    copy_path "$rel"
done

mkdir -p "$(dirname "$OUT")"
tar -C "$TMP" -czf "$OUT" .

if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$OUT"
elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$OUT"
else
    echo "product knowledge bundle written to $OUT"
fi
