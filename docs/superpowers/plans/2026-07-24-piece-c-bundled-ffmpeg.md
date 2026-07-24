# Piece C: Bundled ffmpeg

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:subagent-driven-development or the /swarm workflow. Steps use checkbox (`- [ ]`) syntax.

**Goal:** ffmpeg is bundled and provisioned like the other runtimes, so a user needs neither Homebrew nor a manual install for local A/V. It flows through the `audiocapture.Provider` seam and the one `ResolveFFmpeg` resolver Part 3 built.

**Architecture:** Part 3 made ffmpeg an external prerequisite with one resolver (`mediadevices.ResolveFFmpeg`) and an actionable mechanic finding. This part provisions a bundled ffmpeg from pinnable static builds (download+pin+ad-hoc-sign, exactly like the embedder/whisper runtimes), installs it to a runtime dir, and makes `ResolveFFmpeg` prefer the bundled binary, fall back to a configured path, then PATH, then the actionable finding. Bundling is additive: the resolver seam and the `audiocapture.Provider` interface are unchanged, so a bundled ffmpeg is just a provisioned source they find. Signing is already solved (`ensureBundledRuntimeSigned` ad-hoc-signs downloaded mac binaries at runtime - no Apple cert).

**Tech Stack:** Go 1.26, `internal/mediadevices` (`ResolveFFmpeg`), `cmd/updatecmd` (the `bundledSidecarRuntime` installer pattern), `.github/workflows/release.yml` (download+pin), pinnable ffmpeg static builds.

**Depends on / spec:** `docs/superpowers/specs/2026-07-24-bundled-av-provisioning-design.md` (Piece C section).

## Global Constraints

- Gate: `just lint && go test -timeout 20m ./...`. Count issues with `--max-same-issues=0`.
- Architext-with-the-change; `architext validate .`; never `doctor --yes` alongside an edit. Index `counts` derive from the detail file's `scope` arrays.
- No `time.Sleep` in tests. No em-dashes in Go comments. No TODO/FIXME/HACK/XXX/STUB (nor prose "stub"). Non-test Go files under 500 lines. Every exported symbol referenced. Truncate with `textutil.TruncateBytes`.
- **Pinned by bytes, from a digest-STABLE source.** Do NOT pin a rolling tag (BtbN's `master-latest` reuses asset names across rebuilds, so its digest drifts). Pin a VERSIONED release (a dated BtbN `autobuild-YYYY-MM-DD` or an `nX.Y` release) whose assets have stable sha256. Every pin is FATAL-if-missing, mirroring `llama_asset_sha256` / `whisper_asset_sha256` in release.yml (~430-580). A stale or absent pin fails the build rather than shipping an unverified binary.
- **The bundled binary is preferred but not mandatory.** ResolveFFmpeg's precedence: configured path (operator override) -> bundled runtime binary -> PATH -> the actionable "install ffmpeg" mechanic finding. A box with a system ffmpeg the operator configured must still use it; bundling does not seize control.
- **Licensing is recorded, not hidden.** GPL static builds carry a source-offer obligation (roboticus is not sold, so GPL is not a blocker, but the obligation is real). Record the license and the source-offer posture in an Architext note/decision and in the release collateral; do not ship a GPL binary with no license record.

---

## File Structure

| File | Responsibility |
|---|---|
| `internal/mediadevices/ffmpeg_resolve.go` (modify) | Add the bundled-runtime lookup to `ResolveFFmpeg`'s precedence |
| `internal/mediadevices/ffmpeg_resolve_test.go` (modify) | Precedence: configured > bundled > PATH > actionable error |
| `internal/mediadevices/ffmpeg_runtime_paths.go` (create) | Where the bundled ffmpeg binary lives (mirrors whisper/embedder path helpers) |
| `.github/workflows/release.yml` (modify) | Download+pin the ffmpeg static builds per platform, package as `roboticus-ffmpeg-<os>-<arch>` |
| `cmd/updatecmd/update_runtime.go` (modify) | Install the ffmpeg runtime via the `bundledSidecarRuntime` pattern |
| `internal/mechanic/capability_ffmpeg.go` (modify) | The finding now says "run roboticus upgrade to fetch the bundled ffmpeg" when the bundled one is absent, before the brew/PATH instruction |
| `docs/architext/data/*` (modify) | Node for the bundled ffmpeg + a decision/note recording the GPL source-offer posture |
| `docs/wiki/Voice-Multimodal-And-Camera.md`, `docs/configuration.md` (modify) | Document that ffmpeg is bundled and the license posture |

---

### Task 1: the bundled-runtime path + resolver precedence

**Files:** create `internal/mediadevices/ffmpeg_runtime_paths.go`; modify `internal/mediadevices/ffmpeg_resolve.go` + its test

**Interfaces:**
- Produces: `func BundledFFmpegPath(runtimeDir string) string`; `ResolveFFmpeg` gains the bundled lookup.

- [ ] **Step 1: read** `ResolveFFmpeg` (Part 3), and the whisper/embedder runtime path helpers (`internal/llm/whisper_sidecar_paths.go`, the embedder equivalent) for the `<InstanceDir>/<runtime>/bin/<exe>` convention. Read how `ResolveFFmpeg` is currently called (Part 3's callers: the voice recorder, whispercpp, camera, audiocapture) so the new precedence does not change their behaviour when they pass a configured path.
- [ ] **Step 2: failing tests** for the new precedence: (a) a configured path that exists wins over a bundled binary; (b) with no configured path, an existing bundled binary is returned before PATH; (c) no configured, no bundled -> PATH; (d) none of the three -> the actionable install error. Run RED.
- [ ] **Step 3: implement** `BundledFFmpegPath(runtimeDir)` and thread the runtime dir into `ResolveFFmpeg` (it currently takes only `configured`; add the runtime dir the way the callers have it, or resolve it from `core.InstanceDir` at the call sites - decide and state which, keeping the signature change minimal and all callers updated). Green.
- [ ] **Step 4: commit** `feat(mediadevices): ResolveFFmpeg prefers the bundled ffmpeg, then configured, then PATH`.

---

### Task 2: release packaging + installer

**Files:** modify `.github/workflows/release.yml`, `cmd/updatecmd/update_runtime.go`

- [ ] **Step 1: pick the pinnable source and pin it.** For linux/amd64, linux/arm64, windows/amd64 use a VERSIONED BtbN release (dated autobuild or nX.Y); for darwin/amd64 and darwin/arm64 use a pinnable static mac ffmpeg (evermeet.cx or OSXExperts static, or - since a macOS CI runner already exists for the Speech helper - a from-source build there IF a pinnable static is genuinely unavailable). State the source and the exact sha256 pins. FATAL-if-missing per the existing pattern.
- [ ] **Step 2: package** each as `roboticus-ffmpeg-<os>-<arch>`, extracting just the `ffmpeg` binary (and `ffprobe` if a caller needs it - check; if not, ffmpeg alone) into the runtime bin dir, mirroring the whisper packaging block (release.yml ~527-620). macOS is INCLUDED here (unlike whisper) because a static mac ffmpeg exists.
- [ ] **Step 3: install** via the `bundledSidecarRuntime` pattern in `update_runtime.go` (`assetPrefix: "roboticus-ffmpeg"`, its own subdir, `serverName: ffmpeg`). Ad-hoc signing covers the mac binary. Verify `go build ./...`, `GOOS=windows go build ./...`, and that `BundledFFmpegPath` matches where the installer places it.
- [ ] **Step 4: commit** with Architext (a new runtime asset + provisioning flow) `feat(release): build and ship bundled ffmpeg`.

---

### Task 3: mechanic finding, licensing record, collateral

**Files:** modify `internal/mechanic/capability_ffmpeg.go`; `docs/architext/data/*`; `docs/wiki/Voice-Multimodal-And-Camera.md`; `docs/configuration.md`

- [ ] **Step 1: failing test** that the ffmpeg capability finding, when neither a configured nor a bundled nor a PATH ffmpeg resolves, tells the operator to `roboticus upgrade` (fetch the bundled runtime) FIRST, then the brew/manual fallback - because bundling is now the turnkey path. Run RED, implement, green.
- [ ] **Step 2: record the license posture.** Add an Architext decision/note: the bundled ffmpeg is a GPL static build; roboticus is not sold, so GPL is not a licensing blocker, but the source-offer obligation is real - record where the corresponding source is offered (the upstream release URL + version pinned). Run `architext validate .`.
- [ ] **Step 3: collateral.** Fold the bundled ffmpeg into `docs/wiki/Voice-Multimodal-And-Camera.md` and `docs/configuration.md` (and regenerate any embedded twins): it is bundled, the operator can override with a configured path, and the license posture. 
- [ ] **Step 4: commit** `feat(mechanic,docs): a missing ffmpeg points at the bundled runtime; the GPL posture is recorded`.

---

### Task 4: full gate

- [ ] `just lint && go test -timeout 20m ./...` exit 0; `GOOS=windows go build ./...`; `architext validate .` clean.
- [ ] Confirm `ResolveFFmpeg` is still the ONE resolver: `grep -rn "func .*[Rr]esolveFFmpeg\|LookPath(\"ffmpeg\")" internal/` shows only `ResolveFFmpeg` (Part 3's invariant preserved).
- [ ] Slop gates green (watch the "stub" prose word). Commit fixes.

---

## Self-Review

Covers the spec's Piece C. Bundling is additive - it plugs into Part 3's single resolver and the `audiocapture.Provider` seam rather than re-coupling (the Part 3 coherence point). The precedence (configured > bundled > PATH > actionable) means an operator's own ffmpeg still wins, so bundling does not seize control. The digest-stable-source constraint prevents the rolling-tag trap. The GPL source-offer obligation is recorded, not hidden (the one real licensing dimension). macOS IS bundled here (a static mac ffmpeg exists), unlike whisper (no mac binary), and the mac binary is ad-hoc-signed by the existing machinery. Type consistency: `BundledFFmpegPath` (Task 1) is where Task 2's installer places the binary and what Task 3's finding points at; the release asset name `roboticus-ffmpeg-<os>-<arch>` is consistent across the packaging (Task 2 step 2) and the installer (Task 2 step 3).
