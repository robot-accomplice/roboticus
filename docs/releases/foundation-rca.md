# Foundation RCA — Answer-Fidelity, Recall & Local-Primary Control Plane

**Date:** 2026-07-08 (post-v1.4.3, driving the GA remediation Phase 1)
**Method:** five read-only investigators + a direct breaker read, every claim grounded in
source (`file:line`) or recorded prod state (`~/.roboticus/state.db`, Rule 17 — replay
recorded state, do not attribute to plausibility).
**Trigger:** a cluster of live Duncan symptoms + GA ABORT findings that looked separate but
smelled like shared roots. Operator directive: *"do a comprehensive analysis up front rather
than redundantly revisit the same cause over and over."*

## Bottom line

**Eight symptoms collapse to four common causes.** The two structures that recur across the
most symptoms are the **memory/scaffold blocks** and the **untyped subgoal derivation** — so a
small number of structural fixes retire many symptoms at once. Two of my earlier in-session
reads were corrected by the RCA (recorded below, Rule 17) — the "120s framework deadline" and
"KV reuse is broken" were both partly test-harness artifacts.

---

## The four common causes

### CC-1 — The control/diagnostic plane speaks cloud (H-A)
The inference control and turn-diagnostics layer assumes providers are fast, fungible, and
multi-candidate. A slow, sole, self-healing **local** provider is misjudged by those assumptions.

- **Circuit breaker is net-harmful on a sole local provider.** `recordFailedAttempt` **already
  exempts** local load/deadline timeouts and framework-built-bad-request errors from tripping
  (`internal/llm/service_attempt.go:194` `breakerSkipLoadTimeout`), so "every timeout trips it" is
  NOT the issue (an earlier read of only `circuit.go` overstated this — Rule 17). The residual gap:
  *other* non-health-signal errors — notably a **caller cancellation** (`context canceled`, which is
  what the earlier 120s cancels were, partly the bash test harness) — still count toward the
  5-failures/60s threshold, and on a `fallbacks=[]` sole-local route **any** trip has no failover to
  offer, so it converts a transient/slow local into a total outage, then re-trips with exponential
  backoff to 300s. `circuit.go:46` (config); `service_attempt.go:187-218` (classify-then-record);
  `RecoverFromHealth()` (`circuit.go:283`) exists but isn't firing fast enough. Systemic fix: a
  sole-route bypass (leverage #4) complementing the existing exemption.
- **Correct, finalized answers stamped `degraded`.** Turn status is derived by OR-ing sub-event
  error status: any event with `Status=="error"` (except `stage_liveness_warning`) degrades the
  whole turn. A turn with `model_attempt_finished|ok` + `response_finalized|ok` +
  `fallback_count=0` was marked degraded solely because a *recoverable* `verifier_retry_scheduled|error`
  event was present. `internal/pipeline/turn_diagnostics_db_helpers.go:332` (`diagnosticEventMarksTurnDegraded`),
  `:271` (`diagnosticsStatusFromEvents`).
- **Phantom `fallbacks=1`.** `fallback_count` is incremented on every failed *attempt*, not when
  an alternate route runs. One candidate + one hiccup → a fabricated "widened to fallback" story.
  `internal/llm/service_attempt.go:260`. Route-advance (F-A5) is **not** the culprit — recorded
  chains are `chain_len:1`.
- **`resource_pressure=medium`** is cosmetic — derived from the failing attempt's error class,
  never read by status derivation. `internal/llm/inference_observer.go:44`.
- **Correction (Rule 17):** the "~120s deadline" is an **external caller cancel**
  (`context canceled`), not a framework budget. The framework's own budgets are correctly 300s
  for local (`internal/llm/client.go:179` `defaultLocalCallTimeout`; `/messages` is exempt from
  the 60s middleware, `internal/api/server.go:78`). In my measurements that caller was partly the
  bash tool's own 2-minute timeout killing the curl. The real degrade defects are the two labeling
  bugs above, not a 120s guillotine.

### CC-2 — Scaffold is untyped text on the generation surface (H-B)
Executive-state / memory blocks are stringly-typed **prose injected as `system`-role context**,
and subgoals are derived from the prompt with **no semantic typing**. The same structure both
absorbs the wrong content and is echoed as output.

- **Echo / monologue leak.** `[Memory Index]`, `[Active Memory]`, `[Working State]`, and the
  TOTOF continuation artifact are injected as `system` prose the model copies verbatim into its
  answer. `internal/agent/context_request.go:121,129`; `internal/agent/memory/context_assembly.go:55`;
  render at `internal/agent/tools/memory_recall.go:405`. Recovered today only by ≥3 fragile
  exact-prefix strip filters + a phrase denylist (`framework_scaffold_output_filter.go:35` only
  triggers on a leading `[Memory Index` prefix; `framework_totof_output_filter.go`;
  `framework_scaffold_subgoal_filter.go`) — any reshaped/repositioned scaffold leaks silently.
- **Untyped subgoal derivation — one root, two masks.** `verificationSubgoals`/`TaskSubgoals`
  split the prompt into "subgoals" with no task-vs-conversational typing:
  - identity Q → subgoal → executive-state pollution → **pronoun scramble**
    (`internal/pipeline/post_turn_executive.go:136`; fixed at the convergence point
    `internal/pipeline/verifier.go:191` with a phrase **denylist** — a spot-fix on the same pipe).
  - factual Q → subgoal → verifier raises a **HARD `unsupported_subgoal`** demanding evidence for
    a world-knowledge answer → schedules a wasted 2nd full-prefill repair that changes nothing →
    **doubles local latency** (`internal/pipeline/verifier_verify.go:356`;
    `post_success_retry_policy_decision.go:161`). This is the known
    "evidence-recovery penalizes correct answers" class wearing a latency mask.
- **Feedback loop.** Subgoal-mining on continuation turns decomposes prompt text that already
  contains scaffold, so a scaffold header becomes a "subgoal" written back into durable memory.

### CC-3 — "active" ≠ recallable (H-C)
Decay-hygiene **deletes** a memory's FTS/vector/index rows on the way down, but reactivation
heals **only** the base-table `memory_state`. Nothing rebuilds the derived rows.

- **Measured in Duncan's `state.db`:** 779 active semantic memories, but only 195 in `memory_fts`
  → **584 (75%) dark to FTS**; **467 (60%) have no embedding**. The v1.4.3 mig-083 reactivation
  heal is cosmetic for recall — it restores state, not the indexes.
  `internal/db/hygiene.go:427` (`repairInactiveMemoryDerivedRows` DELETEs derived rows);
  `internal/db/migrations/083_reactivate_pruned_durable_memory.sql` (state-only UPDATE, no re-INSERT).
- **FTS and embeddings are independently maintained** (SQL triggers vs. async Go backfill) → drift
  (36% of episodic have no embedding). `HybridSearch` scores a missing leg as 0 with no
  reconciliation. `internal/db/hybrid_search.go:44`.
- **`[Gaps]` can't tell "no memory" from "index gutted"** → renders a **false "no memory exists"**
  denial. `internal/agent/memory/context_assembly.go:305`.
- **Scaffold/engine data-source split (ties CC-3 ↔ CC-2):** the `[Memory Index]` scaffold reads
  `memory_index` (780 rows, ~complete) while the recall engine reads FTS+embeddings (195) →
  **"you listed it but can't recall it"** incoherence injected into the same prompt.
- Exact-token FTS (`SanitizeFTSQuery`, `hybrid_search.go:140`) narrows recall further (roadmap
  `kill-exact-match`).

### CC-4 — Non-primary code paths run context-free (H-D)
Background/secondary callers execute with a **stripped context** — no session ID, no turn ID, no
`AgentRole`, no diagnostics recorder — so the router re-decides and the loud guards are absent.

- **Distillation routes to cloud, ignoring the local pin.** `ServiceDistiller.Distill` calls
  `Complete` with no `Model`/`AgentRole` on a session-less heartbeat ctx → the complexity router
  picks a cloud Small model. `inference_costs` shows **47,541 `openrouter/gpt-4o-mini` calls**
  dominating the table. `internal/agent/memory/distiller.go:37`; `internal/daemon/daemon_heartbeats.go:91`;
  selection at `internal/llm/router_select.go:80,110`.
- **Audit gap:** background selections aren't recorded (`recordModelSelectionFromRequest`
  early-returns when `turnID==""`, `internal/llm/service_selection.go:57`), and openrouter cost is
  configured 0 → the spend is invisible.
- **Empty-turn loud guard lives only on the standard path.** `finalizeContent` returns empty
  content verbatim when there are no tool results (`internal/agent/loop_finalize.go:25`); the
  standard pipeline catches it (`pipeline_stages_inference.go:184`) but the delegation path
  (`pipeline_gaps_delegation.go:107`) has no empty-check.
- **F-A3 toolless-stall gated on a liveness-warning coincidence** → both false-positive (correct
  direct answer flagged degraded) and false-negative (real stall stays `ok`).
  `turn_diagnostics_db_helpers.go:289`.
- **Latent:** verifier findings are silently dropped when the diagnostics recorder is nil
  (`pipeline_stages_inference_verifier.go` `dr != nil` guards); non-nil on the main path, a hazard
  for off-pipeline callers.

---

## Fix-once-resolve-many (ranked by leverage)

| # | One fix | Resolves | Causes |
|---|---------|----------|--------|
| 1 | **Restructure memory/scaffold**: structured data off the generation surface, strip by provenance tag, dedupe the triple-rendered blocks, gate injection on retrieval usefulness | monologue/TOTOF leak · ~37% of local prefill · recall "listed-but-can't-fetch" | CC-2 + CC-3 + latency |
| 2 | **Type the subgoal derivation** (positive task-type gate; retire the phrase denylist) | pronoun scramble at the root · spurious verifier repair (~2× latency) · false "verified" closure | CC-2 |
| 3 | **Derive turn status from final outcome** (not OR-ing recoverable sub-events) + fix `fallback_count` to count real hops | correct-answers-degraded · phantom `fallbacks=1` · F-A3 mislabel | CC-1 |
| 4 | **Relax/exempt the breaker for a sole-local provider** (no failover to offer) | breaker over-trip — low-risk early win | CC-1 |
| 5 | **Rebuild derived indexes on reactivation** (symmetric to hygiene's delete) + FTS/embedding in one txn + index-health-gated `[Gaps]` | 75%-dark recall · false denials | CC-3 |
| 6 | **Stabilize the KV prefix** (stable boundary key across a conversation; move taskID/executive-state behind the reusable prefix) | warm≈cold prefill | latency |
| 7 | **Pin background/maintenance callers to the local primary** + record session-less selections | cloud distillation · Rule-14 audit gaps | CC-4 |

**Sequencing vs. the operator's P0-D → P1 → P2 order:** #1–#3 are P0-D answer-fidelity; #5 is
P1 recall; #4/#6/#7 are the operational/latency layer. #4 (breaker) is the safest early win and
directly answers the operator's "breaker is too sensitive for a local model."

## Corrections this RCA made to earlier in-session claims (Rule 17)
- The "120s framework deadline" was an **external caller / bash-tool-timeout cancel**, not a
  framework budget. Framework local budgets are correctly 300s.
- "KV reuse is broken" was overstated — intra-turn reuse works (~92%); cross-turn reuse measured
  0.03% partly because each test `/api` call minted a **fresh session** (worst case). In a real
  continuous conversation the byte-0 key is stable; reuse is still capped by a per-turn `Task:<hash>`
  at char 256, which fix #6 addresses.

## Investigator sources
Recorded-state RCA by five read-only agents (control-plane, scaffold, recall, latency, silent
failures) + direct read of `internal/llm/circuit.go`. All findings are `file:line`- or
DB-grounded; no fixes were applied in the RCA pass.
