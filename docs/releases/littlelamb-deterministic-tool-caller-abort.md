# ABORT Review — LittleLamb as the default-on deterministic tool-caller

**Reversibility / blast radius:** REVERTIBLE — branch `feature/littlelamb-context-aware` @ `92339c38`, not merged; config-gated by an explicit-`false` opt-out (`*bool`, nil = on); revertible by branch-drop, a config flip, or a revert. **Blast radius:** once shipped, every instance with the bundled chat host enabled gains a new tool-calling path on **every no-native-tool-call turn** (answer fidelity + latency). Prod (Duncan) currently has explicit `enable_constrained_caller = false`, so it is unaffected until its config is flipped. Not one-way: no data migration, no funds, no public artifact.

**Decision under review:** Flip LittleLamb from a disabled opt-in backstop to the DEFAULT-ON deterministic tool-caller — a grammar-constrained router on the bundled chat sidecar's `/completion` endpoint that, when native tool-calling emits no tool call, forces a single on-surface tool call or keeps the model's direct answer. Steps: (1) conversation-aware router; (2) `EnableConstrainedCaller` `bool`→`*bool` default-on.

**Mechanical gate:** unit tests + `go vet` green across `core/daemon/localruntimeview/agent/littlelamb` (does not replace the soak, which is the point of this gate — do NOT soak until the conditions below clear).

---

## A — Assume Failure (Premortem)

We shipped LittleLamb default-on, and it failed because the grammar router over-fired on a context-answerable turn the model had already answered correctly — it set `resp.Content = ""` and forced a `recall_memory` call, the tool re-inference fabricated, and the wrong answer shipped. Exactly the v1.3.9 hallucination, now fleet-wide instead of opt-in, because the adequacy signal is only as good as the bounded window we feed it — and we bounded it (6 messages / 600 chars, head-truncated) *and* left the discard irreversible. **The sentence that would have stopped it in review: "a correct drafted answer must never be destroyed on a single weak-model classification."**

## B — Red Team Findings (five independent stations, verbatim verdicts)

1. **Adversarial Attacker — NO-GO.** LittleLamb-forced calls carry ID `"littlelamb_forced_tool_call"`, which fails `RecoveredFromText()`'s `"text_"`-prefix check, so the text-recovered exfiltration guard (`blockRecoveredExfilComposition`, `loop_dispatch_exfil.go:57`) is silently bypassed for every forced call — and default-on makes that the steady-state exfil hole. Cleared: dangerous-tool steering (full policy/approval runs on forced args), off-surface names (enum + `toolNameInSet`), amplification (bounded).
2. **Worst-Case Customer — GO-WITH-CONDITIONS.** `Route` POSTs straight to `/completion` with no readiness check; during the sidecar model-load window every no-call turn stalls up to the 60s `requestTimeout` before failing open, though `IsSidecarLoading` exists. Cleared: `*bool` migration is safe (old explicit true/false preserved; only absent flips on, as intended).
3. **Resource Auditor — GO-WITH-CONDITIONS.** Fires on every no-native-call turn that had tools on-surface (the DIRECT_ANSWER common case), gated only on `host.Enable` — not on tool-required or primary quality — so it pays an extra local `/completion` on turns a capable model already answered; fire-rate ≫ outcome-change-rate; waste ratio rises with primary quality.
4. **Future Maintainer — NO-GO.** On `DecisionToolCall` the event records only `tool_name`, not the router input (conversation+draft) or raw decision; the fail-open error path logs but emits no event. A promoted-to-primary over-fire cannot be RCA'd from recorded state — a Rule-14 breach on the exact failure class we fear.
5. **Answer-Fidelity Integrity (veto weight) — GO-WITH-CONDITIONS.** Declined NO-GO because the Step-1 mitigations are real and correctly wired (draft passed un-truncated as the primary adequacy signal; conversation now feeds the router). But the *consequence* is unchanged: `resp.Content = ""` irreversibly discards a correct draft on a single sidecar pick, now fleet-wide. Also caught a bug: `recentConversation` head-truncates (`content[:600]`), dropping the most-recent referent tail.

## O + R — Failure Review Board

### Ranked failure modes

| # | Failure mode | Trigger / mechanism | Sev | Lik | Detect | Risk | Cluster | |
|---|---|---|---|---|---|---|---|---|
| 1 | Exfil guard bypassed on forced calls | ID lacks `text_` prefix → `RecoveredFromText()`=false | 5 | 2 | 5 | **50** | provenance | BLOCK |
| 2 | Correct answer discarded on wrong pick | `resp.Content=""` on `DecisionToolCall`, no adequacy re-gate, fleet-wide | 5 | 3 | 4 | **60** | fidelity | BLOCK |
| 3 | Misfire + fail-open un-RCA-able | events record only `tool_name`; no fail-open event | 4 | 5 | 5 | **100** | instrumentation | BLOCK |
| 4 | 60s stall on sidecar-load window | no readiness gate before `/completion` | 3 | 4 | 3 | **36** | readiness | BLOCK |
| 5 | Head-truncation drops referent tail | `content[:600]` keeps head; referent is usually recent | 4 | 3 | 4 | **48** | fidelity | BLOCK |
| 6 | Fires on every no-call turn (cost) | gate is `host.Enable` only; no tool-required/primary check | 2 | 5 | 2 | **20** | trigger | CONDITION |
| 7 | Floor-guard bypass: refusal→silent-wrong | forced call suppresses `WeakModelFloorGuard` | 3 | 3 | 4 | **36** | fidelity | MONITOR |
| 8 | Schema nudges toward tool over DIRECT_ANSWER | DIRECT_ANSWER trailing in enum + mandatory args | 2 | 2 | 3 | **12** | fidelity | MONITOR |

*(Detect scored high = harder to detect = worse.)*

### Root-cause clusters
- **C1 — Provenance/trust gap (#1):** the forced call doesn't inherit the lower-trust provenance of the text-recovered path it belongs to. Leverage: stamp provenance.
- **C2 — Over-fire is irreversible AND over-broad AND fleet-wide (#2,#5,#6,#7,#8):** the router destroys a correct draft on one weak-model pick, on far more turns than need it. This is the highest-risk cluster and the v1.3.9 invariant. Leverage: **make the discard non-destructive + narrow/tail-fix the trigger.**
- **C3 — Misfire invisibility (#3):** the promoted-to-primary path can't be RCA'd. Leverage: record router input + decision + fail-open event.
- **C4 — No readiness gate (#4):** load-window stall. Leverage: fast health-check / short per-call timeout.

### The one fix (neutralizes the highest-risk cluster, C2)
**Make the forced tool call non-destructive: preserve `resp.Content` (the draft) instead of `resp.Content = ""`, so a correct answer is never irreversibly discarded on a single weak-model classification — augment, don't replace** (the same lesson as the v1.4.1 evidence-recovery fix). With the draft preserved, an over-fire degrades to "we also ran a tool" rather than "we destroyed the right answer," and the v1.3.9 invariant holds regardless of the sidecar's pick accuracy.

### Acceptable risks (MONITOR, non-blocking — justified)
- **#7 floor-guard bypass** and **#8 schema bias** largely follow from fixing #2 and are measurable in soak (`littlelamb_routed_direct_answer` vs `_tool_call_forced`); monitor the DIRECT_ANSWER rate rather than block.
- **Fail-open "benefit only when sidecar healthy"** (Station 3a) is design-defensible (never block a turn); document the conditional-determinism claim honestly rather than overstate it.

### Dealbreaker
**NO.** Every condition is code-addressable; the change is convertible, not fundamentally unsound. It is blocked until the conditions are met, not forever.

## T — Go / No-Go Poll

- **Confidence to ship AS-IS: 2/10.** Two NO-GO stations (security + instrumentation) plus an unmitigated fleet-wide fidelity-discard consequence.
- **Blocking issue (one line):** a correct answer can be irreversibly destroyed on a single weak-model pick, on the exfil-guard-bypassed, un-RCA-able, default-on path.
- **What would move the score:** the six convertibility conditions below; each is small and code-local.
- **Station verdicts:** Attacker **NO-GO** · Worst-Case Customer GO-WITH-CONDITIONS · Resource Auditor GO-WITH-CONDITIONS · Future Maintainer **NO-GO** · Fidelity (veto) GO-WITH-CONDITIONS.

### FINAL VERDICT: **NO-GO** (convertible)

**Convertibility conditions — clear these, then soak:**
1. **[SECURITY]** Stamp the forced call with `text_` provenance (or gate `blockRecoveredExfilComposition` on a provenance flag, not the ID string) so it inherits the lower-trust dispatch. *(Station 1)*
2. **[FIDELITY — the one fix]** Do not irreversibly discard the draft on `DecisionToolCall`; preserve `resp.Content` (augment-not-replace). *(Station 5 FM-1)*
3. **[FIDELITY BUG]** Fix `recentConversation` truncation: (a) truncate from the TAIL, not the head (keep the most-recent chars) *(Station 5 FM-2)*; (b) make it UTF-8-safe — `content[:600]` byte-slices through multibyte characters and corrupts the router prompt *(swarm review, CONFIRMED)*; (c) reconsider the 6-message window dropping the turn that grounds a later "repeat back" *(swarm review + Station 5, CONFIRMED)*.
   Add a truncation-triggering test — the current test uses 4 messages (< the 6-window) so it never exercises the drop/truncate path *(swarm review, CONFIRMED)*.
4. **[INSTRUMENTATION]** Record the router input (conversation + draft) and raw decision on both route events, and emit a `littlelamb_route_failed` event on the fail-open branch. *(Station 4)*
5. **[READINESS]** Gate `Route` on `IsSidecarLoading` / a fast health-check or a short (~2–3s) per-call timeout so a loading/down sidecar fails open in ms, not 60s; add a test. *(Station 2)*
6. **[TRIGGER]** Narrow the fire condition toward tool-required / weak-local-primary turns rather than every no-call turn (reduces cost + fidelity blast radius). *(Station 3)*

**Soak gate (after conditions):** the soak MUST exercise the v1.3.9 class on default-on — "repeat back values already in context" with the referent (a) in-window, (b) >6 messages back, (c) past the truncation cap — RED-before / GREEN-after from recorded turn state, and report the DIRECT_ANSWER selection rate.

**Project-lead summary:** The architecture is right and the change is convertible, but as frozen it re-opens the v1.3.9 correct-answer-discard fleet-wide on a security-guard-bypassed, un-RCA-able path — NO-GO until the draft is preserved, the provenance/exfil gap is closed, the misfire is instrumented, the load-window stall is gated, and the trigger is narrowed; then soak against the exact regression it risks.

---

## Addendum — Swarm code review (independent, corroborating)

A parallel adversarial diff review (4 lenses, findings adversarially verified) ran alongside the ABORT board and CONFIRMED, independently:
- **Truncation-window over-fire (HIGH):** the 6-message window drops the earlier turn that grounds a later "repeat back," so the router misjudges a correct draft as unfounded and over-fires — the v1.3.9 pattern in subtler form. Corroborates Station 5 FM-2 (condition 3c).
- **UTF-8 multibyte truncation (HIGH, NEW):** `content[:maxPerMessage]` byte-slices through multibyte runes (e.g. a 3-byte CJK char at the 600 boundary), producing invalid UTF-8 that corrupts the router prompt and degrades adequacy judgement. New concrete bug → condition 3b.
- **Test gap (MEDIUM):** `TestRecentConversation_IncludesHistoryNotJustLastUser` uses 4 messages (< the 6-window), so it never exercises drop/truncate — the regression vectors are unverified. → condition 3 test requirement.

The swarm review does not change the verdict; it strengthens cluster C2 and adds the UTF-8 fix. No swarm finding contradicts a station.

---

## Closure — conditions met, re-run ABORT

Conditions cleared on branch `feature/littlelamb-context-aware` (commit `9f2ebaf3` + fold-in), then the five stations were RE-RUN against the fixed HEAD (diffing `git show 9f2ebaf3`).

**How each condition was addressed:**
1. **[SECURITY]** Forced-call ID now carries the `text_` provenance prefix → `RecoveredFromText()` true → `blockRecoveredExfilComposition` runs on forced calls. Test asserts `RecoveredFromText()`.
2. **[FIDELITY / the one fix]** Removed `resp.Content = ""` on the forced-call branch; `loop_think` preserves a real drafted answer (blanks only genuine filler). Test proven RED/GREEN.
3. **[FIDELITY BUG]** `recentConversation` truncates from the TAIL on a rune boundary (UTF-8-safe, `llTailSnippet`); magic numbers hoisted to `llConvoMaxMessages=8` / `llConvoMaxPerMessage=800`. Tests: tail-kept + valid UTF-8 on a multibyte boundary.
4. **[INSTRUMENTATION]** Both route events record `router_conversation` + `router_draft` + decision; the fail-open branch emits `littlelamb_route_failed`. Tests assert the event details and the fail-open event.
5. **[READINESS]** Skip the router when `BundledChatSidecarLoading()` (2s-capped 503 probe), so a load-window turn fails open in ~2s not 60s. Test pins the 503-body match + healthy/down cases.
6. **[TRIGGER]** Re-verified as a design constraint, not a defect: a hard pre-router "tool-required" gate is impossible (the router inference IS the classifier; a content-based skip reintroduces v1.3.9). Disposed as monitor-in-soak, since #2 makes an over-fire harmless and #5 removes the stall.
Plus fold-in: a `recordingObserver` event-details test, the readiness-probe test, and retiring the misleading "backstop" naming.

**Re-run station verdicts (fixed HEAD):**
| Station | Original | Re-verify |
|---|---|---|
| 1 Adversarial Attacker | NO-GO | **GO** — exfil bypass provably closed; ID inert to dedup/replay/correlation |
| 2 Worst-Case Customer | GO-WITH-COND | GO-WITH-COND — 60s stall closed; slow-but-healthy tail unchanged (pre-existing) |
| 3 Resource Auditor | GO-WITH-COND | GO-WITH-COND — impossibility argument sound; residual is latency-only, measurable |
| 4 Future Maintainer | NO-GO | GO-WITH-COND — RCA path closed end-to-end; naming retired |
| 5 Fidelity (veto) | GO-WITH-COND | **GO** — irreversible-discard closed, proven RED/GREEN; veto discharged |

### REVISED VERDICT: **GO-WITH-CONDITIONS** → cleared to soak

Both NO-GO stations cleared; the fidelity veto discharged. No unmitigated dealbreaker remains. Remaining conditions are soak-run obligations, not code blockers:
- **Soak must publish BOTH the `littlelamb_routed_direct_answer` : `littlelamb_tool_call_forced` ratio AND the added per-turn latency** under a single-slot local-primary host (Station 3). A high forced-ratio with heavy slot contention reopens trigger-scope and gates a draft-adequacy fast-path heuristic.
- Soak must exercise the v1.3.9 class on default-on (referent in-window / >8 msgs back / past the truncation cap) — RED-before / GREEN-after from recorded turn state.
- **Merge caveat (Station 5):** the invariant holds only once `9f2ebaf3` merges to develop (develop still carries the old blanking code) — verify the merge lands before release.

**Project-lead summary:** front-loading the premortem before the soak did its job — it turned a fleet-wide hallucination risk into six code-local fixes; the re-run confirms both NO-GO blockers and the fidelity veto are discharged; the change is cleared to soak, with the soak scoped to measure the one residual (trigger latency) the board could not close in code.

