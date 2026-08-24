# Realtime conversation ingestion (KOP-36 (#268))

Date: 2026-07-23
Status: approved for planning
Issue: [KOP-36 (#268)](https://github.com/Outrider-Labs/kopos-engine/issues/268)

## Goal

Always-on local listening: the agent hears a wake phrase, answers, and can be interrupted
mid-answer. Camera capture only when the user asks for it.

This is the prerequisite substrate for the voice phone channel, which lands later and is out of
scope here.

## Decisions taken

| Question | Decision |
|---|---|
| When does a stream become a turn? | Wake-phrase gated, not continuous perception |
| Interruption semantics | Cancel the turn, salvage and record what it produced |
| Where does capture run? | Same machine as the daemon. No network transport |
| Wake detection | VAD gate then whisper transcription then phrase match |
| Whisper execution | `bundled-whisper.cpp`: a real sidecar, shipped and provisioned |
| ffmpeg | Accepted prerequisite, behind a swappable provider interface |
| Product stance | Turnkey. One flag on, everything else provisions and defaults |
| Camera | Explicit user direction only, via an agent tool |

### Why local-only removes most of the issue's open scope

The issue lists transport (WebRTC vs RTP/WebSocket), codecs, and stream backpressure as scope to
settle. With the microphone on the same machine as the daemon, none applies: capture is an ffmpeg
subprocess piping PCM into the process. Those questions belong to the phone channel, which the issue
itself sequences after this work.

## Architecture

### The seam already exists

`internal/mediaingress.Prepare` is described in its own source as "the canonical pipeline-facing
representation of a surface message". It takes media, runs audio through `voice.Transcribe`, turns
images into `llm.ContentPart`, and emits `Content` + `Parts` for `pipeline.Input`. The daemon
handlers and the WS control path already use it.

So this work adds a continuous *source* that decides when to call an existing seam. It does not add
a pipeline concept, and it satisfies the issue's requirement that ingestion route through the
pipeline rather than being bolted onto a channel.

### Components

| Unit | Responsibility | Depends on |
|---|---|---|
| `listen.Capture` | ffmpeg AVFoundation to 16kHz mono PCM frames | `internal/mediadevices` |
| `listen.VAD` | energy + zero-crossing gate, emits speech segments | nothing |
| `listen.WakeDetector` | segment to transcript to phrase match | `internal/voice` |
| `listen.Session` | owns the loop and barge-in state | the three above |
| `pipeline.TurnCanceller` | turn id to `context.CancelFunc` registry | nothing |
| `pipeline.finalizeTurn` | deferred turn closure, every exit path | existing stores |
| `voice.WhisperServerTranscriber` | sidecar-backed `Transcriber` | `internal/voice` |
| `tools.camera_capture` | agent-callable still capture | `internal/camera` |

### Data flow

```
mic -> PCM frames -> VAD segments -> whisper transcript
                                          |
                        idle? phrase present? -> strip phrase
                                          |
                        mediaingress.Prepare -> pipeline.Input -> RunPipeline
                                          |
                        turn in flight? -> barge-in: cancel, then dispatch
```

## Product stance: turnkey, not a kit

Kopos is not a DIY agent kit; there are plenty of those. The moat is being about as close to
turnkey as this class of thing gets. That is a design constraint here, not a slogan, and this feature
failed it in four places before this section existed.

The test: `[listen] enabled = true` and it works. Everything else is an override, not setup.

| Step | Was | Is |
|---|---|---|
| whisper binary | operator installs, found on PATH | bundled and provisioned |
| whisper model | operator sets a path | pinned by bytes, fetched on enable |
| input device | operator picks from an enumeration | default device auto-selected |
| wake phrase | "configuration" | ships working; configurable, not required |
| ffmpeg | `LookPath`, dead end when absent | prerequisite, detected precisely, mechanic offers the install |

### ffmpeg: prerequisite, deliberately not coupled

ffmpeg stays an external prerequisite. Bundling it is a heavy multi-platform build obligation, and
since Kopos is not sold, the licensing question that would normally force the issue does not
apply - so the decision rests on merit, and the merit says not yet.

What must NOT happen is tight coupling to it. Audio capture goes behind a provider interface modelled
directly on `internal/camera`, which already has a `Provider` interface with two real implementations
(`FFmpegAVFoundationProvider`, `ImageSnapProvider`) and a `Service` over `map[string]Provider`. That
matters: an interface with a single implementation is the camouflage this codebase deletes (see
`stage_deps.go`, removed this release). Conforming to a populated sibling pattern is not that.

Concrete decoupling work, all of it real rather than speculative:

- Collapse the two duplicate `resolveFFmpegExecutable` implementations
  (`internal/mediadevices/avfoundation.go` and `internal/voice/ffmpeg_avfoundation.go`) into one.
- No ffmpeg type, flag or error string crosses into `listen` or the pipeline.
- A missing ffmpeg produces a precise, actionable readiness failure naming the install command, and
  the mechanic offers it - not `ffmpeg executable not found on PATH` as a dead end.

Swapping ffmpeg later for a native capture path or a minimal build is then a new provider, not a
refactor.

## Part 1: turn closure (lands first, independently)

### The present-tense defect

`Run` end-brackets some things with defers: dedup release, session lock, stage watchdog, error
annotation. Those close on any exit.

The turn's closing calls do not. They live on the success path:

| opened | closed by | on cancellation |
|---|---|---|
| task (`tasks.Complete`) | success epilogue | stays open |
| trace (`storeTrace`) | success epilogue | never persisted |
| diagnostics (`storeTurnDiagnostics`) | success epilogue | never persisted |
| turn DB record | success path | left non-terminal |
| tool subprocesses | `exec.CommandContext` | grandchildren orphaned |
| post-turn ingest | async worker | may reference a turn that never closed |

Every cancelled turn today loses its trace and diagnostics, exactly when the forensic record matters
most, and leaks any grandchild process a tool spawned. This is true now for timeouts, daemon
shutdown, and client disconnect. Barge-in only makes it routine.

`internal/proc` already has `configureProcessGroup` and `killProcessGroup`. The tool paths
(`ghola.go`, `scoped_cli.go`, `script_exec.go`) use raw `exec.CommandContext` and do not reach them.
`CommandContext` kills the direct child only.

### `finalizeTurn`

One deferred closure in `Run`, running on every exit, driving the turn to a terminal state:

1. Reap the turn's process group. Record pids, group, and whether the reap succeeded.
2. Persist trace and diagnostics unconditionally. An interrupted turn's trace is the one that matters.
3. Complete the task with an explicit terminal reason: `completed`, `failed`, or `interrupted`.
4. Write the turn row terminal, carrying the interruption record.
5. Quiesce or cancel async post-turn work referencing this turn.

This follows the file's existing convention, stated in its own comment: stage methods must not defer
across the call boundary, so `Run` owns the brackets.

Tool subprocesses move onto `internal/proc` so they spawn into a per-turn process group.

### Interruption record

One durable row per interruption:

| field | why |
|---|---|
| turn id, session id, wall clock, elapsed at cancel | correlation |
| stage at cancel | identifies which stage ignored `ctx`, from data rather than reading |
| tools completed and tools in flight | what the user actually got |
| side effects committed, from the tool-work ledger | the un-doable set, named explicitly |
| processes reaped: pids, group, outcome | proof the reap worked |
| quiesced within deadline, plus duration | the failure signal |

Cancellation is not complete when `CancelFunc` returns. It is complete when the process group is
confirmed gone and the loop's goroutines have returned, within a deadline. A cancel that does not
quiesce is an incident, recorded as such.

### What cancellation cannot do

A tool that already committed a side effect cannot be un-done. If `bash` ran or an email was sent,
cancelling the turn does not reverse it. The ledger records it and the truncated outcome names it.
This is a stated limit, not a gap to be closed later.

## Part 2: the listen loop

### Wake detection

VAD gates when whisper runs, so whisper is not transcribing silence. On a speech segment the
transcript is checked for the wake phrase, which is configuration rather than a trained model.

Exact-phrase matching on the transcript is normally an anti-pattern in this codebase. It is correct
here because a wake word is a literal token by definition, not a semantic judgement. It is recorded
as a deliberate exception so a later sweep does not "fix" it.

### Barge-in

While a turn is in flight, any speech segment is an interruption. The sequence is strictly ordered:

```
cancel -> reap -> verify quiesce -> record -> accept next utterance
```

Only after quiesce is verified does the session accept the next utterance. If quiesce fails, the
session refuses further barge-in and says so, rather than accumulating orphans behind a
working-looking prompt.

### Camera

A new `camera_capture` agent tool wrapping `internal/camera`, which today is reachable only from
`cmd/media`. "On user direction" becomes structural: the model calls the tool because the user asked,
and it is approval-gated like any other tool. No always-on video, no periodic stills.

## Part 3: `bundled-whisper.cpp`, a real sidecar

### What "sidecar" means, and why this is one

A sidecar is a process Kopos **ships, provisions and manages**. Something the operator installs
and points configuration at is an external dependency, and running it as a long-lived process does
not change its provenance. Naming an external dependency `bundled-` would assert "I came with
Kopos" when it did not, which is the class of lie this convention exists to prevent.

Whisper is currently an external dependency: `ResolveWhisperCPPExecutable` does
`exec.LookPath("whisper-cli", "whisper")`. This work makes it a real sidecar. The name earns itself.

### The `bundled-` prefix communicates three things

1. I came with Kopos.
2. This is the engine I am running.
3. I am **not** the operator's own installation of that engine.

The third is why both can coexist. `bundled-whisper.cpp` and an operator's `whisper-cli` are
different things and a transcript must say which produced it.

### Naming rule

**The sidecar gets a friendly name. The engine and model get explicit ones. No ambiguity is
permitted in the second.**

- Sidecar: `bundled-whisper.cpp`. The process. Lifecycle, health, logs, mechanic coverage.
- Model: the exact ggml file, pinned by bytes.

"No ambiguity" means four things:

1. **Required.** No default, no fallback model, no "whatever the server had loaded". Unset is
   rejected by `config validate`.
2. **Verified against reality.** Readiness probes the running sidecar and asserts the model it
   reports equals the pinned one. A mismatch fails closed and names both.
3. **Carried on every output.** A transcription record names the model that produced it, never just
   "whisper". A transcript from a swapped model must not be indistinguishable in forensics.
4. **True across sources.** If the operator's own whisper serves a request instead, the record says
   that. Provenance is never inferred.

### The bundled-sidecar contract

Every bundled sidecar satisfies all of this. It is a contract rather than whisper-specific advice
because the bundled/bundled-chat damage came from ad-hoc per-sidecar handling: writing
whisper-only rules would repeat the root cause one level up.

| # | Requirement | The failure it prevents |
|---|---|---|
| 1 | One name, defined once. No cross-package mirror held together by a drift test | `BundledChatRoutePrefix` lives in `core`, `SidecarChatProviderName` mirrors it in `llm`, and a drift test holds them equal because `core` cannot import `llm` |
| 2 | Artifacts pinned BY BYTES: Repo + File + SHA256 + (Revision or URL), the existing `GGUFSpec` shape | An unpinned artifact means "whatever was there", which is how a chat host served a 1.5B floor model |
| 3 | Provisioning is WIRED: a fetcher and a live caller, gated by a test that the caller exists | `ProvisionGPUBinary` shipped with the read side live and nothing ever fetching the artifact (KOP-56 (#289)) |
| 4 | Disabled by default, fail-quiet: active only when the flag is on AND the artifact is configured | `EffectiveChatHost` already does this; it is what keeps a half-configured host from half-starting |
| 5 | Coherence validated before runtime, in `config_validation_coherence.go` | `primary=bundled-chat` with `local_chat_host.enable=false` produced a 600s timeout instead of a config error |
| 6 | Readiness probes the ENDPOINT and reports what is actually loaded | Status reported healthy while the endpoint served a different model. Only `:PORT/v1/models` told the truth |
| 7 | Lifecycle through the existing machinery: start, health, quiesce, stop | Two sidecars with two lifecycles is the next drift |
| 8 | Mechanic coverage on day one | `capability_backends.go` already judges local speech backends; extend it rather than retrofit after a gap audit |
| 9 | Every output names the explicit engine and model | A record attributable only to "whisper" cannot be forensically trusted |

### Enforcement

A contract test enumerates the bundled sidecars and asserts each satisfies 1-9, in the enumeration
style this codebase already uses for the retention, boundary and mechanic-coverage registries. The
two llama.cpp hosts come under it as part of this work: a contract only the newest sidecar obeys is
not a contract, and the existing two are where the damage already is.

Anything that cannot satisfy a requirement carries a recorded exemption naming what can drift, not
silence.

### Why a sidecar is warranted at all

The current integration spawns `whisper-cli` per call, reloading a 150-500MB model every time. That
is fine for a file attachment and wrong for an always-on loop: the VAD fires on any ambient speech
(a television, a conversation in the next room), and each segment would spawn a process and reload a
model only to discover the wake phrase is absent. A resident model reduces the per-segment cost to
inference.

## Error handling

| Failure | Behaviour |
|---|---|
| Capture process dies | Log, retry with backoff, remain idle. Never exit the daemon |
| Whisper fails on a segment | Drop the segment. Never a fabricated or partial transcript |
| No wake phrase | No turn. Fail closed |
| Sidecar unreachable at startup | Fall back to exec-per-call and report it |
| Sidecar model mismatch | Fail closed. Do not transcribe against an unknown model |
| Cancel does not quiesce | Record the incident, refuse further barge-in, surface to the operator |

## Testing

- VAD and phrase matching: pure functions over fixture PCM and transcripts.
- Listen loop: scripted fake `Capture`. No live microphone in tests.
- Barge-in: start a turn that blocks, cancel it, assert the outcome is persisted truncated, the
  process group is reaped, and the interruption record carries the stage.
- Process groups: spawn a child that spawns a grandchild, cancel, assert both are gone. This fails
  today.
- Sidecar: model-mismatch readiness fails closed; fallback path is reported rather than silent.

## Out of scope

WebRTC, codecs, jitter and backpressure, remote clients, continuous vision, the phone channel,
speaker identification, multi-party diarization.

## Sequencing

1. **Turn closure and process groups.** Independently valuable: it fixes a present-tense leak where
   every cancelled turn loses its trace and orphans grandchildren.
2. **`bundled-whisper.cpp`**: pinned artifacts, wired provisioning, coherence, readiness that probes
   the endpoint, mechanic coverage. Plus the contract test, with the two llama.cpp hosts brought
   under it.
3. **ffmpeg decoupling**: one resolver, provider interface for audio capture, actionable readiness.
4. **Listen loop**: capture, VAD, wake detection, with turnkey defaults.
5. **Barge-in**, on top of 1.
6. **`camera_capture` tool.**

Estimate: 8-9 days. Two things carry the uncertainty.

Confirming every stage honours `ctx` is the first, and the interruption record's stage field is
designed to answer it from recorded data rather than by reading code.

Provisioning is the second, and it is the one to watch. `ProvisionGPUBinary` shipped with its read
side live and nothing ever fetching the artifact, which is exactly the failure requirement 3 of the
contract exists to prevent - a gate asserting the provisioner has a live non-test caller. Writing a
fetcher is easy; wiring it and proving it runs is the part that was skipped last time.
