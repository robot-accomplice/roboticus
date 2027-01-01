# Voice, Multimodal, And Camera

Roboticus tracks voice, multimodal input, and optional camera use as shared
runtime capabilities. These features are not meant to be one-off web UI
shortcuts.

## Voice

Voice input means audio is transcribed into the normal conversation path.
Voice output means the finalized assistant response can be synthesized as
audio after the normal response exists.

The first local speech-to-text candidate is `whisper.cpp`, behind a pluggable
runtime interface. It is not the only possible STT backend.

whisper.cpp can run two ways. The original is exec-per-call: Roboticus runs the
operator's own `whisper-cli` binary once per audio clip, using
`voice.whisper_path` and `voice.whisper_model_path`. The second is the **bundled
whisper sidecar**, described next, which is a daemon-owned long-running
`whisper-server` process instead of a subprocess per clip, and needs no
operator-installed binary or model.

### Bundled whisper sidecar

Turn it on with `voice.whisper_sidecar_enable = true` (it also requires
`voice.enabled = true`; `roboticus config validate` rejects the combination
otherwise). The daemon then provisions a SHA-pinned ggml model, launches
`whisper-server`, and fronts it with a loopback endpoint that Roboticus owns.

The model is pinned by the same fail-closed fields the chat GGUF uses:
`whisper_sidecar_repo`, `whisper_sidecar_revision` (or `whisper_sidecar_url`),
`whisper_sidecar_file`, `whisper_sidecar_sha256`, and
`whisper_sidecar_model_name` - the name every transcript is attributed to. The
download is verified against the SHA-256 before `whisper-server` is allowed to
load it, and the daemon-owned endpoint ATTESTS the digest it measured off the
file on disk. The transcriber refuses to send audio to an endpoint that cannot
produce that attestation, so a stock `whisper-server` or any other listener that
happens to hold the port receives nothing.

Two things to know before enabling it:

- **It overrides `stt_backend` and it does not fall back.** With the sidecar
  enabled it IS the transcriber, whatever `voice.stt_backend` names. If it
  cannot run - the binary is missing, the model failed to provision, the
  endpoint is not serving, or it attests a different artifact - transcription
  REFUSES rather than quietly switching to the exec-per-call binary or to a
  cloud backend. `roboticus mechanic` reports the reason and states that nothing
  takes over.
- **Platform support.** whisper.cpp publishes prebuilt `whisper-server` binaries
  for Linux (x64, arm64) and Windows x64 only, so the release ships a
  `roboticus-whisper-*` asset for exactly those platforms and `roboticus
  upgrade` installs it. On macOS there is no upstream binary to package, so
  `roboticus config validate` refuses `whisper_sidecar_enable` unless you have
  built `whisper-server` yourself and installed it at
  `<instance dir>/whisper/bin/whisper-server`.

Channel audio is prepared identically on both paths: Telegram, Signal and
WhatsApp voice notes arrive as ogg/opus, and Roboticus transcodes ogg, opus, mp3
and webm to 16 kHz mono PCM16 through `ffmpeg` (`voice.ffmpeg_path`, or `ffmpeg`
on PATH) before transcription. A container with no transcode rule is refused as
unsupported rather than handed to whisper.cpp.

The first local cross-platform text-to-speech candidate is `piper`, behind the
same runtime synthesis interface. `macos_say` is allowed as a Darwin-only
convenience proof, but it is not sufficient evidence for platform-agnostic
voice support.

Voice selection must be user-facing, but it must still be truthful about the
installed backend assets. For Piper, select voices by installed model ID, for
example `en_US-lessac-low`, `en_US-lessac-medium`, or
`en_US-norman-medium`. Each installed voice requires both files below:

```text
~/.roboticus/models/piper/<voice-id>.onnx
~/.roboticus/models/piper/<voice-id>.onnx.json
```

Friendly descriptions such as "robotic" or "warm" are selection guidance, not
runtime voice IDs. The UI, CLI, and docs should use installed voice names so the
operator can choose the exact voice they prefer. If an operator requests an
unknown voice ID, Roboticus should fail clearly and explain which files to
install or how to pass an explicit `--tts-model`.

Installable local candidates include `en_US-lessac-low`,
`en_US-lessac-medium`, `en_US-ryan-medium`, and `en_US-norman-medium`. These
are examples of concrete Piper model IDs, not personas or demographic labels.

For the default Roboticus voice, use a concrete Piper voice that is acceptable
as a robotic/thematic product default without pretending Piper voice IDs encode
personas. `en_US-lessac-low` is the current preferred default candidate because
the operator heard it and accepted it for that role. When a deeper or more
serious voice is wanted, use a distinct installed voice ID and evaluate it by
ear. `en_US-ryan-medium` proved audible but light; `en_US-norman-medium` is the
current preferred local Piper candidate because the operator heard it and judged
it a better fit.

Audio playback is separate from synthesis. Roboticus should route local
playback through a runtime-owned playback seam rather than embedding one
platform player in CLI proof commands.

Voice is a connector/output surface like web chat, Telegram, and the TUI. It
must use centralized channel formatting and guard controls before synthesis.
TTS backends should receive only user-facing spoken text, not raw model output,
internal scaffolding, metadata sections, or role labels.

Channels only transport audio and declare what they support. They do not choose
speech policy, transcription semantics, memory handling, or model routing.

As of v1.7.0 the always-listening experience ships. The runtime captures audio
continuously, gates transcription behind voice-activity detection, and starts a
turn when it hears the wake phrase, with no manual push-to-record ceremony. A
new utterance cancels the turn already in flight, so you can interrupt the agent
mid-answer. It is off until you turn it on: `listen.enabled` is the single
switch, and the rest of the `[listen]` section has working defaults. See
[Always-On Listening](#always-on-listening) below for the settings and the
security posture, and the `[listen]` section of `docs/configuration.md` for the
full field list.

Ownership did not move to the connectors to make that work. Wake-phrase
detection, streaming capture, interruption handling, barge-in, consent, quiet
hours, notification policy, retention, and transcript creation all live in
central voice/session services; channels still only transport audio and declare
what they support.

Video has the same long-term direction. The eventual target is uninterrupted,
consented visual monitoring and fluid interaction: an agent can observe a
permitted camera or video source, use visual context when it matters, and
respond naturally without every interaction requiring a manual screenshot-style
capture. This does not weaken consent. Continuous monitoring needs explicit
operator-visible controls for enablement, selected devices, recording state,
attention policy, redaction, retention, quiet hours, and notification behavior.
Those controls belong in central runtime media/session services, not in a
camera provider or channel connector.

## Always-On Listening

Shipped in v1.7.0. The listen loop captures from a microphone continuously,
decides which audio is speech before transcribing any of it, and starts a turn
when the wake phrase appears in the transcript.

It is **off until you turn it on**. One switch enables it:

```toml
[listen]
enabled = true
```

Everything else has a working default:

Every field below is left unset (`0` / empty) in a fresh config and resolves to
the value shown, which is why `enabled = true` is all you need. `docs/configuration.md`
lists the literal struct defaults; this column is what you actually get.

| Setting | Resolves to | What it does |
| --- | --- | --- |
| `wake_phrase` | `hey robot` | The phrase that starts a turn |
| `stt_backend` | `local` | On-device transcription |
| `device_id` | (empty) | Capture provider's own default input |
| `energy_floor` | `500` | Amplitude a frame must reach to count as voiced |
| `min_zero_crossings` | `5` | Rejects loud non-speech |
| `hangover_frames` | `10` | Silent frames tolerated inside one utterance |
| `max_segment_seconds` | `30` | Force-closes a runaway voiced segment |
| `handle_timeout_seconds` | `300` | Bounds transcribe-plus-dispatch for one segment |
| `retry_backoff_seconds` | `2` | Idle wait after a capture failure |
| `sample_rate` / `channels` | voice default / `1` | Capture format |

Two of those defaults are deliberate rather than arbitrary. `stt_backend`
defaults to `local` even though the `[voice]` section defaults to a cloud
engine: an always-on microphone transcribes on-device so ambient audio does not
leave the machine as a side effect of enabling the feature. Set it to `openai`
or `cloud` only if you actively want that. And the VAD thresholds exist so the
loop is not transcribing your room continuously; audio that never clears them is
never sent anywhere.

**Authority posture.** A listen turn runs the full channel pipeline (guards,
injection defense, session resolution) but resolves authority as *ambient*: it
is pinned to the lowest authority the system has and cannot escalate to
operator, peer, fund, or secret capability, regardless of what the transcript
says or who is speaking. A wake phrase from a recording, a television, or a
bystander therefore cannot reach a consequential tool. This is set explicitly by
the listen preset rather than inherited from an identity-less channel claim, so
it does not depend on an accident of claim resolution.

**Interruption.** A new utterance cancels the turn in flight, so you can talk
over an answer. Cancellation is token-scoped: a stale caller cannot cancel a
turn that has since been replaced, and the capture loop waits for the prior turn
to quiesce before dispatching the next. Because a cancelled turn may already
have done something irreversible, each interruption writes a `turn_interruptions`
record naming what committed before the cancel landed.

The full field list, including types and validation, is in the `[listen]`
section of `docs/configuration.md`.

## Device Selection

Hosts often expose multiple microphones, speakers, cameras, and capture
sources. Roboticus must not make users guess opaque provider IDs.

The runtime media service owns device discovery and selection. CLI and Web UI
surfaces should show:

- device kind: microphone, audio output, camera, screen/capture source
- provider: for example `ffmpeg_avfoundation`, `macos_say`, or a future
  cross-platform backend
- stable provider ID where available
- human-readable name
- current selected default
- unavailable or permission-denied state

Voice and camera proof commands should record the selected device names and
IDs. A command such as `--device 0:none` is acceptable as a low-level provider
escape hatch, but it is not sufficient user experience by itself.

Expected CLI surfaces:

```bash
roboticus voice devices
roboticus voice record --input-device <device-id>
roboticus camera devices
```

The Web UI should present the same inventory and selected defaults through
runtime-owned controls, not by scraping provider output in the browser.

Local `whisper.cpp` verification should exercise the Roboticus voice service,
not only the external executable. The opt-in smoke test is:

```bash
ROBOTICUS_WHISPERCPP_SMOKE=1 \
ROBOTICUS_WHISPERCPP_BIN=/path/to/whisper-cli \
ROBOTICUS_WHISPERCPP_MODEL=/path/to/ggml-model.bin \
ROBOTICUS_WHISPERCPP_AUDIO=/path/to/fixture.wav \
go test ./internal/voice -run TestWhisperCPPSmoke_Env -count=1
```

Use a real Whisper model for this smoke. Tiny test fixtures bundled by package
managers can prove executable availability but may not prove transcription.

The local CLI proof surface exercises the same runtime voice service without
using Roboticus' HTTP API or a channel connector:

```bash
roboticus voice transcribe ./sample.wav \
  --enable-for-drill \
  --backend whisper.cpp \
  --whisper-bin /opt/homebrew/bin/whisper-cli \
  --whisper-model /path/to/ggml-model.bin

roboticus voice synthesize "Roboticus voice proof" \
  --enable-for-drill \
  --backend piper \
  --tts-bin /path/to/piper \
  --tts-model /path/to/voice.onnx \
  --out /tmp/roboticus-voice-proof.wav \
  --play

roboticus voice converse ./spoken-prompt.wav \
  --enable-for-drill \
  --stt-backend whisper.cpp \
  --tts-backend piper \
  --whisper-bin /opt/homebrew/bin/whisper-cli \
  --whisper-model /path/to/ggml-model.bin \
  --tts-bin /path/to/piper \
  --tts-model /path/to/voice.onnx \
  --model ollama/phi4-mini:latest \
  --out /tmp/roboticus-agent-response.wav \
  --play
```

These commands prove STT and TTS foundations. They do not by themselves prove
end-to-end audible conversation. `voice converse` is the manual bridge for that
claim because it requires a spoken user turn, a normal agent pipeline response,
and audible synthesized output from that response.

## Multimodal Input

Multimodal input means messages can include typed parts such as:

- text
- images
- files
- audio references
- camera frames

Those parts carry metadata such as MIME type, provenance, storage reference,
consent state, retention decision, and redaction state. This prevents rich
media from being silently flattened into ambiguous text.

## Camera

Camera access is sensitive. Roboticus should never silently enable it.

The agent may request camera use, but capture requires explicit consent or a
previously configured policy grant. Captured frames go through the same
canonical multimodal message path as other media.

On macOS, `ffmpeg_avfoundation` can enumerate cameras and capture screens, but
some real-camera still captures hang in ffmpeg even when the camera is
available. Roboticus therefore also supports `imagesnap` as a local still-camera
provider. If `imagesnap` reports `Camera access not granted`, grant camera
permission to the launching application and retry.

On macOS, Camera permission is not granted to a shell command in isolation. It
is attributed to the application that launched the command. If Roboticus is run
from Terminal, iTerm, VS Code, Codex, or another agent host, that parent
application needs Camera permission in System Settings. Verify the permission
with the same parent application before rerunning Roboticus:

```bash
/opt/homebrew/bin/imagesnap -d "MacBook Air Camera" /tmp/imagesnap-proof.jpg
```

If this direct command fails, Roboticus camera capture will fail from the same
launcher as well.

Camera diagnostics should show:

- whether camera use was enabled
- whether consent was granted or denied
- which provider was used
- what retention decision was applied
- whether model routing could handle the media
- why a capture or interpretation failed

The local CLI proof surface exercises the runtime camera service and a concrete
provider without moving camera policy into the CLI:

```bash
roboticus camera capture \
  --enable-for-drill \
  --consent \
  --provider ffmpeg_avfoundation \
  --device 0:none \
  --out /tmp/roboticus-camera-proof.jpg
```

macOS still-camera proof:

```bash
roboticus camera capture \
  --enable-for-drill \
  --consent \
  --provider imagesnap \
  --device "MacBook Air Camera" \
  --imagesnap-bin /opt/homebrew/bin/imagesnap \
  --out /tmp/roboticus-camera-proof.jpg
```

This proves permissioned frame capture through `internal/camera`. It does not
by itself prove vision; vision is only working when the captured frame is routed
through the canonical multimodal path to a vision-capable model and grounded in
the agent's response or action.

The shipped video claim is bounded: representative frames from a provided video
or consented camera frame can be routed through the canonical multimodal
pipeline and grounded in a response.

## Continuous Camera Stream, Live `/vision`, Face-ID, and Eyes

When `[camera]` is enabled, Roboticus runs a continuous low-resolution 16:9 MJPEG
stream (`640x360`, 8 FPS via `ffmpeg` with `-video_size 1280x720`) instead of
cold single-shot captures, feeding:

- **Live MJPEG endpoint (`/camera/stream`)** and **Live Vision overlay (`/vision`)**:
  renders real-time local object detection (MediaPipe EfficientDet-Lite0 in the
  browser) plus click-to-identify multi-face bounding boxes.
- **Local Face-ID sidecar (`127.0.0.1:11439`, OpenCV YuNet + SFace):** identifies
  enrolled faces locally (`faceprints.json`) and injects `[visual identity: looking at <name>]`
  into listen turns. Operators can enroll faces via the `remember_face` tool or
  by clicking any face box on `/vision`.
- **Visual-intent gating:** non-visual listen turns skip raw JPEG `mmproj`
  encoding while preserving `[visual identity: ...]`, keeping follow-up turns fast.
- **Always-on-top Eyes widget (`/eyes`):** `300x200` floating window (native
  macOS `WKWebView`/`NSWindow` with Chrome/Edge `--app` fallback), embedded in
  the dashboard sidebar via `/eyes?embed=1`, with a 1-click **See What I See**
  button to open `/vision`.

## Configurable 3-Tier Microphone Speaker Authority

`[listen]` supports hot-reloadable 3-tier authority control:

- `listen.authority`: default authority when speaker verification is off
  (`external`, `peer`, or `operator`).
- `listen.speaker.enabled`: enables local voiceprint verification per utterance.
- `listen.speaker.unknown_authority`: authority for unrecognized speakers
  (`drop`, `external`, `peer`, or `operator`).
- `listen.speaker.known_authority`: default authority for enrolled speakers
  (`operator`, `peer`, or `external`).

## Expected Failures

Roboticus should fail visibly when:

- a channel does not support audio or media transport
- `whisper.cpp` or another STT backend is unavailable
- the camera is disabled, denied, or unavailable
- a media file exceeds configured size or duration limits
- only text-only models are available for a multimodal turn

A visible typed failure is acceptable. Silent turns or invented observations are
not acceptable.
