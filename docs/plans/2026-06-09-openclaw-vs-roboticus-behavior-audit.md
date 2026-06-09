# openclaw vs roboticus — agent behavior architecture audit

**Question (operator):** Why does openclaw "just behave" while roboticus consistently
produces weird behavior? Break down both approaches to model role-informing and
behavior correction, decide which is weaker, and — if ours is — plan a refactor
that keeps only the elements that are clearly superior in a demonstrable way.

**Method.** Read openclaw source (`github.com/openclaw/openclaw`, cloned), esp.
`docs/agent-runtime-architecture.md`, `packages/agent-core/src/harness/*`,
`src/agents/embedded-agent-runner/*`, `src/agents/agent-hooks/*`. Read roboticus
`internal/pipeline/*` and `internal/agent/*` (deeply, over this session's debugging).
Claims below cite file evidence. Counts are directional (grep over source).

---

## TL;DR determination

**Roboticus's approach is the weaker one for behavioral consistency — and our own
reproduced failures are the proof.** The difference is not "they're minimal, we're
heavy" (openclaw has comparable guard/retry/cache *file* counts). The difference is
**architecture**:

- **openclaw is a model-in-control LOOP.** Correction happens by shaping the
  *context the model sees* (compaction, pruning, advisory instructions). The model's
  *output is never replaced* by deterministic logic.
- **roboticus is a PIPELINE that wraps the model.** Multiple stages can **short-circuit
  before** the model is called (shortcuts, semantic response cache) and **override
  after** (guards, verifiers, retries, reflection). Deterministic logic competes with
  the model for control of the turn.

Every "weird behavior" we reproduced maps to a roboticus interception layer that
openclaw structurally does not have. Recommendation: **adopt openclaw's
model-in-control + context-hygiene model**, and keep only the few roboticus gates
that are demonstrably safety-critical (and even those, made advisory where possible).

---

## Axis 1 — Role-informing

| | openclaw | roboticus |
|---|---|---|
| Base system prompt | **Minimal**, clean (`agent-harness.ts:392` "You are a helpful assistant.") | Heavy FIRMWARE/persona, dynamically assembled |
| Project/role context | **Resource-layered**: `AGENTS.md`, `skills/*.md`, `prompts/*.md` discovered + composed (Claude-Code pattern) | Injected memory index, persona, behavioral contract, many pipeline-built sections |
| Assembly | `packages/agent-core/src/harness/system-prompt.ts` — one place, declarative | Spread across pipeline stages that pre-classify and rewrite the turn before the model sees it |

**Strength (openclaw):** the model receives a short, legible role + the *full
conversation* + resource context, and is trusted to act. Fewer moving parts → fewer
places to drop or distort context. **Strength (roboticus):** richer built-in
identity/contract. **Weakness (roboticus):** the role is entangled with
pre-processing that mutates the input (e.g. `contextualizeShortFollowup`,
pending-action rewriting in `pipeline_run_stages.go:188`), so the model can receive a
*rewritten* turn rather than what the user actually said.

## Axis 2 — Behavior correction (the crux)

The decisive property is **advisory vs overriding**.

**openclaw — advisory / context-hygiene only.** Its `agent-hooks/` are entirely about
keeping the *context window healthy*: `compaction-instructions.ts`,
`compaction-safeguard-quality.ts` (`auditSummaryQuality`), `context-pruning.ts`,
`wrapUntrustedInstructionBlock` (prompt-injection). These shape **input context**;
they never replace the model's **output**. Its "cache" (`openai-responses-replay.ts`)
is **transport-stream replay** for resumption, **not** a content-keyed response cache.

**roboticus — overriding interception.** Concrete layers that can take control from
the model:
- **Pre-model short-circuits** (answer without the model): `shortcut_handler.go`
  (174 refs), and the **semantic response cache** `pipeline_cache.go`
  (`CheckCacheForSession`) keyed on a normalized fingerprint of the input.
- **Input rewriting:** `contextualizeShortFollowup` + `PendingActionTopicDiverges`
  mutate the user's turn before the model.
- **Output overriding:** ~2600 `Guard` touchpoints, 82 verifier refs, retry loops,
  reflection (21) that can reject / replace / re-ask the model's answer.

**Demonstrable harms (reproduced this session):**
1. **Turn collapse** ("Yes, please do" → "What's on your mind?"). The semantic cache
   stored/serves a context-free greeting for a short input
   (`semantic_cache` row `What's on your mind?` stamped at the collapse time); a
   content-keyed cache **cannot** be correct for context-dependent affirmations.
   openclaw has no such cache → this failure mode cannot occur there.
2. **Cron confabulation.** A config-only tool surface + guard framing produced
   "scheduled, therefore working." Not the model's fault — the surrounding machinery's.
3. **Guard over-firing** on benign/refusal/explanation turns (prior session evidence:
   behavioral-correction guards fail-closing normal turns).

**Strength (roboticus):** a few gates are genuinely valuable — financial-action
verification (don't claim a payout that didn't execute), L1 prompt-injection decoding.
**Weakness (roboticus):** the *default posture is to gate*, so the machinery harms
normal turns more than it saves them. **Strength (openclaw):** default posture is to
trust the model and only manage context → consistent behavior.

## Axis 3 — Loop shape

- **openclaw:** `embedded-agent-runner` is an **attempt loop** — model → tools →
  (compaction if needed) → model, with provider fallback chains. One conceptual
  controller: the model. Hooks sit *beside* it (context), not *in front of/behind* it.
- **roboticus:** ordered pipeline; **≥2 short-circuit points fire before the model is
  even called** (shortcut, then cache in `pipeline_run_stages.go`), then guards/
  verifiers/retries after. The model is one stage among many.

---

## Determination

**Weaker approach: roboticus**, specifically for behavioral consistency/UX. The
pipeline's *overriding* interception (pre-model short-circuits + output guarding) is
the direct cause of the reproduced failures, and openclaw is stable precisely because
it lacks those layers. This is demonstrable (each failure → a specific layer) and
partially quantifiable (turn-collapse traced to a `semantic_cache` row; guard
over-fire rate observable in soak logs).

## Refactor plan — keep only the clearly-superior elements

Sequenced, each tied to a demonstrable harm removed and a way to quantify the win.
**Nothing here nerfs agency/autonomy or tools** — it removes *output-overriding*
machinery, not capability.

1. **Kill the semantic response cache for conversational turns.** Bypass
   `pipeline_cache.go` for short/affirmation/contextual inputs (and ideally any
   multi-turn conversational turn); keep it only for verifiable, context-free,
   idempotent prompts if at all. *Removes:* turn-collapse + greeting replay.
   *Quantify:* zero cache-served responses to short affirmations; turn-collapse rate → 0.
2. **Remove pre-model short-circuits that bypass context assembly.** Shortcuts and
   cache must not answer a turn that has a live pending action / conversational
   context. Default = let the model see the full turn. *Removes:* dropped pending
   actions. *Quantify:* % of turns answered without a model call, by category.
3. **Convert output-overriding guards to advisory.** Audit the ~2600 guard touchpoints;
   for each, classify: (a) **safety-critical** (financial-action claim, prompt
   injection, irreversible tool) → keep as a hard gate; (b) **behavioral/style** →
   convert to a *prompt-level instruction the model can act on* (openclaw's model:
   tell the model, don't replace it), or delete. *Removes:* over-firing on benign
   turns. *Quantify:* guard false-fire rate on a benign-turn soak before/after.
4. **Adopt context-hygiene as the correction primitive.** Replace "rewrite the input /
   reject the output" with openclaw-style **compaction + pruning + a clean role +
   AGENTS.md-style resource context**. The model gets the real turn + good context and
   is trusted. *Quantify:* behavior-soak grade with the interception layers off.
5. **Keep (don't refactor):** the financial-action verification gate and the L1
   injection decoder — both are safety-critical and compatible with an advisory model
   (they gate *irreversible/unsafe actions*, not *normal conversation*).

**Validation method (so the determination is earned, not assumed):** run the existing
behavior-soak + the adversarial harness with the pipeline interception layers
progressively disabled, and measure: turn-collapse rate, guard false-fire rate,
confabulation rate, and overall scorecard. Keep a layer only if disabling it
demonstrably *worsens* a metric. That is the "demonstrable, quantifiable" bar.

---

## Code verification (per "do not trust documentation, verify through code")

The determination was re-checked against openclaw **source**, not docs. Findings,
with corrections to the first-pass framing:

- **CORRECTION — openclaw is NOT minimal.** Its `src/agents/embedded-agent-runner/run/`
  loop is large (failover, tool-call repair/normalization, stop-reason recovery,
  retries, preemptive compaction, idle-timeout breakers). "They're light, we're heavy"
  is false and was withdrawn.
- **CONFIRMED — the machinery is reliability + context, never behavioral content
  override.** Verified by reading every decision/short-circuit path:
  - `attempt.run-decisions.ts` → session write-locks, auth, an **unknown-tool loop
    guard** (loop control, not content).
  - `midturn-precheck.ts` / `run/types.ts:101` → **context-overflow → compaction**.
  - `run.ts:3451` short-circuit → **replay side-effect safety**.
  - `src/auto-reply/*` → **explicit slash-command** detection (not normal-turn gating).
  - `packages/agent-core/src/agent.ts:122` → "Hook that may short-circuit or alter a
    **tool call** before execution" — a PreToolUse-style *tool* policy hook, not an
    answer override; `extensions/runner.ts:1106` → explicit **extension** handling.
  - `run/payloads.ts:399` `fallbackAnswerText = extractAssistantVisibleText(...)` →
    the **model's own visible text**, not a canned reply.
- **CONFIRMED — no content-keyed response cache.** Every "cache" in openclaw is
  **provider prompt-prefix caching** (`google-prompt-cache.ts`,
  `prompt-cache-retention.ts`, `stripSystemPromptCacheBoundary`) — caching system-prompt
  *tokens* at the provider for cost/latency. There is no analogue of our
  `pipeline_cache.go` semantic response cache, so openclaw structurally cannot replay a
  stored answer for a new input (our turn-collapse).
- **CONFIRMED — role assembly is host-supplied + full message history.**
  `agent-harness.ts:392` `createTurnState()` builds `context.messages` (full
  `session.buildContext()`), a host-provided `systemPrompt(...)`, and tools, then calls
  the model. The harness default is `"You are a helpful assistant."`; richness is the
  host's choice, but the harness imposes no pre-model content interception.

**Net:** the load-bearing claim survives code verification with a corrected framing —
the differentiator is **content-level interception** (response cache / shortcuts /
output guards that override a valid answer), which roboticus has and openclaw does not.
The reliability/context machinery is comparable in both.

## Chosen direction (operator, 2026-06-09): keep the pipeline, advisory posture

The pipeline stays. What changes is its **default posture: from overriding to
advisory** — our stages should behave like openclaw's hooks (shape the context the
model sees; gate unsafe *actions*), not replace what the model *says*. Every stage
sorts into:

- **KEEP overriding (correct):** hard safety gates — financial-action verification,
  L1 injection decode, irreversible-tool confirmation. They gate *actions*.
- **LIGHTEN to advisory:** behavioral guards/verifiers — feed a prompt-level nudge into
  a bounded retry, or annotate and pass through; the model keeps control of the words.
- **REMOVE (not lightenable):** the semantic *response* cache for conversational turns,
  and any pre-model shortcut that *answers* a conversational turn. (Context-enrichment
  shortcuts and provider prompt-prefix caching stay.)

**Validation gate ("earn each removal with a number"):** disable a stage, run the
behavior-soak + adversarial harness, keep it only if removing it measurably worsens
turn-collapse / guard-false-fire / confabulation / scorecard. The bucketing is the
hypothesis; the harness is the arbiter — so we don't repeat the "lighten by feel"
mistake that produced the over-firing.

### Status
- **REMOVE — conversational response cache: DONE.** `shouldBypassSemanticCacheForPrompt`
  now bypasses context-dependent turns (acknowledgements/affirmations/continuations/
  ≤3-word follow-ups) for both lookup and store (`internal/pipeline/pipeline_cache.go`).
  Ends the cache-replay engine of the turn-collapse. (The per-instance model-greeting
  on lost context is the separate REMOVE-pre-model-shortcut step.)
- **Harness instrument: DONE.** `must_not_revert_to_greeting` check +
  `testdata/adversarial/issues/turn-collapse-affirmation.json` (pending-action
  affirmation must continue, not greet) — the measurement for the turn-collapse rate.
- **Next:** the LIGHTEN bucket (guard classification) — gated on the harness numbers.

## Honest caveats
- openclaw file counts (guard 469 / retry 580 / cache 993) show it is *not* a toy; its
  guards/retries are mostly transport/provider robustness + context hygiene, not
  output overriding. The qualitative read (advisory vs overriding) is the load-bearing
  claim, and it is evidenced above — but a full per-layer classification of our ~2600
  guard touchpoints (step 3) is required before deletion, not before the determination.
- This audit covers *behavior* (role + correction). It does **not** evaluate
  roboticus's genuinely-valuable differentiators (durable memory tiers, treasury,
  multi-channel delivery) — those are orthogonal to the behavior problem and out of
  scope for this refactor.
