# Piece B: macOS Native Speech Helper

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:subagent-driven-development. Steps use checkbox (`- [ ]`) syntax.

**Goal:** Local STT on macOS via a first-party helper wrapping the OS on-device recognizer, carrying the transparency principles honestly (not the dogmatic `bundled-<engine>.cpp` words). whisper stays the Linux/Windows sidecar; mac uses this.

**Architecture:** A tiny Swift helper (`roboticus-speech`) runs `SFSpeechRecognizer` with `requiresOnDeviceRecognition = true` and emits JSON naming the engine, locale model, and `on_device`. A Go `MacOSSpeechTranscriber` (`internal/voice`) shells out to it exactly as `MacOSSaySynthesizer` shells out to `say`, implementing `voice.Transcriber`. We ship a HELPER, not an engine+model: the recognizer and model are the OS's, and the naming/attribution say so. On-device is ENFORCED - a silent fall to Apple's server recognition is the lie-class the whisper attestation killed.

**Tech Stack:** Swift 6 (`Speech`/`AVFoundation`, present on the build+dev Mac), Go 1.26 (`internal/voice`), the `voice.Transcriber` contract, the bundled-sidecar contract.

**Depends on / spec:** `docs/superpowers/specs/2026-07-24-bundled-av-provisioning-design.md` (Piece B section - read its transparency principles; they are binding here).

## Global Constraints

- Gate: `just lint && go test -timeout 20m ./...`. Count issues with `--max-same-issues=0`.
- Architext-with-the-change; `architext validate .`; never `doctor --yes` alongside an edit. Index `counts` derive from the detail file's `scope` arrays.
- No `time.Sleep` in tests. No em-dashes in Go comments. No TODO/FIXME/HACK/XXX/STUB (also not the word "stub" in prose - the slop gate matches it; say "substitute"). Non-test Go files under 500 lines. Every exported symbol referenced. Truncate with `textutil.TruncateBytes`.
- **The transparency principles are binding, not aspirational:** the name is honest (helper over the OS recognizer, NOT `bundled-speech.cpp`); every `TranscriptionResult` names Apple's on-device recognizer and the locale model; `requiresOnDeviceRecognition = true` is enforced and a helper that cannot go on-device FAILS LOUD rather than using Apple's cloud; readiness probes real capability (authorized + locale model present), not binary existence.
- **The mac backend is a `voice.Transcriber`, never a model provider.** It must not appear in `cfg.Providers`, `models.*`, or any provider registry.
- **HARD LIMIT (state it, do not paper over it):** the "Speech Recognition" TCC grant is a system permission only a logged-in user gives; CI/automation/subagents cannot grant it, and system security settings must not be modified. So functional transcription is not unit-testable headlessly - the helper's authorization-denied path IS testable (it is the fail-loud path), and the Go backend is testable against a fake helper. The granted-permission transcription is an operator verification gate.

---

## File Structure

| File | Responsibility |
|---|---|
| `sidecars/speech/main.swift` (create) | The `roboticus-speech` helper: file -> on-device transcript as JSON, fail-loud |
| `sidecars/speech/build.sh` (create) | swiftc build recipe, invoked by CI and locally |
| `internal/voice/macos_speech.go` (create) | `MacOSSpeechTranscriber` implementing `Transcriber`, shelling to the helper |
| `internal/voice/macos_speech_test.go` (create) | Fake-helper: success attribution; on_device=false rejected; not-authorized classified |
| `internal/voice/types.go` (modify) | Backend name + alias normalization for the honest name |
| `internal/voice/service.go` (modify) | Select the mac Speech transcriber in the STT switch |
| `internal/voice/readiness.go` (modify) | Probe on-device availability when this backend is configured |
| `internal/core/config_*.go` (modify) | Default STT to this backend on darwin; coherence if needed |
| `internal/mechanic/capability_speech.go` (create) | Report unauthorized / unavailable on-device recognition as an actionable finding |
| `.github/workflows/release.yml` (modify) | A macOS runner job building `roboticus-speech`, shipped as `roboticus-speech-darwin-*` |
| `cmd/updatecmd/update_runtime.go` (modify) | Install the helper like the other bundled runtimes |
| `internal/bundledsidecar/contract.go` (modify) | The mac Speech helper's contract entry, evidence adapted honestly |

---

### Task 1: the Swift helper

**Files:** Create `sidecars/speech/main.swift`, `sidecars/speech/build.sh`

**Contract (the CLI the Go backend depends on):** TWO modes.
- `roboticus-speech status` prints authorization + on-device availability WITHOUT triggering the OS permission prompt, exit 0: `{"authorization": "authorized|denied|restricted|not_determined", "on_device_available": true, "locale": "en-US"}`. This feeds readiness and the pre-authorization warning - it must use `SFSpeechRecognizer.authorizationStatus()` (which does NOT prompt), never `requestAuthorization`.
- `roboticus-speech transcribe --locale <bcp47> <audiofile>` prints ONE JSON object on success, exit 0: `{"text": "...", "engine": "macos-speech", "recognizer": "SFSpeechRecognizer", "on_device": true, "locale": "en-US"}`. On failure exits non-zero with a JSON error `{"error": "...", "reason": "not_authorized|on_device_unavailable|unsupported_locale|decode_failed|..."}` on stderr. It MUST set `requiresOnDeviceRecognition = true` and, if the recognizer reports on-device is unavailable for the locale, exit `on_device_unavailable` rather than transcribing via Apple's servers.

The two-mode split is load-bearing for the operator's "warn before it pops up" requirement: `status` lets roboticus see `not_determined` and warn the user that a system prompt is coming BEFORE `transcribe` triggers it.

- [ ] **Step 1: write `main.swift`.** `status` subcommand: `SFSpeechRecognizer.authorizationStatus()` (no prompt) + `SFSpeechRecognizer(locale:).supportsOnDeviceRecognition`, print the status JSON. `transcribe` subcommand: `requestAuthorization` (this is the call that prompts - only reached in transcribe mode), then `SFSpeechURLRecognitionRequest(url:)` with `requiresOnDeviceRecognition = true` and `shouldReportPartialResults = false`; run the task, collect the final result, print the success JSON. On `authorizationStatus != .authorized` print `not_authorized` and exit non-zero. If `supportsOnDeviceRecognition == false`, exit `on_device_unavailable`. Small and single-purpose.
- [ ] **Step 2: write `build.sh`** - `swiftc -O -o "$OUT/roboticus-speech" main.swift` (link Speech/AVFoundation as needed), output path a parameter. Runs on this Mac (Swift 6.3.3).
- [ ] **Step 3: build it locally and smoke-test both no-prompt paths.** Run `build.sh`. Run `roboticus-speech status` and confirm it returns a status JSON WITHOUT any permission dialog appearing (it reports `not_determined` or the current state). Run `transcribe` against a wav and confirm the headlessly-reachable fail-loud path (`not_authorized` if ungranted). Record both. Do NOT claim transcription works - that needs the operator's grant.
- [ ] **Step 4: commit** `feat(speech): a first-party helper over the macOS on-device recognizer [no-arch]` (the helper alone records no Go arch fact; the flow lands with the backend in Task 2).

Note: `sidecars/speech/` is a new top-level dir for the non-Go helper. If the repo has a convention for non-Go bundled sources, follow it; otherwise this dir is the home and the CI job builds from it.

---

### Task 2: the Go transcriber backend

**Files:** Create `internal/voice/macos_speech.go`, `internal/voice/macos_speech_test.go`; modify `internal/voice/types.go`, `internal/voice/service.go`

**Interfaces:**
- Consumes: the helper CLI (Task 1); `voice.Transcriber`, `TranscriptionRequest`, `TranscriptionResult` (`internal/voice/types.go`); `classify`/`Failure*`.
- Produces: `type MacOSSpeechTranscriber`, `func NewMacOSSpeechTranscriber(cfg MacOSSpeechConfig) (*MacOSSpeechTranscriber, error)` implementing `Transcriber`; a resolver like `ResolveMacOSSayExecutable`; the honest backend-name constant.

- [ ] **Step 1: name it honestly.** Add the backend constant - `BackendMacOSSpeech = "macos_speech"` - and any aliases in `NormalizeBackend`. This is the friendly name; it is NOT `bundled-speech.cpp`. Read the naming rule in the spec's Piece B section before choosing.
- [ ] **Step 2: failing tests** against a FAKE helper (a tiny script the test writes and points the transcriber at, mirroring how other exec backends are faked): (a) helper prints the success JSON -> `Transcribe` returns a `TranscriptionResult` whose `Text` is the transcript AND whose `Backend`/`Model` name the macOS on-device recognizer and the locale (requirement 9, honest attribution - the model field says the OS recognizer, not a fake Roboticus model id); (b) helper reports `on_device: false` (or exits `on_device_unavailable`) -> `Transcribe` FAILS with a classified error naming that it refused to use Apple's server recognition (the enforced-on-device transparency guarantee); (c) helper exits `not_authorized` -> classified `FailureUnavailable` error the operator can act on; (d) unreachable/garbage helper output -> classified failure, never a fabricated transcript. Run RED.
- [ ] **Step 3: implement** by mirroring `MacOSSaySynthesizer` (`internal/voice/macos_say.go`): resolve the helper path, shell out with the audio written to a temp file (reuse `core.NewCaptureTempDir`), parse the JSON, ENFORCE `on_device == true` (reject otherwise), set the honest `Backend`/`Model`. Compile-time `var _ Transcriber = (*MacOSSpeechTranscriber)(nil)`.
- [ ] **Step 4: wire the switch.** Add the `BackendMacOSSpeech` case to `service.go`'s STT switch, building the transcriber. Run green.
- [ ] **Step 5: commit** with Architext (a new STT flow/backend) `feat(voice): macOS on-device Speech as a transcriber that names its engine and refuses the cloud`.

---

### Task 3: platform default, config, coherence

**Files:** modify `internal/core/config_subsystems.go` (or wherever `DefaultVoiceSTTBackend` lives), config docs; test

- [ ] **Step 1: failing test.** On darwin, the default local STT resolves to `macos_speech` (not whisper.cpp, which has no mac binary); on linux/windows the default stays what it is. If the default is platform-independent today, add a darwin-aware default via a `runtime.GOOS`-gated helper, tested by injecting GOOS if the code allows, or documented as darwin-only. Keep whisper the non-mac local default. Run RED, implement, green.
- [ ] **Step 2: coherence.** If selecting `macos_speech` on a non-darwin build is expressible, reject it at config-validate time with a message saying it is macOS-only (mirroring `validateVoiceCoherence`). Regenerate `docs/CONFIG.md` + embedded pack if any field text changed.
- [ ] **Step 3: commit** with Architext `feat(config): macOS defaults local STT to the on-device recognizer`.

---

### Task 4: readiness + mechanic coverage + the pre-authorization warning

**Files:** modify `internal/voice/readiness.go`; create `internal/mechanic/capability_speech.go` + test; the warning surface

The readiness/mechanic probes run the helper's `status` mode (no prompt), so they see `not_determined` vs `authorized` vs `denied` and on-device availability without ever surprising the user.

- [ ] **Step 1: failing tests.** (a) readiness reports a problem when `macos_speech` is configured but `status` reports not-authorized or on-device unavailable (probe real capability via the helper's `status` mode, not binary existence) - requirement 6; (b) the mechanic emits an actionable finding when Speech Recognition is unauthorized or on-device is unavailable, telling the operator to grant permission in System Settings. Model on `capability_ffmpeg.go`/`capability_embedder.go`; drive the tests through a seam/fake the way `capability_embedder` substitutes `buildEmbedder` (the real probe needs a Mac). Run RED.
- [ ] **Step 2: implement** readiness + the mechanic check; wire the check into `capabilityDomain.Repair` AND pin the wiring with a `Repair`-level test (the "wire pinned by no test" lesson). Run green.
- [ ] **Step 3: the pre-authorization warning (operator requirement: warn before the prompt pops up).** When `macos_speech` is the selected STT backend and the helper's `status` reports `not_determined`, roboticus must PROACTIVELY warn the user - before any transcription triggers the OS dialog - that macOS will show a one-time "Speech Recognition" permission prompt on first use, why (on-device local transcription), and that declining leaves local STT unavailable. Emit it once via the same surface the daemon uses for other first-run/operator notices (grep for how `embedder_upgrade_prompt.go` publishes `config.embedder_upgrade` on the event bus, and follow that pattern - a one-time notice keyed in `runtime_settings` so it is not repeated). A failing test: with the backend selected and status `not_determined`, the warning is published exactly once; when already `authorized`, it is not published. Run RED, implement, green.
- [ ] **Step 4: commit** `feat(voice,mechanic): mac Speech readiness probes on-device availability, and the user is warned before the permission prompt`.

---

### Task 5: CI packaging + installer

**Files:** modify `.github/workflows/release.yml`, `cmd/updatecmd/update_runtime.go`

- [ ] **Step 1: the macOS runner job.** Add a job on `macos-latest` (or the repo's pinned macOS runner) that runs `sidecars/speech/build.sh` for arm64 and x64, producing `roboticus-speech-darwin-arm64` / `-x64`, uploaded as release assets. This is the ONE place the pipeline needs a Mac; keep it minimal and isolated from the ubuntu cross-package jobs. State in the job comment WHY a Mac runner (Speech.framework is macOS-only) so a maintainer does not "simplify" it onto ubuntu.
- [ ] **Step 2: the installer.** Add the helper to `update_runtime.go` following the `bundledSidecarRuntime` pattern already there (the embedder and whisper share it) - `assetPrefix: "roboticus-speech"`, its own subdir, installed to where the Go backend resolves it. Ad-hoc signing already covers it (`ensureBundledRuntimeSigned` path).
- [ ] **Step 3: verify** `go build ./...`, `GOOS=windows go build ./...`, and that the Go backend's helper-resolution path matches where the installer places it. The CI job itself cannot run here; the YAML mirrors the existing structure and the local build.sh proves the build command. Commit with Architext (deployment topology: a new runtime asset + a mac build job) `feat(release): build and ship the macOS Speech helper`.

---

### Task 6: the contract entry + full gate

**Files:** modify `internal/bundledsidecar/contract.go`

- [ ] **Step 1: register the mac Speech helper** as an entry in the bundled registry, with evidence ADAPTED HONESTLY (read the spec's contract-coherence note): OneName -> the honest name symbol; PinnedArtifact -> pins the HELPER we ship (its build reproducibility / a checked-in expectation), NOT a model, with a note that the engine+model are the OS's; ProvisioningWired -> the installer chain; ReadinessProbesEndpoint -> the on-device availability probe (Task 4); LoudFallback -> the enforced-on-device refusal test (Task 2b); MechanicCoverage -> `capability_speech` witness (Task 4); OutputNamesEngineAndModel -> the attribution test (Task 2a). Where a requirement genuinely does not map the same way whisper's does (e.g. there is no downloaded engine model to pin), record a JUSTIFIED exemption naming what can drift - never force a false witness. Update the exemption ratchet if you add one.
- [ ] **Step 2: prove it bites.** A mutation - drop the on-device enforcement, or point the attribution at a fake model - must redden the relevant requirement for this entry. Include the RED/GREEN.
- [ ] **Step 3: full gate.** `just lint && go test -timeout 20m ./...` exit 0. `architext validate .`. Slop gates green (watch the "stub" prose word). Commit with Architext `feat(bundledsidecar): the macOS Speech helper under the contract, on its honest terms`.

---

## Self-Review

Covers the mac half of local STT with the transparency principles the operator required, adapted rather than dogmatically templated: the name says helper-over-OS-recognizer (Task 2 step 1), attribution names Apple's on-device recognizer truthfully (Task 2b/6), on-device is enforced against a silent cloud fallback (Task 2 + the LoudFallback contract cell), readiness probes real capability (Task 4). The `voice.Transcriber` one-shot interface makes file transcription the complete contract implementation; streaming is honestly deferred to Part 4, not half-promised. The TCC-grant limit is stated as an operator verification gate, not papered over. The "wire pinned by no test" lesson from the embedder work is applied in Task 4 step 2. Type consistency: the backend name constant (Task 2.1) is consumed by the switch (2.4), the default (3), readiness (4) and the contract (6); the helper CLI contract (Task 1) is what the Go backend (Task 2) parses and the CI job (Task 5) builds.
