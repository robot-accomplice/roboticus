# Voice, Multimodal, And Camera

Roboticus `v1.1.0` tracks voice, multimodal input, and optional camera use as
shared runtime capabilities. These features are not meant to be one-off web UI
shortcuts.

## Voice

Voice input means audio is transcribed into the normal conversation path.
Voice output means the finalized assistant response can be synthesized as
audio after the normal response exists.

The first local speech-to-text candidate is `whisper.cpp`, behind a pluggable
runtime interface. It is not the only possible STT backend.

Channels only transport audio and declare what they support. They do not choose
speech policy, transcription semantics, memory handling, or model routing.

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
  --backend macos_say \
  --out /tmp/roboticus-voice-proof.aiff \
  --play

roboticus voice converse ./spoken-prompt.wav \
  --enable-for-drill \
  --stt-backend whisper.cpp \
  --tts-backend macos_say \
  --whisper-bin /opt/homebrew/bin/whisper-cli \
  --whisper-model /path/to/ggml-model.bin \
  --model ollama/phi4-mini:latest \
  --out /tmp/roboticus-agent-response.aiff \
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

This proves permissioned frame capture through `internal/camera`. It does not
by itself prove vision; vision is only working when the captured frame is routed
through the canonical multimodal path to a vision-capable model and grounded in
the agent's response or action.

## Expected Failures

Roboticus should fail visibly when:

- a channel does not support audio or media transport
- `whisper.cpp` or another STT backend is unavailable
- the camera is disabled, denied, or unavailable
- a media file exceeds configured size or duration limits
- only text-only models are available for a multimodal turn

A visible typed failure is acceptable. Silent turns or invented observations are
not acceptable.
