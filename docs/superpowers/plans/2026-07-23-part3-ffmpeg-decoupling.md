# Part 3: ffmpeg Decoupling

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax.

**Goal:** ffmpeg stays an external prerequisite, but nothing is tightly coupled to it: audio capture goes behind a provider interface, the duplicate resolvers collapse to one, and a missing ffmpeg produces an actionable readiness failure the mechanic can act on.

**Architecture:** ffmpeg is resolved by `exec.LookPath` in TWO near-identical `resolveFFmpegExecutable` functions (`internal/mediadevices/avfoundation.go:87`, `internal/voice/ffmpeg_avfoundation.go:105`), and used directly for capture, camera stills and audio normalisation. `internal/camera` already models the right shape: a `Provider` interface (`internal/camera/types.go:98`) with TWO real implementations and a `Service` over `map[string]Provider`. This part gives audio capture the same shape so ffmpeg can later be swapped for a native path or a minimal build as a new provider, not a refactor. Roboticus is not sold, so the GPL/LGPL question that would force bundling does not apply; the decision rests on merit and is "prerequisite, decoupled."

**Tech Stack:** Go 1.26, ffmpeg (external), the `internal/camera` provider pattern.

## Global Constraints

- Gate: `just lint && go test -timeout 20m ./...`. Count issues with `--max-same-issues=0`.
- Architext-with-the-change hook; `[no-arch]` for pure behaviour corrections. `architext validate .` after data edits; never `doctor --yes` alongside an edit.
- No `time.Sleep` in tests. No em-dashes in Go comments. No unfinished-work markers. Non-test files under 500 lines. Every exported symbol referenced.
- An interface with a single implementation is the camouflage this codebase deletes (see the deleted `stage_deps.go`). The audio-capture interface is justified ONLY because ffmpeg is one implementation and a future native/minimal build is a real second -- so the interface must be shaped to admit that second, not built as decoration.

---

## File Structure

| File | Responsibility |
|---|---|
| `internal/mediadevices/ffmpeg_resolve.go` (create) | The ONE ffmpeg resolver, shared |
| `internal/mediadevices/avfoundation.go` (modify) | Call the shared resolver |
| `internal/voice/ffmpeg_avfoundation.go` (modify) | Call the shared resolver |
| `internal/audiocapture/provider.go` (create) | `Provider` interface + `Service`, modelled on `internal/camera` |
| `internal/audiocapture/ffmpeg_avfoundation.go` (create) | The ffmpeg-backed provider |
| `internal/audiocapture/provider_test.go` (create) | Interface conformance, and that a missing ffmpeg is actionable |
| `internal/mechanic/capability_backends.go` (modify) | ffmpeg-missing produces an install suggestion, not a dead end |

---

### Task 1: one ffmpeg resolver

**Files:**
- Create: `internal/mediadevices/ffmpeg_resolve.go`, `internal/mediadevices/ffmpeg_resolve_test.go`
- Modify: `internal/mediadevices/avfoundation.go:87`, `internal/voice/ffmpeg_avfoundation.go:105`

**Interfaces:**
- Produces: `func ResolveFFmpeg(configured string) (string, error)` in `mediadevices`

- [ ] **Step 1: read both existing resolvers** and confirm they are equivalent (configured path stat-checked first, then `LookPath("ffmpeg")`). Note any difference; if they diverge, the shared one must preserve the stricter behaviour and the report must say which.
- [ ] **Step 2: failing test** for `ResolveFFmpeg`: a configured path that exists is returned; a configured path that does not exist errors naming it; an empty configured value falls back to PATH; absent from PATH returns a classified error whose message names the install command (`brew install ffmpeg`), because a bare "not found on PATH" is the dead end this part removes. Run RED.
- [ ] **Step 3: implement** the shared resolver. `internal/voice` already imports nothing that forbids depending on `internal/mediadevices`; verify no import cycle (`go list -deps`), and if one exists, put the resolver in a leaf package both can import instead, reporting the choice.
- [ ] **Step 4: repoint both call sites** at `ResolveFFmpeg` and delete the two private copies. This removes the duplication `architecture_rules.md` §6.3 forbids.
- [ ] **Step 5: green, commit** `refactor(mediadevices): one ffmpeg resolver, not two [no-arch]` (or with Architext if a package moved).

---

### Task 2: audio capture behind a provider

**Files:**
- Create: `internal/audiocapture/provider.go`, `internal/audiocapture/ffmpeg_avfoundation.go`, `internal/audiocapture/provider_test.go`

**Interfaces:**
- Consumes: `mediadevices.ResolveFFmpeg` (Task 1)
- Produces: `type Provider interface { Stream(ctx, opts) (<-chan Frame, error) }`, `type Service`, `func NewService(cfg, map[string]Provider) *Service`, `type FFmpegAVFoundationProvider`

- [ ] **Step 1: define the interface FIRST, shaped for the second implementation.** Read `internal/camera/types.go:98` and `internal/camera/service.go:17` and follow that exact shape. The interface is a streaming capture (`Part 4` consumes PCM frames), so it yields a channel of frames plus an error, not a one-shot. The opts must be provider-agnostic (device, sample rate, channels) -- nothing ffmpeg-specific in the interface, or a native provider could not implement it.
- [ ] **Step 2: failing tests.** (a) `FFmpegAVFoundationProvider` conforms to `Provider` (compile-time `var _ Provider`); (b) with ffmpeg absent, `NewService`/`Stream` returns the actionable error from Task 1, not a panic and not a silent empty stream; (c) `Service` selects a provider by name and errors clearly on an unknown one. Run RED.
- [ ] **Step 3: implement.** The ffmpeg provider spawns ffmpeg reading avfoundation and pipes raw PCM to a frame channel. Reuse the existing capture argv logic in `internal/voice/ffmpeg_avfoundation.go` rather than reinventing it. NOTHING ffmpeg-specific crosses the `Provider` boundary.
- [ ] **Step 4: green, commit** with Architext (new package + capture data flow): `feat(audiocapture): capture behind a provider interface ffmpeg is only one of`.

---

### Task 3: the mechanic offers the install

**Files:**
- Modify: `internal/mechanic/capability_backends.go`
- Test: `internal/mechanic/*_test.go`

**Interfaces:**
- Consumes: `mediadevices.ResolveFFmpeg`

- [ ] **Step 1: failing test.** When ffmpeg is unresolvable, the capability domain reports a finding whose remediation names `brew install ffmpeg` (or the platform equivalent), not `ffmpeg executable not found on PATH` as a terminal state. This is the turnkey-adjacent behaviour: one clear prompted step instead of a dead end. Run RED.
- [ ] **Step 2: implement** the check in the capability domain, using `ResolveFFmpeg`'s classified error.
- [ ] **Step 3: green, commit** `feat(mechanic): a missing ffmpeg is an actionable finding, not a dead end`.

---

### Task 4: full gate

- [ ] `just lint && go test -timeout 20m ./...` exit 0.
- [ ] `go test . -run 'TestSlopAudit_NoDeadExportedSymbols' -count=1` green -- the new `audiocapture` exports must be referenced (the ffmpeg provider references the interface; Part 4 will reference the Service, so a `var _ Provider` plus the Service's own test keeps them live now).
- [ ] Confirm the two old `resolveFFmpegExecutable` functions are gone: `grep -rn resolveFFmpegExecutable --include=*.go internal/` returns nothing.
- [ ] Commit fixes.

---

## Self-Review

Covers spec Part 3's ffmpeg-decoupling section: one resolver (Task 1), provider interface modelled on `internal/camera` (Task 2), actionable readiness (Task 3). The YAGNI risk -- a single-implementation interface -- is met head-on: the interface is shaped in Task 2 step 1 specifically to admit a native/minimal-build second provider, and the plan says so. The audio provider's streaming shape is deliberate because Part 4's listen loop consumes a frame channel; a one-shot capture interface would force Part 4 to bypass it. No placeholders: Task 2 names the exact camera files to model. Type consistency: `mediadevices.ResolveFFmpeg` (Task 1) is the sole resolver used in Tasks 2 and 3; `audiocapture.Provider`/`Service` (Task 2) are what Part 4 will consume.
