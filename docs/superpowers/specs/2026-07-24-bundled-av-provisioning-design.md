# Bundled A/V Provisioning: whisper + ffmpeg, turnkey on every platform

**Status:** design approved (operator, 2026-07-24). Extends #268 Part 2 (bundled-whisper.cpp sidecar).

**Problem:** local speech-to-text must be turnkey without assuming Homebrew or any manual install.
Part 2 built the `bundled-whisper.cpp` sidecar but the whole-branch review found it is not actually
provisioned (release.yml ships only llama-server + piper), and it has no mac binary to ship. And
ffmpeg is currently an external prerequisite, which also fails the no-brew turnkey bar.

## Two facts that reshaped the design

1. **Signing is a solved problem.** roboticus already ad-hoc-signs downloaded sidecar binaries on
   macOS at runtime (`internal/daemon/sidecar_runtime_sign.go`, `ensureBundledRuntimeSigned`). That
   is how the embedder's downloaded `llama-server` + relocated `libggml*.dylib` run on a mac today
   (`~/.roboticus/embedder/bin/`). **No Apple Developer certificate or notarization is needed** for
   any downloaded or first-party bundled binary. My earlier "needs signing infra" framing was wrong.

2. **whisper.cpp publishes pinnable per-platform binaries for Linux and Windows, but only an
   xcframework (a library, not a runnable binary) for macOS.** whisper.cpp v1.9.1 assets:
   `whisper-bin-ubuntu-arm64.tar.gz`, `whisper-bin-ubuntu-x64.tar.gz`, `whisper-bin-x64.zip`,
   `whisper-bin-Win32.zip`, and `whisper-v1.9.1-xcframework.zip` (mac library only). The local mac
   `whisper-server`/`whisper-cli` are Homebrew bottles (brew's own build, linking `/opt/homebrew`),
   not upstream binaries - vendoring them directly is non-reproducible and off-posture.

## The design, per platform

| Platform | Local STT | Sourcing | Build needed |
|---|---|---|---|
| Linux (x64, arm64) | bundled `whisper.cpp` sidecar (Part 2) | download+pin `whisper-bin-ubuntu-*` | none (mirror llama.cpp) |
| Windows (x64) | bundled `whisper.cpp` sidecar (Part 2) | download+pin `whisper-bin-x64.zip` | none |
| macOS (arm64, x64) | native `Speech.framework` helper | first-party Swift helper, built once per platform in CI | small Swift compile |

macOS deliberately does NOT bundle whisper: upstream ships no mac binary, a from-source whisper+ggml
build is the heavy option, and the OS already provides on-device recognition. The native Speech
helper is the lighter mac build - a few hundred lines of Swift, no ggml, no dylib relocation, no
model to bundle - and it ad-hoc-signs like every other bundled runtime.

ffmpeg is bundled on all three platforms from pinnable static builds (BtbN for Linux/Windows, a
static mac build), sourced through the `audiocapture.Provider` seam Part 3 built - a bundled ffmpeg
is a provisioned source the resolver finds, not a re-coupling.

## The three build pieces

### Piece A - Linux/Windows whisper packaging (closes Part 2 C1)
Wire the pinnable `whisper-bin-ubuntu-*` / `whisper-bin-x64.zip` assets into `.github/workflows/release.yml`,
mirroring the llama.cpp `llama_asset_sha256` + verify + extract + relocate flow (release.yml ~430-490).
Install via `cmd/updatecmd/update_runtime.go` exactly as the embedder asset installs. The whisper
sidecar's `whisper-server` binary lands at `<InstanceDir>/whisper/bin/whisper-server` where
`startWhisperSidecar` already looks. macOS is absent from the whisper case statement by design.
Correct the two false "installed by packaging" claims that were placeholders in Part 2.

### Piece B - macOS native Speech helper
A first-party helper (`roboticus-speech`) wrapping `SFSpeechRecognizer` with on-device recognition
(`requiresOnDeviceRecognition`), doing file transcription (`SFSpeechURLRecognitionRequest`) for
channel voice notes and, later, streaming for the Part 4 listen loop. A Go `MacOSSpeechTranscriber`
(`internal/voice`) shells out to it, selected by STT backend name `macos_speech`, mirroring
`MacOSSaySynthesizer`. Built in a one-time macOS CI job, ad-hoc signed at runtime. OPEN DESIGN
POINTS for Piece B's own spec: Speech Recognition authorization UX (first-run permission grant), the
on-device language-model availability check, and file-vs-streaming scope split.

### Piece C - bundled ffmpeg
Provision ffmpeg from pinnable static builds through the `audiocapture.Provider` seam. OPEN DESIGN
POINTS for Piece C's own spec: the static-build sources and their sha256 pins per platform, the
LGPL/GPL redistribution posture (roboticus is not sold, so GPL is not a licensing blocker, but the
source-offer obligation is real and must be recorded), and how a bundled ffmpeg composes with the
`ResolveFFmpeg` resolver (bundled path preferred, PATH fallback, actionable mechanic finding when
neither).

## Contract coherence

All bundled elements come under the `TestBundledSidecarContract` law: one name each
(`bundled-whisper.cpp`, and the mac Speech helper + bundled ffmpeg get their own names defined once),
pinned by bytes, provisioning wired with a live caller, coherence-validated, endpoint/health-probed
readiness, loud fallback, mechanic coverage, outputs naming engine+model. The mac Speech backend is a
`voice.Transcriber`, never a model provider - same rule as whisper.

Pieces A, B, C are independent and get their own implementation plans. A is the lowest-risk
(pure download+pin, mirrors an existing pattern, closes a known gap) and lands first.
