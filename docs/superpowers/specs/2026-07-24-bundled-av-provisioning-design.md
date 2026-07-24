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

A first-party helper (`roboticus-speech`) wrapping `SFSpeechRecognizer` with on-device recognition,
doing file transcription (`SFSpeechURLRecognitionRequest`) for channel voice notes - the
`voice.Transcriber` interface is one-shot (bytes in, transcript out), so file transcription IS the
complete implementation of the contract; streaming for the Part 4 listen loop is a SEPARATE
streaming interface, out of scope here. A Go `MacOSSpeechTranscriber` (`internal/voice`) shells out
to it, mirroring `MacOSSaySynthesizer`. Built in a one-time macOS CI job, ad-hoc signed at runtime.

**Transparency principles apply, adapted honestly to what this actually is - NOT the dogmatic
`bundled-<engine>.cpp` template.** This helper is materially different from the whisper sidecar: for
whisper we ship the engine binary AND the model; here we ship only a thin HELPER, and the engine and
the model are the OS's. The naming and attribution must tell that truth, or they violate the very
transparency principle they are meant to honour.

- **Name (honest, not dogmatic):** the friendly name says first-party-helper-over-the-OS-recognizer,
  e.g. `bundled-speech.helper` or `macos-speech` - NOT `bundled-speech.cpp`, which would falsely
  imply a bundled speech engine we do not ship. The name must not read as "we bundled a speech
  model." Defined once, per the one-name rule.
- **What is actually executing, named unambiguously:** Apple's `SFSpeechRecognizer`, on-device, for a
  specific locale model. Every `TranscriptionResult` names engine = macOS on-device Speech and the
  locale/model actually used - the requirement-9 "output names engine and model" rule, told
  truthfully (the model is the OS's on-device model, not a Roboticus artifact).
- **On-device enforcement is a transparency guarantee, not a nicety:** set
  `requiresOnDeviceRecognition = true` and REFUSE rather than let `SFSpeechRecognizer` silently fall
  back to Apple's server-based recognition. Silently sending a user's audio to Apple's cloud when the
  surface says local is the exact "status lies / silent fallback" class the whisper attestation work
  killed. If on-device is unavailable for the locale, the helper fails loud with an actionable
  message; it does not quietly exfiltrate audio.
- **Readiness probes the real capability, not the binary:** "is on-device recognition available and
  authorized for the configured locale" (the locale model present, TCC permission granted), not "does
  the helper binary exist" - the contract's requirement-6 probe-reality rule.
- **We bundle a helper, not an engine+model:** the "pinned by bytes" requirement pins the HELPER we
  ship; the engine/model it names is the OS's, honestly labelled. The contract entry records this
  distinction rather than pretending parity with whisper.

RESOLVED design points: (1) scope is file transcription implementing `voice.Transcriber`; streaming
is Part 4's. (2) Authorization: the helper requests `SFSpeechRecognizer` authorization; a headless
daemon cannot click the TCC prompt, so the helper triggers the system dialog on first use and, if not
granted, returns a classified error the Go backend surfaces and the mechanic reports as an actionable
"grant Speech Recognition permission" finding. (3) On-device model availability is the readiness
probe above. HARD LIMIT: the TCC "Speech Recognition" grant is a system permission only a logged-in
user can give - CI and automation cannot, and Claude must not modify system security settings - so
the final functional proof (on-device transcription under a granted permission) is an operator
verification gate, exactly like whisper's "run against a real binary" gate.

### Piece C - bundled ffmpeg
Provision ffmpeg from pinnable static builds through the `audiocapture.Provider` seam. OPEN DESIGN
POINTS for Piece C's own spec: the static-build sources and their sha256 pins per platform, the
LGPL/GPL redistribution posture (roboticus is not sold, so GPL is not a licensing blocker, but the
source-offer obligation is real and must be recorded), and how a bundled ffmpeg composes with the
`ResolveFFmpeg` resolver (bundled path preferred, PATH fallback, actionable mechanic finding when
neither).

## Contract coherence

All bundled elements come under the `TestBundledSidecarContract` law by PRINCIPLE, with the words
adapted to what each element honestly is - not a dogmatic reuse of `bundled-<engine>.cpp`. The mac
Speech helper's contract entry records that it bundles a HELPER over the OS recognizer (engine and
model are the OS's), so its "pinned by bytes" pins the helper and its "names engine and model" names
Apple's on-device recognizer truthfully. One name each (`bundled-whisper.cpp`; the mac Speech helper
and bundled ffmpeg get their own honest names defined once),
pinned by bytes, provisioning wired with a live caller, coherence-validated, endpoint/health-probed
readiness, loud fallback, mechanic coverage, outputs naming engine+model. The mac Speech backend is a
`voice.Transcriber`, never a model provider - same rule as whisper.

Pieces A, B, C are independent and get their own implementation plans. A is the lowest-risk
(pure download+pin, mirrors an existing pattern, closes a known gap) and lands first.
