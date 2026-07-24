#!/usr/bin/env bash
# Build the roboticus-speech helper from main.swift.
#
# Usage: build.sh [OUT_DIR] [SRC_DIR]
#   OUT_DIR  where to place the binary (default: <script dir>/build)
#   SRC_DIR  where main.swift lives     (default: <script dir>)
#
# Modern swiftc autolinks the Speech and Foundation frameworks from the imports,
# so no explicit -framework flags are required on this toolchain.
#
# macOS TCC aborts any process that calls SFSpeechRecognizer.requestAuthorization
# without an NSSpeechRecognitionUsageDescription in its embedded Info.plist. A
# bare swiftc CLI has no Info.plist, so we synthesize a minimal one at build time
# and embed it into the __TEXT,__info_plist section via the linker. The plist is
# generated here (not committed) so the source stays to main.swift + build.sh.
#
# Cross-arch: set SPEECH_TARGET_ARCH to a Mach-O arch (arm64 or x86_64) to build for the
# non-host architecture via swiftc -target. The CI Mac runner (arm64) uses this to also
# emit the x86_64 asset. Unset builds for the host arch, so the Task 1 local smoke test is
# unchanged. SPEECH_MIN_MACOS pins the deployment target of the triple.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OUT="${1:-$SCRIPT_DIR/build}"
SRC="${2:-$SCRIPT_DIR}"

TARGET_ARGS=()
if [ -n "${SPEECH_TARGET_ARCH:-}" ]; then
    TARGET_ARGS=(-target "${SPEECH_TARGET_ARCH}-apple-macos${SPEECH_MIN_MACOS:-12}")
fi

mkdir -p "$OUT"

PLIST="$(mktemp -t roboticus-speech-info).plist"
trap 'rm -f "$PLIST"' EXIT
cat > "$PLIST" <<'PLIST_EOF'
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleIdentifier</key>
    <string>ai.roboticus.speech</string>
    <key>CFBundleName</key>
    <string>roboticus-speech</string>
    <key>NSSpeechRecognitionUsageDescription</key>
    <string>Roboticus transcribes audio you provide, on-device, using the macOS speech recognizer.</string>
</dict>
</plist>
PLIST_EOF

swiftc -O -o "$OUT/roboticus-speech" "$SRC/main.swift" \
    ${TARGET_ARGS[@]+"${TARGET_ARGS[@]}"} \
    -Xlinker -sectcreate -Xlinker __TEXT -Xlinker __info_plist -Xlinker "$PLIST"

# The linker's ad-hoc signature leaves the embedded Info.plist unbound. TCC only
# honors a usage description that is sealed into the code signature, so re-sign
# ad-hoc with a stable identifier to bind the plist (codesign -dvvv then reports
# "Info.plist entries=3").
codesign --force --sign - --identifier ai.roboticus.speech "$OUT/roboticus-speech"
chmod +x "$OUT/roboticus-speech"

echo "built: $OUT/roboticus-speech"
