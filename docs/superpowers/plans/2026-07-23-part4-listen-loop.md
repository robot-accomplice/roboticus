# Part 4: The Listen Loop

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax.

**Goal:** Always-on local listening: a VAD gates when whisper runs, a wake phrase triggers a turn, and the utterance enters the pipeline through the one canonical seam. Turnkey defaults so `[listen] enabled = true` just works.

**Architecture:** A new `internal/listen` package owns a capture -> VAD -> wake-detect -> dispatch loop. It produces a `pipeline.Input` and hands it to the runner. It adds NO pipeline concept: the only pipeline-facing call is `mediaingress.Prepare` (`internal/mediaingress/prepare.go:25`), described in its own source as "the canonical pipeline-facing representation of a surface message" and already used by daemon handlers. Capture comes from `audiocapture.Provider` (Part 3), transcription from the `voice.Transcriber` the daemon exposes (Part 2's sidecar when configured). This satisfies the KOP-36 (#268) requirement that ingestion route through the pipeline, not be bolted onto a channel.

**Tech Stack:** Go 1.26, `internal/audiocapture` (Part 3), `internal/voice` (Part 2), `internal/mediaingress`, `internal/pipeline`.

**Depends on:** Part 2 (whisper sidecar transcriber) and Part 3 (`audiocapture.Provider`). Can be built against the exec-per-call transcriber and the ffmpeg provider if 2/3 are not yet merged, but the turnkey defaults assume the sidecar.

## Global Constraints

- Gate: `just lint && go test -timeout 20m ./...`. Count issues with `--max-same-issues=0`.
- Architext-with-the-change hook. `architext validate .`; never `doctor --yes` alongside an edit.
- No `time.Sleep` in tests -- the loop is tested against a SCRIPTED fake capture, never a live mic; poll conditions. No em-dashes in Go comments. No unfinished markers. Non-test files under 500 lines. Every exported symbol referenced. Truncate with `textutil.TruncateBytes`.
- **The single pipeline seam:** the loop reaches the pipeline ONLY through `mediaingress.Prepare` -> `pipeline.Input` -> the runner. No second path, no channel-specific ingestion. A grep in the final task asserts `internal/listen` imports `mediaingress` and does NOT construct `pipeline.Input` fields by hand in a way that bypasses `Prepare`.
- **Exact-phrase wake matching is a DELIBERATE, RECORDED exception** to the repo's semantic-over-string-matching rule: a wake word is a literal token by definition, not a semantic judgement. The exception is documented in code so a later sweep does not "fix" it.

---

## File Structure

| File | Responsibility |
|---|---|
| `internal/listen/vad.go` (create) | Energy + zero-crossing gate; pure function over PCM |
| `internal/listen/vad_test.go` (create) | Speech vs silence over fixture PCM |
| `internal/listen/wake.go` (create) | Transcript -> phrase match -> hit/miss; pure |
| `internal/listen/wake_test.go` (create) | Phrase present/absent, phrase stripping |
| `internal/listen/session.go` (create) | The loop: capture -> VAD -> wake -> dispatch |
| `internal/listen/session_test.go` (create) | Scripted-capture end to end, no live mic |
| `internal/core/config_channels.go` (modify) | `[listen]` config with turnkey defaults |
| `internal/daemon/*.go` (modify) | Start the listen session when enabled |

---

### Task 1: VAD as a pure function

**Files:** Create `internal/listen/vad.go`, `internal/listen/vad_test.go`

**Interfaces:** Produces `func DetectSpeech(frame []int16, cfg VADConfig) bool` and a segmenter `type Segmenter` that turns a frame stream into speech segments.

- [ ] **Step 1: failing tests** over fixture PCM: a silent frame is not speech; a frame above the energy floor with sufficient zero-crossings is speech; the segmenter emits one segment per contiguous speech run with a configurable hangover so a brief pause mid-utterance does not split it. Run RED.
- [ ] **Step 2: implement** energy + zero-crossing detection. Pure, no I/O, no dependency but the stdlib -- so `internal/vecmath`-style classification in the mechanic registry is `coverageStateless`.
- [ ] **Step 3: green, commit** `feat(listen): voice-activity detection gates when transcription runs [no-arch]`.

---

### Task 2: wake detection

**Files:** Create `internal/listen/wake.go`, `internal/listen/wake_test.go`

**Interfaces:** Produces `func MatchWake(transcript, phrase string) (remainder string, matched bool)`

- [ ] **Step 1: failing tests.** The phrase present at the start returns the remainder with the phrase stripped and `matched=true`; the phrase absent returns `matched=false` and no turn; matching is case- and punctuation-insensitive but is an exact PHRASE match, not a fuzzy one. Run RED.
- [ ] **Step 2: implement**, with a doc comment stating plainly that exact-phrase matching is the deliberate exception to the semantic-matching rule and why (a wake token is literal). Run green.
- [ ] **Step 3: commit** `feat(listen): wake-phrase detection, the one deliberate exact-match [no-arch]`.

---

### Task 3: the session loop

**Files:** Create `internal/listen/session.go`, `internal/listen/session_test.go`

**Interfaces:**
- Consumes: `audiocapture.Provider` (Part 3), `voice.Transcriber` (Part 2), `mediaingress.Prepare`, a pipeline runner func
- Produces: `type Session`, `func NewSession(deps) *Session`, `func (s *Session) Run(ctx) error`

- [ ] **Step 1: failing test** against a SCRIPTED fake `audiocapture.Provider` that yields canned PCM segments and a fake `Transcriber` returning canned transcripts: given a segment whose transcript carries the wake phrase, the session calls `mediaingress.Prepare` with the stripped remainder and dispatches ONE `pipeline.Input`; given a segment with no wake phrase, it dispatches nothing (fail-closed). No live mic, no sleep -- drive the fake and poll the dispatch record. Run RED.
- [ ] **Step 2: implement** the loop: pull frames from the provider, segment via the VAD, transcribe each segment, `MatchWake`, and on a hit call `mediaingress.Prepare(ctx, cfg, remainder, nil)` then hand the result to the runner as a `pipeline.Input`. Capture-process death is logged and retried with backoff; the session stays idle rather than exiting (the error-handling table in the spec). A whisper failure drops the segment, never a fabricated transcript.
- [ ] **Step 3: green.** Verify the single-seam constraint: the session builds its `pipeline.Input` from the `mediaingress.Result`, not by hand-filling fields that bypass `Prepare`.
- [ ] **Step 4: commit** with Architext (new ingestion flow into the pipeline): `feat(listen): an always-on session that feeds the pipeline through the one seam`.

---

### Task 4: config + turnkey defaults + daemon wiring

**Files:** Modify `internal/core/config_channels.go`, the daemon start path
**Test:** config default test, daemon start test

- [ ] **Step 1: failing test.** `[listen] enabled = true` with everything else unset resolves to working defaults: a default input device (auto-selected), a shipped wake phrase, the sidecar transcriber. Assert the defaults are non-empty and coherent -- this is the turnkey constraint made executable. Run RED.
- [ ] **Step 2: implement** the config fields with defaults, and start the session from the daemon when enabled, joined to the daemon WaitGroup for clean shutdown. Regenerate `docs/CONFIG.md` and the embedded pack.
- [ ] **Step 3: green, commit** with Architext: `feat(config,daemon): [listen] enabled is one flag, defaults do the rest`.

---

### Task 5: full gate

- [ ] `just lint && go test -timeout 20m ./...` exit 0.
- [ ] `grep -rn "pipeline.Input{" internal/listen/` -- any hand-built Input must derive from a `mediaingress.Result`, not bypass `Prepare`.
- [ ] Slop gates green; convert em-dashes rather than baselining.
- [ ] Commit fixes.

---

## Self-Review

Covers spec Part 2 (the listen loop). The single-seam requirement is enforced twice: as a Global Constraint and as an explicit grep in Task 5. VAD and wake are pure functions (Tasks 1-2), tested without I/O; the loop (Task 3) is tested against scripted fakes with no live mic and no sleep, honouring the test-hygiene gates. The exact-match exception is recorded in code (Task 2) so it survives a future slop sweep. Turnkey (Task 4) is executable, not aspirational. Dependencies on Parts 2 and 3 are stated in the header. Type consistency: `audiocapture.Provider` and `voice.Transcriber` are consumed as defined in Parts 3 and 2; `mediaingress.Prepare`'s existing signature (`ctx, cfg, content, []channel.MediaAttachment`) is used unchanged.
