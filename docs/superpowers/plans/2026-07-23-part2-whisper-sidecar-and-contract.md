# Part 2: bundled-whisper.cpp Sidecar and the Bundled-Sidecar Contract

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax.

**Goal:** Make whisper a real bundled sidecar Kopos ships, provisions and manages, and pull it plus the two existing llama.cpp hosts under one enforced contract.

**Architecture:** whisper is currently an external dependency: `voice.ResolveWhisperCPPExecutable` does `exec.LookPath("whisper-cli","whisper")` and every call spawns a fresh process, reloading a 150-500MB model. This part adds `bundled-whisper.cpp`: a pinned artifact provisioned like the chat GGUF, a `whisper-server` process the daemon owns behind a stable loopback port, an endpoint-probing readiness check, coherence validation, and mechanic coverage. A `TestBundledSidecarContract` enumerates all bundled sidecars and asserts nine requirements; the chat and embedder hosts come under it too. whisper NEVER enters the model/provider namespace: it stays a `voice.Transcriber`.

**Tech Stack:** Go 1.26, whisper.cpp `whisper-server`, the `GGUFSpec`+`ProvisionGGUF` substrate, the sidecar lifecycle pattern in `internal/daemon/chat_sidecar.go`, SQLite.

## Global Constraints

- Gate: `just lint && go test -timeout 20m ./...`. `just lint` = go vet + `scripts/check-test-sleeps.sh` + golangci-lint. Count issues with `golangci-lint run --max-same-issues=0`.
- A file added/deleted under `internal/` or `cmd/` requires a staged `docs/architext/data/` change in the SAME commit, or `[no-arch]` in the message. After editing Architext data: `architext validate .`; never `architext doctor --yes` in the same breath (it reverts unstaged edits).
- No `time.Sleep` in tests. No em-dashes in Go comments. No TODO/FIXME/HACK/XXX/STUB. Non-test Go files under 500 lines. Every exported symbol referenced. Truncate with `textutil.TruncateBytes`.
- **Naming rule (load-bearing for this part):** the sidecar's friendly name is `bundled-whisper.cpp`, defined ONCE, in `internal/voice`. The engine/model is the exact ggml file, pinned by bytes. No synthetic provider, no route prefix, no cross-package name mirror held together by a drift test.
- whisper must never appear in `cfg.Providers`, `models.primary`, or `models.fallbacks`. It is an STT backend, not a model route.
- Migrations sequential; highest is `097_turn_interruptions.sql`, next is `098` (only if a table is needed; this part likely needs none).

---

## File Structure

| File | Responsibility |
|---|---|
| `internal/voice/whisper_server.go` (create) | `WhisperServerTranscriber`: a `Transcriber` backed by the running sidecar |
| `internal/voice/whisper_server_test.go` (create) | Transcribe against a fake HTTP endpoint; model-mismatch fails closed |
| `internal/voice/whisper_spec.go` (create) | The pinned artifact spec (repo/file/sha256/revision-or-url) and `IsConfigured` |
| `internal/voice/readiness.go` (modify) | Add a whisper-sidecar readiness branch that probes the endpoint |
| `internal/daemon/whisper_sidecar.go` (create) | Daemon lifecycle: provision, start, health, quiesce, restart. Mirrors `chat_sidecar.go` |
| `internal/daemon/whisper_sidecar_test.go` (create) | Lifecycle: unprovisioned stays down; model mismatch refuses |
| `internal/core/config_channels.go` (modify) | `[voice]` gains `whisper_sidecar_enable` and a pinned-spec sub-block |
| `internal/core/config_validation_coherence.go` (modify) | Reject enabled-but-unconfigured whisper sidecar before runtime |
| `internal/mechanic/capability_backends.go` (modify) | Extend the local-speech-backend check to the sidecar, loud on fallback |
| `internal/bundledsidecar/contract.go` (create) | The bundled-sidecar registry: one entry per sidecar, nine-requirement shape |
| `internal/bundledsidecar/contract_test.go` (create) | `TestBundledSidecarContract`: every entry satisfies all nine |
| `docs/architext/data/nodes.json` etc. (modify) | Record the new sidecar node and its trust boundary |

---

### Task 1: The pinned whisper artifact spec

The model must be pinned by bytes, required, and never defaulted. This is the "no ambiguity" rule, requirement 2 of the contract.

**Files:**
- Create: `internal/voice/whisper_spec.go`, `internal/voice/whisper_spec_test.go`

**Interfaces:**
- Produces: `type WhisperSpec struct { Repo, File, SHA256, Revision, URL, ModelName string }`, `func (WhisperSpec) IsConfigured() bool`

- [ ] **Step 1: failing test.** Mirror `internal/llm/chat_sidecar_test.go`'s `IsConfigured` cases: a spec is configured only with Repo+File+SHA256 AND (Revision OR URL); a zero/partial spec is the disabled signal, not an error. Assert `ModelName` is required too, because it is what every transcript names. Run, confirm RED.
- [ ] **Step 2: implement `WhisperSpec` and `IsConfigured`**, copying the shape of `GGUFSpec.IsConfigured` (`internal/llm/chat_sidecar.go:61`) exactly, plus the `ModelName != ""` clause.
- [ ] **Step 3: green, commit** `feat(voice): the whisper model is pinned by bytes and always named`.

---

### Task 2: WhisperServerTranscriber

**Files:**
- Create: `internal/voice/whisper_server.go`, `internal/voice/whisper_server_test.go`

**Interfaces:**
- Consumes: `WhisperSpec` (Task 1); `voice.Transcriber` (exists, `internal/voice/types.go:182`); `voice.TranscriptionRequest`/`TranscriptionResult` (exist)
- Produces: `func NewWhisperServerTranscriber(baseURL, modelName string, hc *http.Client) *WhisperServerTranscriber`; it implements `Transcriber`

- [ ] **Step 1: failing tests** against an `httptest.Server`:
  - a successful POST returns the transcript, and the returned `TranscriptionResult` names the configured model (contract requirement 9);
  - the server reporting a DIFFERENT loaded model than configured makes `Transcribe` return an error naming BOTH (requirement 2, fail closed); this is the floor-model failure and must be a hard test;
  - a 5xx or unreachable endpoint returns a classified `FailureBackendFailed`/`FailureUnavailable`, never a fabricated transcript.
  Run, confirm RED.
- [ ] **Step 2: implement.** POST audio to `baseURL` + whisper-server's transcription path, parse the JSON, and BEFORE returning, assert the server's reported model equals `modelName`. On mismatch, `classify(FailureBackendFailed, fmt.Errorf("whisper sidecar loaded %q, config pins %q; refusing to transcribe against an unknown model", got, modelName))`. Set the result's model field to `modelName`.
- [ ] **Step 3: green, commit** `feat(voice): a sidecar-backed transcriber that verifies its own model`.

---

### Task 3: config surface + coherence

**Files:**
- Modify: `internal/core/config_channels.go` (add fields to `VoiceRuntimeConfig`: `WhisperSidecarEnable bool`, and a `WhisperSidecar` sub-struct mirroring the pinned-spec fields), `internal/core/config_validation_coherence.go`
- Test: `internal/core/config_validation_coherence_test.go`

**Interfaces:**
- Consumes: `WhisperSpec.IsConfigured` (Task 1)
- Produces: config fields; a coherence rule

- [ ] **Step 1: failing test** in the coherence test file: a config with `WhisperSidecarEnable = true` but an unconfigured spec (missing sha256, or missing model name) must be REJECTED by `validateModelsCoherence` (or a new sibling `validateVoiceCoherence`) with a message naming the fix. This is the `primary=bundled-chat`+`enable=false` class: reject before the long runtime wait. Run RED.
- [ ] **Step 2: implement** the fields and the coherence rule, following `validateModelsCoherence` (`internal/core/config_validation_coherence.go:38`) exactly in structure.
- [ ] **Step 3: green.** Regenerate the config doc: `go run ./cmd/gen-config-doc > docs/CONFIG.md`, then `bash scripts/gen-embedded-pack.sh` (the new fields must appear, and the embedded-pack test enforces it).
- [ ] **Step 4: commit** with Architext (config fields are architecture): add a `bugFixes`/feature entry, `architext validate .`, then `feat(config): the whisper sidecar is enabled and pinned in [voice]`.

---

### Task 4: daemon lifecycle

**Files:**
- Create: `internal/daemon/whisper_sidecar.go`, `internal/daemon/whisper_sidecar_test.go`

**Interfaces:**
- Consumes: `WhisperSpec`, `llm.ProvisionGGUF` (`internal/llm/embedder_gguf.go:102`), `llm.SidecarBaseURL`, the lifecycle pattern in `internal/daemon/chat_sidecar.go`
- Produces: `func (d *Daemon) startWhisperSidecar(ctx context.Context)`, called from wherever `startChatSidecar` is called

- [ ] **Step 1: failing tests.** (a) enabled + provisioned + a fake reachable server -> the transcriber the daemon exposes is the sidecar-backed one; (b) enabled but the artifact is NOT provisioned -> the sidecar stays down and readiness reports it, the daemon does not crash (requirement 4, disabled-by-default/fail-quiet); (c) `startWhisperSidecar` on a disabled config is a no-op. Run RED.
- [ ] **Step 2: implement** by mirroring `startChatSidecar`/`launchChatSidecar` (`internal/daemon/chat_sidecar.go:40`): resolve the spec, provision the artifact if absent (WIRE the fetcher AND call it -- requirement 3, the KOP-56 (#289) failure), start `whisper-server` on its own loopback port under a cancelable child ctx joined to the daemon WaitGroup, restart-capable behind the stable port. Whisper gets its OWN port constant, distinct from the chat sidecar's `DefaultChatSidecarPort = 11436`.
- [ ] **Step 3: green.** Prove provisioning is wired, not dead: a test that the provisioner has a live (non-test) caller. This is requirement 3 made executable.
- [ ] **Step 4: commit** with Architext node for the sidecar process: `feat(daemon): bundled-whisper.cpp is provisioned, started and owned by the daemon`.

---

### Task 5: readiness probes the endpoint, mechanic covers it

**Files:**
- Modify: `internal/voice/readiness.go`, `internal/mechanic/capability_backends.go`
- Test: `internal/voice/readiness_test.go`, `internal/mechanic/*_test.go`

**Interfaces:**
- Consumes: the sidecar base URL and configured model name
- Produces: a readiness branch; a mechanic check

- [ ] **Step 1: failing tests.** (a) `LocalBackendProblems` reports the whisper SIDECAR as broken when the endpoint is unreachable OR reports a different model than pinned (requirement 6, probe reality not config); (b) when the sidecar is unresolvable and the code falls back to exec-per-call, readiness and the mechanic SAY SO -- a silent degrade is a finding (the loud-fallback rule); (c) the mechanic's speech-backend check counts the sidecar. Run RED.
- [ ] **Step 2: implement.** Add the sidecar branch to `LocalBackendProblems`, probing `SidecarBaseURL(port)` for the loaded model and comparing to the pinned name. Extend `capability_backends.go`'s existing `voice.LocalBackendProblems` consumer (`internal/mechanic/capability_backends.go:43`) so the new branch is covered on day one (requirement 8).
- [ ] **Step 3: green, commit** `feat(voice,mechanic): whisper readiness probes the endpoint and the mechanic sees the sidecar`.

---

### Task 6: the bundled-sidecar contract

**Files:**
- Create: `internal/bundledsidecar/contract.go`, `internal/bundledsidecar/contract_test.go`

**Interfaces:**
- Produces: `type Sidecar struct { Name string; ... }`, `var Bundled []Sidecar`, and a contract test

- [ ] **Step 1: write the registry.** `Bundled` enumerates the three sidecars: `bundled-llama.cpp` (embedder), `bundled-llama.cpp` (chat), `bundled-whisper.cpp`. Each entry carries the facts the nine requirements assert against: name-defined-once (a single source symbol), pinned-artifact fields, a provisioner symbol name, a readiness symbol name, a coherence rule presence, a mechanic-coverage presence. Model this on `internal/redact/boundary_registry.go` and `internal/mechanic/coverage_registry.go` -- enumerate reality, require every entry classified.
- [ ] **Step 2: write `TestBundledSidecarContract`.** For each entry assert all nine requirements from the spec's Part 3 table. Requirements that can be checked structurally (name defined once via AST; provisioner has a non-test caller; artifact fields non-empty) are checked; requirements that are properties of behaviour reference the test that proves them. Anything a sidecar cannot satisfy carries a recorded exemption naming what can drift -- never silence. Run; it will likely fail first on the two llama.cpp hosts, which is the point.
- [ ] **Step 3: bring the llama.cpp hosts under the contract.** Fix each real gap the test surfaces (or record a justified exemption). Do NOT weaken the test to make them pass.
- [ ] **Step 4: green, commit** with Architext: `feat(bundledsidecar): one contract every bundled sidecar obeys, llama.cpp hosts included`.

---

### Task 7: full gate

- [ ] `just lint && go test -timeout 20m ./...` exit 0.
- [ ] `go test . -run 'TestSlopAudit|TestSlopRatchet' -count=1` green (convert any em-dashes rather than baselining).
- [ ] The whisper lifecycle and contract tests 5x each (provisioning and process lifecycle are timing-adjacent).
- [ ] Commit fixes.

---

## Self-Review

Covers spec Part 3 (the sidecar and its contract). The nine contract requirements map to Tasks 1 (pin), 3 (coherence), 4 (provisioning wired + fail-quiet), 5 (readiness probes reality + loud fallback + mechanic coverage), 6 (one name, artifact pinned, output names engine+model, contract test). The structural win -- whisper stays a `Transcriber`, never a provider -- is enforced by the Global Constraint that it not appear in `cfg.Providers`/`models.*`, checkable by grep in Task 6's contract test. No placeholder steps: where a task says "mirror `startChatSidecar`", it names the exact function and file to copy the shape from, which in an existing codebase is the correct instruction. Type consistency: `WhisperSpec` (Task 1) is consumed unchanged in Tasks 2-4; `NewWhisperServerTranscriber` (Task 2) is what Task 4's daemon wires and Task 5's readiness probes.
