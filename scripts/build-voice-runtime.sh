#!/usr/bin/env bash
# Build the bundled Piper voice runtime archive for one platform.
#
# Usage: GOOS=<os> GOARCH=<arch> BUILD_VERSION=<version> build-voice-runtime.sh
# Writes artifacts/roboticus-voice-piper-<version>-<os>-<arch>.{tar.gz,zip} under the current dir.
#
# The release workflow runs this on ubuntu for every platform except darwin/arm64, and on a
# macOS runner for darwin/arm64: that runtime is built from source, which needs macOS.
set -euo pipefail
: "${GOOS:?}" "${GOARCH:?}" "${BUILD_VERSION:?}"
ART_DIR="$(pwd)/artifacts"
mkdir -p "${ART_DIR}"

# sha256sum is GNU coreutils; macOS runners have shasum.
sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

PIPER_RELEASE_TAG="2023.11.14-2"
PIPER_BASE_URL="https://github.com/rhasspy/piper/releases/download/${PIPER_RELEASE_TAG}"
# A commit, not main: a branch can move to other bytes. The hashes below pin the files.
PIPER_VOICES_REV="a2a2ad2739cb8a08e4fca97d6d08cd635d8333b7"
PIPER_MODEL_BASE_URL="https://huggingface.co/rhasspy/piper-voices/resolve/${PIPER_VOICES_REV}/en/en_US/lessac/low"

case "${GOOS}/${GOARCH}" in
  linux/amd64) PIPER_ASSET="piper_linux_x86_64.tar.gz" ;;
  linux/arm64) PIPER_ASSET="piper_linux_aarch64.tar.gz" ;;
  darwin/amd64) PIPER_ASSET="piper_macos_x64.tar.gz" ;;
  # Built from source below: the upstream piper_macos_aarch64.tar.gz holds an x86_64 binary.
  darwin/arm64) PIPER_ASSET="" ;;
  windows/amd64) PIPER_ASSET="piper_windows_amd64.zip" ;;
  *)
    echo "unsupported Piper voice runtime platform: ${GOOS}/${GOARCH}" >&2
    exit 1
    ;;
esac

# Fail closed before extraction (KOP-163): curl checks TLS, not content. GitHub
# reports no `digest` for these assets, so the pins are trust on first use:
# downloaded 2026-12-01, sizes matched the release API. The runtime pins are
# tied to PIPER_RELEASE_TAG and the phonemize pin to PIPER_PHONEMIZE_TAG.
# A tag bump REQUIRES refreshing every hash below.
piper_asset_sha256() {
  case "$1" in
    piper_linux_x86_64.tar.gz)        echo "a50cb45f355b7af1f6d758c1b360717877ba0a398cc8cbe6d2a7a3a26e225992" ;;
    piper_linux_aarch64.tar.gz)       echo "fea0fd2d87c54dbc7078d0f878289f404bd4d6eea6e7444a77835d1537ab88eb" ;;
    piper_macos_x64.tar.gz)           echo "ced85c0a3df13945b1e623b878a48fdc2854d5c485b4b67f62857cf551deaf8b" ;;
    piper_windows_amd64.zip)          echo "f3c58906402b24f3a96d92145f58acba6d86c9b5db896d207f78dc80811efcea" ;;
    piper-phonemize_macos_x64.tar.gz) echo "9ec6e300c0d012a663758bc45a097b47ee759761a3b91c7742de042af789d84b" ;;
    *) echo "" ;;
  esac
}
verify_piper_asset() {
  local file="$1" name="$2" want got
  want="$(piper_asset_sha256 "${name}")"
  if [ -z "${want}" ]; then
    echo "FATAL: no pinned SHA256 for ${name}; refusing to bundle an unverified binary" >&2
    exit 1
  fi
  got="$(sha256_of "${file}")"
  if [ "${got}" != "${want}" ]; then
    echo "FATAL: SHA256 mismatch for ${name}: got ${got}, want ${want}" >&2
    exit 1
  fi
  echo "verified ${name} (sha256 ${want})"
}

WORK_DIR="$(mktemp -d)"
trap 'rm -rf "${WORK_DIR}"' EXIT
mkdir -p "${WORK_DIR}/extract" "${WORK_DIR}/runtime/bin" "${WORK_DIR}/runtime/models/piper"

if [ -z "${PIPER_ASSET}" ]; then
  # The source build writes the binary, its dylibs and the espeak-ng data into bin/.
  "$(dirname "$0")/build-piper-darwin-arm64.sh" "${WORK_DIR}/runtime/bin"
else
  curl --proto '=https' --tlsv1.2 -fsSL "${PIPER_BASE_URL}/${PIPER_ASSET}" -o "${WORK_DIR}/${PIPER_ASSET}"
  verify_piper_asset "${WORK_DIR}/${PIPER_ASSET}" "${PIPER_ASSET}"
  if [[ "${PIPER_ASSET}" == *.zip ]]; then
    unzip -q "${WORK_DIR}/${PIPER_ASSET}" -d "${WORK_DIR}/extract"
  else
    tar xzf "${WORK_DIR}/${PIPER_ASSET}" -C "${WORK_DIR}/extract"
  fi

  if [ -d "${WORK_DIR}/extract/piper" ]; then
    cp -R "${WORK_DIR}/extract/piper/." "${WORK_DIR}/runtime/bin/"
  else
    cp -R "${WORK_DIR}/extract/." "${WORK_DIR}/runtime/bin/"
  fi
fi

# The upstream rhasspy/piper darwin/amd64 tarball ships the piper binary but omits
# its @rpath runtime dylibs (libespeak-ng/libpiper_phonemize/libonnxruntime),
# so vendor them from rhasspy/piper-phonemize. kopos points
# DYLD_LIBRARY_PATH at this bin dir at launch (internal/voice/piper.go), and
# the binary references its libs by leaf name via @rpath, so the dylibs are
# exposed under the exact leaf names it requests.
if [ "${GOOS}/${GOARCH}" = "darwin/amd64" ]; then
  PIPER_PHONEMIZE_TAG="2023.11.14-4"
  PHZ_URL="https://github.com/rhasspy/piper-phonemize/releases/download/${PIPER_PHONEMIZE_TAG}/piper-phonemize_macos_x64.tar.gz"
  curl --proto '=https' --tlsv1.2 -fsSL "${PHZ_URL}" -o "${WORK_DIR}/piper-phonemize.tar.gz"
  verify_piper_asset "${WORK_DIR}/piper-phonemize.tar.gz" "piper-phonemize_macos_x64.tar.gz"
  mkdir -p "${WORK_DIR}/phz"
  tar xzf "${WORK_DIR}/piper-phonemize.tar.gz" -C "${WORK_DIR}/phz"
  # Copy only real dylibs; never the .dSYM debug companion, which shares the
  # libonnxruntime.1.14.1.dylib leaf name but is an unloadable mach-o file.
  find "${WORK_DIR}/phz" -path '*.dSYM*' -prune -o -type f \
    \( -name 'libespeak-ng*.dylib' -o -name 'libpiper_phonemize*.dylib' -o -name 'libonnxruntime.1.14.1.dylib' \) \
    -exec cp {} "${WORK_DIR}/runtime/bin/" \;
  (
    cd "${WORK_DIR}/runtime/bin"
    ln -sf libespeak-ng.1.52.0.1.dylib libespeak-ng.1.dylib
    ln -sf libpiper_phonemize.1.2.0.dylib libpiper_phonemize.1.dylib
  )
fi

curl --proto '=https' --tlsv1.2 -fsSL "${PIPER_MODEL_BASE_URL}/en_US-lessac-low.onnx" \
  -o "${WORK_DIR}/runtime/models/piper/en_US-lessac-low.onnx"
curl --proto '=https' --tlsv1.2 -fsSL "${PIPER_MODEL_BASE_URL}/en_US-lessac-low.onnx.json" \
  -o "${WORK_DIR}/runtime/models/piper/en_US-lessac-low.onnx.json"
# Fail closed before bundling (KOP-163). Hugging Face reports the LFS sha256 of the
# model and the git blob id of the small JSON file (`git hash-object` computes it).
# Source of truth: the paths-info API for PIPER_VOICES_REV. Refresh both on a bump.
MODEL_DIR="${WORK_DIR}/runtime/models/piper"
GOT_SHA="$(sha256_of "${MODEL_DIR}/en_US-lessac-low.onnx")"
if [ "${GOT_SHA}" != "f7d01dde371555732c4c314111ac79672b1a5ce2fc19266ab42178fd8df7f375" ]; then
  echo "FATAL: SHA256 mismatch for en_US-lessac-low.onnx: got ${GOT_SHA}" >&2
  exit 1
fi
GOT_OID="$(git hash-object "${MODEL_DIR}/en_US-lessac-low.onnx.json")"
if [ "${GOT_OID}" != "74579f6dc2d27a63130153a32e0c1224f5ccf24e" ]; then
  echo "FATAL: git blob id mismatch for en_US-lessac-low.onnx.json: got ${GOT_OID}" >&2
  exit 1
fi

OS_NAME="${GOOS}"
ARCH_NAME="${GOARCH}"
ARCHIVE_BASE="roboticus-voice-piper-${BUILD_VERSION}-${OS_NAME}-${ARCH_NAME}"
if [ "${GOOS}" = "windows" ]; then
  (cd "${WORK_DIR}/runtime" && zip -qr "${ART_DIR}/${ARCHIVE_BASE}.zip" .)
else
  tar czf "${ART_DIR}/${ARCHIVE_BASE}.tar.gz" -C "${WORK_DIR}/runtime" .
fi
