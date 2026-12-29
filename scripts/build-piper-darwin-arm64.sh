#!/usr/bin/env bash
# Build a native arm64 Piper runtime for Apple Silicon from pinned sources.
#
# WHY: the upstream rhasspy/piper 2023.11.14-2 "piper_macos_aarch64.tar.gz" asset holds an
# x86_64 binary. On an arm64 Mac without Rosetta it fails with "bad CPU type in executable",
# so text-to-speech never works there. Upstream has no native arm64 build, so we build one.
#
# Every source is pinned: git sources by commit (content-addressed, checked after checkout),
# the onnxruntime release asset by SHA-256. A pin bump REQUIRES refreshing the value here.
#
# Usage: build-piper-darwin-arm64.sh <out-bin-dir>
# Output: <out-bin-dir>/piper, its dylibs under the leaf names the binary requests, the
# espeak-ng data, and libtashkeel_model.ort: the same layout as the other darwin runtime.
set -euo pipefail

OUT_DIR="${1:?usage: $0 <out-bin-dir>}"

if [ "$(uname -s)/$(uname -m)" != "Darwin/arm64" ]; then
  echo "FATAL: must run on Darwin/arm64, got $(uname -s)/$(uname -m)" >&2
  exit 1
fi

PIPER_REPO="https://github.com/rhasspy/piper.git"
PIPER_COMMIT="38917ffd8c0e219c6581d73e07b30ef1d572fce1"          # tag 2023.11.14-2
PHONEMIZE_REPO="https://github.com/rhasspy/piper-phonemize.git"
PHONEMIZE_COMMIT="fccd4f335aa68ac0b72600822f34d84363daa2bf"      # tag 2023.11.14-4
ESPEAK_REPO="https://github.com/rhasspy/espeak-ng.git"
ESPEAK_COMMIT="8593723f10cfd9befd50de447f14bf0a9d2a14a4"         # master, 2026-12-08
FMT_REPO="https://github.com/fmtlib/fmt.git"
FMT_COMMIT="a0b8a92e3d1532361c2f7feb63babc5c18d00ef2"            # tag 10.0.0
SPDLOG_REPO="https://github.com/gabime/spdlog.git"
SPDLOG_COMMIT="7e635fca68d014934b4af8a1cf874f63989352b7"         # tag v1.12.0
ORT_VERSION="1.14.1"
ORT_URL="https://github.com/microsoft/onnxruntime/releases/download/v${ORT_VERSION}/onnxruntime-osx-arm64-${ORT_VERSION}.tgz"
ORT_SHA256="ed75ab93a7950cece7f9f3b2d97507479c359a083f67772ee527c94d0e5cd83c"  # first use 2026-12-08

WORK="$(mktemp -d)"
trap 'rm -rf "${WORK}"' EXIT
JOBS="$(sysctl -n hw.ncpu)"

# fetch_commit clones one commit and proves HEAD is that commit before anything is built.
fetch_commit() {
  local repo="$1" commit="$2" dir="$3"
  git init -q "${dir}"
  git -C "${dir}" fetch -q --depth 1 "${repo}" "${commit}"
  git -C "${dir}" checkout -q FETCH_HEAD
  local got
  got="$(git -C "${dir}" rev-parse HEAD)"
  if [ "${got}" != "${commit}" ]; then
    echo "FATAL: ${repo} checked out ${got}, want ${commit}" >&2
    exit 1
  fi
}

# cmake_install configures, builds and installs one CMake source tree into a prefix.
cmake_install() {
  local src="$1" prefix="$2"
  shift 2
  cmake -S "${src}" -B "${src}/build" -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_OSX_ARCHITECTURES=arm64 -DCMAKE_INSTALL_PREFIX="${prefix}" "$@" >/dev/null
  cmake --build "${src}/build" --config Release -j "${JOBS}" >/dev/null
  cmake --install "${src}/build" >/dev/null
}

# onnxruntime: prebuilt release, verified before extraction.
curl --proto '=https' --tlsv1.2 -fsSL "${ORT_URL}" -o "${WORK}/ort.tgz"
got="$(shasum -a 256 "${WORK}/ort.tgz" | awk '{print $1}')"
if [ "${got}" != "${ORT_SHA256}" ]; then
  echo "FATAL: SHA256 mismatch for onnxruntime: got ${got}, want ${ORT_SHA256}" >&2
  exit 1
fi
tar xzf "${WORK}/ort.tgz" -C "${WORK}"
ORT_DIR="${WORK}/onnxruntime-osx-arm64-${ORT_VERSION}"

# espeak-ng with the flags piper-phonemize uses for its own ExternalProject.
fetch_commit "${ESPEAK_REPO}" "${ESPEAK_COMMIT}" "${WORK}/espeak"
cmake_install "${WORK}/espeak" "${WORK}/ei" \
  -DUSE_ASYNC=OFF -DBUILD_SHARED_LIBS=ON -DUSE_MBROLA=OFF -DUSE_LIBSONIC=OFF \
  -DUSE_LIBPCAUDIO=OFF -DUSE_KLATT=OFF -DUSE_SPEECHPLAYER=OFF -DEXTRA_cmn=ON -DEXTRA_ru=ON \
  -DCMAKE_C_FLAGS="-D_FILE_OFFSET_BITS=64"

fetch_commit "${PHONEMIZE_REPO}" "${PHONEMIZE_COMMIT}" "${WORK}/phonemize"
cmake_install "${WORK}/phonemize" "${WORK}/pi" \
  -DESPEAK_NG_DIR="${WORK}/ei" -DONNXRUNTIME_DIR="${ORT_DIR}"

fetch_commit "${FMT_REPO}" "${FMT_COMMIT}" "${WORK}/fmt"
cmake_install "${WORK}/fmt" "${WORK}/fi" -DFMT_TEST=OFF

fetch_commit "${SPDLOG_REPO}" "${SPDLOG_COMMIT}" "${WORK}/spdlog"
cmake_install "${WORK}/spdlog" "${WORK}/si"

fetch_commit "${PIPER_REPO}" "${PIPER_COMMIT}" "${WORK}/piper"
cmake_install "${WORK}/piper" "${WORK}/piper-out" \
  -DPIPER_PHONEMIZE_DIR="${WORK}/pi" -DFMT_DIR="${WORK}/fi" -DSPDLOG_DIR="${WORK}/si"

# Piper's install rule copies *.so and *.dll but no *.dylib, so the dylibs are copied here.
# kopos sets DYLD_LIBRARY_PATH to this dir at launch (internal/voice/piper.go), and the binary
# requests its libraries by leaf name through @rpath.
mkdir -p "${OUT_DIR}"
cp -R "${WORK}/piper-out/." "${OUT_DIR}/"
# espeak-ng also builds libucd, which libespeak-ng links.
cp -P "${WORK}/pi/lib/"libpiper_phonemize*.dylib "${WORK}/ei/lib/"*.dylib "${OUT_DIR}/"
cp -P "${ORT_DIR}/lib/"libonnxruntime*.dylib "${OUT_DIR}/"

# Fail closed: every Mach-O file shipped must be arm64, or the runtime is the defect again.
while IFS= read -r f; do
  if ! lipo -archs "${f}" 2>/dev/null | grep -qw arm64; then
    echo "FATAL: ${f} is not arm64 ($(lipo -archs "${f}" 2>/dev/null || echo unknown))" >&2
    exit 1
  fi
done < <(find "${OUT_DIR}" -type f \( -name piper -o -name '*.dylib' \))

echo "built arm64 piper runtime in ${OUT_DIR}"
