#!/usr/bin/env sh
set -eu

SCRIPT_DIR="$(dirname "$0")"
ROOT="$(CDPATH= cd -- "${SCRIPT_DIR}/.." && pwd)"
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
(
    cd "$TMP"
    python3 - "$OUT" <<'PY'
import gzip
import io
import os
import sys
import tarfile

out = sys.argv[1]
files = []
for dirpath, _, filenames in os.walk("."):
    for filename in filenames:
        if filename == ".DS_Store" or filename.startswith("._"):
            continue
        path = os.path.join(dirpath, filename)
        files.append(path[2:] if path.startswith("./") else path)

files.sort()
tar_buf = io.BytesIO()
with tarfile.open(fileobj=tar_buf, mode="w", format=tarfile.USTAR_FORMAT) as archive:
    for path in files:
        info = archive.gettarinfo(path, arcname=path)
        info.uid = 0
        info.gid = 0
        info.uname = ""
        info.gname = ""
        info.mtime = 0
        info.mode = 0o644
        with open(path, "rb") as fh:
            archive.addfile(info, fh)

with open(out, "wb") as raw:
    with gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=0) as gz:
        gz.write(tar_buf.getvalue())
PY
)

if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$OUT"
elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$OUT"
else
    echo "product knowledge bundle written to $OUT"
fi
