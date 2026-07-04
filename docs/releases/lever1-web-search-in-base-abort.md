# ABORT Review — Adopt Lever 1: pin `web_search` into the default tool base (base 3 → 4)

**Reversibility:** Fully reversible — a config-default one-liner (`always_include` in `defaultToolSearchConfig`); revert = one commit.
**Blast radius:** Every user's every turn — a ~1.5–2K-token tool schema added to all prompts (web and non-web alike); interacts with the request_tools pull design, the prefix-cache footprint, and the planned tool-bloat mechanic.
**Date:** 2026-07-01 · **Branch:** c/v1.3.9 · **Decision owner:** Jon (via /abort request)

---

## Decision under review

Adopt "Lever 1" (Neufreund's suggestion, since **retracted by its author on data**): add `web_search` — the single most-called tool (10 calls in the sample) — to the default tool base (`always_include`), widening the shipped lean 3-tool base `{request_tools, recall_memory, get_tool_list}` to 4, pre-loaded on every turn. Rationale offered: make weather/search turns 1-step (~8s) instead of a 2-step request_tools hydration (~26s).

## A — Premortem (assume failure)

*We added `web_search` to the default base to make weather turns faster. It shipped, and it was a net loss: it saved zero latency (the "second inference" was never a hydration round-trip — it was the normal tool-call→observe→answer cycle), it enlarged every prompt including the majority of turns that never touch the web, and it re-opened the tool-bloat we had just closed. The one sentence that would have stopped it: "Neufreund measured it and it was slower — the round-trip we're trying to remove doesn't exist."*

## B — Red Team Findings (five independent lenses, verbatim verdicts)

1. **Resource Auditor — NO-GO.** *"Pinning `web_search` saves zero inferences (hydration is inline in `act()`, not a round-trip — `buildRequestToolsHook` mutates the selected set in place) while adding a full schema to the KV-cached stable prefix on every turn — pure cost, no benefit; author retracted."* Verified Neufreund's mechanism claim against `loop_dispatch.go`/`loop_act.go`: both paths are 1 call / 2 inferences.

2. **Worst-Case User — NO-GO.** *"The sole amortization argument ('cached after turn 1') is falsified by recorded state — the prefix cache is measured inert (cache_n 8-9) and its fix is unlanded and explicitly broken on the /api path (cache_n=0 pending BoundaryKey persistence), so Lever 1 imposes an unconditional per-turn prompt-eval tax on the pp-bound worst-case user for zero benefit on the majority of their turns, re-inflating the exact tool-schema anchor #36 just removed."*

3. **Future Maintainer — NO-GO.** *"The cost justification ('cached after turn 1, so the extra schema is free') is undocumented AND contradicted by the code's own KV-cache-fragility handling — false for the search tool's modal first-turn case — so the pin buys a real, recurring prefill cost and a self-defeating precedent."* Adds: frequency-based admission invites bash/cron/read_file next; pinning rots the just-shipped pull-shaping; the tool-bloat mechanic would flag the framework's own default.

4. **Design Integrity — NO-GO.** *"Lever 1 pins a domain content tool into an uncapped, un-evictable, prefix-cached base to patch a discover-then-pull outcome the swarm already proved works (7/7, 0 give-ups, weather-turn recovered) — it is precisely the shaping-failure guard the system's own invariant forbids, with no recorded failure to justify it."* Verified `AlwaysInclude` bypasses TopK **and** TokenBudget in `SearchAndPrune`.

5. **Attacker / Abuse — GO-WITH-CONDITIONS.** *"Lever 1 does not open a new injection/SSRF boundary — hydration has no security gate, the search destination is operator-pinned, and web_search only exists if the operator opted in — but it makes an SSRF-uncontrolled tool (`web_search`, unlike `http_fetch`, has no `isBlockedFetchIP`/pinned-IP egress check) present on every turn, so adopting it must be conditioned on bringing `web_search`'s egress hardening to parity."* (The SSRF gap is captured separately as task #41; it is independent of the lever-1 decision.)

## O + R — Failure Review Board

### Ranked failure modes

| # | Failure mode | Trigger / mechanism | Sev | Lik | Detect | Risk | Cluster | Verdict |
|---|---|---|---|---|---|---|---|---|
| 1 | Zero benefit — the lever optimizes a non-existent round-trip | Hydration is an in-`act()` map mutation, not an inference; both paths are 1 call / 2 inferences | 3 | 5 | 1 (measured) | High | Illusory benefit | BLOCK |
| 2 | Unconditional per-turn prompt-eval tax; amortization falsified | +1 schema pinned on 100% of turns; prefix cache currently inert (cache_n 8-9) until key-persistence lands | 4 | 5 | 2 | High | Real unconditional cost | BLOCK |
| 3 | Uncapped, un-evictable schema | `AlwaysInclude` bypasses TopK + TokenBudget in `SearchAndPrune` — the budgeter can never reclaim it | 3 | 5 | 2 | High | Real unconditional cost | BLOCK |
| 4 | Re-inflates the #36 anchor + frequency-precedent + bloat-detector defeat | A popularity-based pin invites bash/cron/read_file; the bloat mechanic must carve out its own default | 3 | 4 | 3 | Med | Architectural regression | BLOCK |
| 5 | Rots the proven pull-shaping | Removes the model's most common discover-then-pull trigger; shaping regresses on OTHER capabilities | 3 | 3 | 4 | Med | Architectural regression | MONITOR |
| 6 | Violates shaping-over-guards + Jon's 3-tool directive | Pins a guard to patch a shaping outcome proven to already work | 3 | 5 | 2 | High | Invariant violation | BLOCK |
| 7 | Raises exposure of the web_search SSRF-parity gap | Always-present vs on-demand; destination is operator-pinned so redirect vector is closed | 2 | 2 | 3 | Low | Pre-existing (separate) | MONITOR (#41) |

### Root-cause clusters

- **Illusory benefit** (FM1): the "hydration round-trip" lever 1 targets does not exist — hydration folds inline into the tool-call act. The lever optimizes nothing. *Leverage point: measure before optimizing.*
- **Real unconditional cost** (FM2, FM3): +1 uncapped, un-evictable schema on every turn, and the "cached after turn 1" defense is false today (cache inert) and false in the modal case (first turn IS the web turn).
- **Architectural regression** (FM4, FM5, FM6): re-inflates the tool-bloat #36 just removed, sets a frequency-based precedent, rots the pull-shaping, defeats the planned bloat-detector, and violates the shaping-over-guards invariant plus Jon's explicit 3-tool directive.

### The one fix

**Do not pin `web_search`.** If faster web-search is genuinely wanted, deliver it via `tool_search.top_k` (a query-ranked *opportunistic head* that surfaces web_search only on search-shaped turns) — relevance-gated, budget-evictable, TOML-tunable — **not** `always_include`. Three of five lenses converged on exactly this. It preserves the principled base, keeps the pull-shaping exercised, gives the bloat-detector nothing to carve out, and — critically — must still be justified by a *measured* benefit, which currently does not exist.

### Acceptable risks (monitor, not block)

- **web_search SSRF-parity gap (FM7 / #41):** real but pre-existing, largely mitigated by the operator-pinned destination, and independent of lever 1. Tracked separately; does not gate this decision.

### Dealbreaker

**YES.** Lever 1 delivers zero measured benefit (the round-trip it targets is inline, not an inference) while imposing an unconditional per-turn cost and an architectural regression against work shipped this same session.

## T — Go/No-Go Poll

- **Confidence: 9/10** (NO-GO). Five independent lenses; mechanism verified from source; the A/B author retracted; the amortization defense falsified by recorded state.
- **Blocking issue:** the lever optimizes a hydration round-trip that does not exist, so it is pure cost for zero benefit.
- **What would move the score:** a measurement showing a real, robust latency win from base-pinning (not present; the only A/B showed it *slower*), delivered via a relevance-gated `top_k` head rather than an unconditional base pin.
- **Station verdicts:** Resource Auditor NO-GO · Worst-Case User NO-GO · Future Maintainer NO-GO · Design Integrity NO-GO · Attacker GO-WITH-CONDITIONS (conditioned on the separate SSRF gap #41).

### FINAL VERDICT: **NO-GO** — do not adopt Lever 1. Keep the strict lean 3-tool base.

**Convertibility conditions** (turn NO-GO → GO): all of —
1. A measured, robust latency benefit from surfacing web_search on search turns (the current A/B shows the pin is *slower*, so this does not yet exist);
2. delivered via `tool_search.top_k` / query-ranked opportunistic head (**relevance-gated, evictable**), never `always_include` (unconditional, uncapped);
3. as a TOML default, not a compiled floor, so RAM-tight users can drop back to base=3;
4. only after the prefix-cache fix (b9da29f2 + BoundaryKey persistence) is verified GREEN, since the entire cost defense rests on caching that is currently inert.

**Project-lead summary:** Keep the lean 3-tool base — Neufreund's own A/B and four adversarial lenses agree the web_search pin saves nothing (hydration is inline, not a round-trip) while taxing every turn and re-opening the tool-bloat we just closed; if search latency ever needs work, do it with a relevance-gated `top_k` head, not a base pin.
