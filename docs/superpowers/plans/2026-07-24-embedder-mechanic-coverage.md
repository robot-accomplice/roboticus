# Embedder Mechanic Coverage

> **For agentic workers:** REQUIRED SUB-SKILL: superpowers:subagent-driven-development or superpowers:executing-plans. Steps use checkbox (`- [ ]`) syntax.

**Goal:** The mechanic identifies a box whose embedder has silently degraded to the n-gram floor, and offers the fix that already exists. Closes the bundled-sidecar contract's requirement-8 exemption for the embedder.

**Architecture:** Today floor-mode drift is a log line (`daemon_phases.go:387`) and an auto-rebind attempt (`embedder_runtime_rebind.go`), but no mechanic domain sees it, so `roboticus mechanic` reports nothing on a box running recall at lexical-floor strength. This adds an embedder check to the capability domain: it observes the live tier the same way the daemon boot does (`llm.BuildEmbedder -> EmbedTier`), corroborates against durable `embeddings.dimensions`, and proposes the existing `roboticus models provision-embedder` remediation. Detect + offer; no data-touching re-embed (that is a separate heavier action, deliberately out of scope).

**Tech Stack:** Go 1.26, `internal/mechanic` (capability domain pattern), `internal/llm` (`BuildEmbedder`, `EmbedTier`, `EmbedModeFallback`), `internal/db` (`embeddings.dimensions`).

## Global Constraints

- Gate: `just lint && go test -timeout 20m ./...`. Count issues with `--max-same-issues=0`.
- Architext-with-the-change hook; `architext validate .`; never `doctor --yes` alongside an edit. Index `counts` derive from the detail file's `scope` arrays.
- No `time.Sleep` in tests. No em-dashes in Go comments. No TODO/FIXME/HACK/XXX/STUB. Non-test Go files under 500 lines. Every exported symbol referenced. Truncate with `textutil.TruncateBytes`.
- The check PROBES reality (the live tier), it does not read config and assume. This is the mechanic's own standing principle and the bundled-sidecar contract's requirement 6.
- Detect + offer ONLY. Do not re-embed stored rows. Do not restart anything automatically at propose tier; the domain proposes, the operator (or the autonomic tier, if the domain opts in) acts.

---

## File Structure

| File | Responsibility |
|---|---|
| `internal/mechanic/capability_embedder.go` (create) | `checkEmbedderTier`: probe live tier, corroborate durable dims, propose the fix |
| `internal/mechanic/capability_embedder_test.go` (create) | floor -> problem+action; semantic -> clean; disabled/no-embedder -> declines |
| `internal/mechanic/capability_domain.go` (modify) | call `checkEmbedderTier` from `Repair`; add `EmbedderChecked` to `CapabilityAnalysis` |
| `internal/mechanic/coverage_registry.go` (modify) | reclassify the embedder from uncovered to covered by this check |
| `internal/bundledsidecar/contract.go` (modify) | flip requirement-8 for the embedder from Exemption to satisfied |

---

### Task 1: the embedder-tier check

**Files:**
- Create: `internal/mechanic/capability_embedder.go`, `internal/mechanic/capability_embedder_test.go`
- Modify: `internal/mechanic/capability_domain.go`

**Interfaces:**
- Consumes: `llm.BuildEmbedder(ctx, cfg, timeout) (client, llm.EmbedTier)` and `llm.EmbedModeFallback` / `llm.EmbedModeProvider`; the `Action`/`BackendProblem`/`DomainReport` shapes already in the capability domain; `embeddings.dimensions` via the store.
- Produces: `func (d capabilityDomain) checkEmbedderTier(ctx context.Context, report *DomainReport, a *CapabilityAnalysis)`; a new `a.EmbedderChecked bool`.

- [ ] **Step 1: read the pattern.** Read `internal/mechanic/capability_ffmpeg.go` (a self-contained capability check that proposes an install command) and `checkLocalSpeechBackends` for how a check appends a `Proposed` Action. Read `llm.BuildEmbedder` and `EmbedTier` (`internal/llm/embedding.go`) for the exact fields (`Mode`, `Provider`, `Model`, `Detail`). Note whether `BuildEmbedder` does network I/O and give the probe a bounded ctx, matching how `capability_ffmpeg`/`LocalBackendProblems` bound theirs.
- [ ] **Step 2: failing tests.** (a) when the live tier is `EmbedModeFallback`, `checkEmbedderTier` emits a Proposed Action whose Remediation names `roboticus models provision-embedder` and whose summary says recall is running at lexical-floor strength; (b) when the tier is `EmbedModeProvider`, no action and `EmbedderChecked = true`; (c) when embeddings are disabled / no embedder is configured, the check declines (no false problem), matching standard 3. Inject the tier via a seam (a package-level `var buildEmbedder = llm.BuildEmbedder` the test can stub, mirroring how other checks are made testable) rather than standing up a real embedder. Run RED.
- [ ] **Step 3: implement.** Probe the live tier through the seam under a bounded ctx. On `EmbedModeFallback`, corroborate with the durable signal if cheap - the most recent `embeddings.dimensions` (128 = floor) strengthens the finding and lets the summary say how many recent rows are floor-quality - but the LIVE tier is the authority (a box that just rebound to semantic must not be flagged on stale rows). Propose the action. Set `EmbedderChecked`.
- [ ] **Step 4: wire it.** Call `checkEmbedderTier` from `capabilityDomain.Repair`, next to the other checks. Confirm the domain already carries a store/cfg it needs; if the durable-dims read needs the store and the domain lacks it, thread it the way the sibling checks get theirs.
- [ ] **Step 5: green, commit** `feat(mechanic): the embedder's silent drop to the n-gram floor is a finding, with the fix attached`.

---

### Task 2: coverage registry, contract exemption, gate

**Files:**
- Modify: `internal/mechanic/coverage_registry.go`, `internal/bundledsidecar/contract.go`

- [ ] **Step 1: reclassify coverage.** Update the embedder's entry in the mechanic coverage registry from whatever records it as uncovered to covered by `checkEmbedderTier`. If a coverage gate exists (`TestMechanicCoverage_*`), let it drive the exact shape; do not weaken it.
- [ ] **Step 2: flip the contract exemption.** In `internal/bundledsidecar/contract.go`, the embedder's requirement-8 cell is currently an `Exemption`. Change it to the same evidence kind the whisper and chat entries use for requirement 8 (a witness symbol referenced from `internal/mechanic`, pointing at `checkEmbedderTier` / its test). The contract test must now find real mechanic coverage for the embedder. Remove the exemption text that claimed the check was unbuildable, in `contract.go` AND its copies in `docs/architext/data/releases/v1-7-0.json` and `docs/architext/data/decisions.json`. Update the exemption ratchet (it was 2; it is now fewer).
- [ ] **Step 3: failing-first.** Run `go test ./internal/bundledsidecar/ -run TestBundledSidecarContract -v` and confirm requirement 8 now passes for all three sidecars, and that the exemption count assertion reflects the reduced set. Name the mutation: reverting `checkEmbedderTier`'s registration makes requirement 8 go RED for the embedder.
- [ ] **Step 4: full gate.** `just lint && go test -timeout 20m ./...` exit 0. `architext validate .`. Slop gates green.
- [ ] **Step 5: commit** with Architext (the contract and coverage facts changed): `feat(bundledsidecar): the embedder is under mechanic coverage, exemption retired`.

---

## Self-Review

Covers the operator directive: the mechanic identifies floor-mode drift and offers the existing fix. Detect-plus-offer only, re-embed deliberately excluded and stated. The check probes the live tier (contract requirement 6 / mechanic principle), not config. The contract's requirement-8 exemption - whose stated justification review already proved false - is retired by real coverage rather than reworded. Type consistency: `EmbedTier.Mode`/`EmbedModeFallback` are consumed as `internal/llm` defines them; the `buildEmbedder` seam is the one new indirection and it is referenced by non-test code (the real check) and the test. The one judgement the implementer must get right is live-tier-is-authority over durable-dims, so a just-rebound box is not flagged on stale floor rows - called out in Task 1 step 3.
