# Semantic Turn Classifier — Design

Date: 2026-06-09 · Status: design (review before build)

> **Decision (operator, 2026-06-09):** method = embedding centroids (extend
> `GuardSemanticClassifier`); approach = design first, then build. This document is
> the design for review — no code yet.

## Problem

The turn-classification layer (intent, tool-profile/envelope, topic-shift,
correction-vs-new-subject, scheduling-vs-web, social-vs-task) is implemented as a
pile of **phrase-list heuristics** — ~18 `looksLikeX(lower)` functions that
substring-match curated keyword sets:

- `task_synthesis.go`: `classifyIntent` (taskMarkers/codeMarkers/creativeMarkers/
  questionMarkers + the `<50-char → conversational` default), `isSocialConversationalTurn`,
  `looksLikeMemoryBackedActionTask`, `looksLikeTimeQuestion`, `looksLikeSimpleArithmeticQuestion`,
  `looksLikeLanguageRuntimeFactQuestion`, `looksLikeBoundedAuthoringTask`, `looksLikeDerivableDirectFactQuestion`.
- `turn_policy.go`: `looksLikeSchedulingTask`, `looksLikePublicWebReadTurn`,
  `looksLikeSubagentDelegationTask`, `looksLikeToolDemonstrationTurn`,
  `isContextSettingOnlyTurn`, `requiresExplicitAuthorityMutation`.
- `turn_policy_context.go`: `looksLikeCorrectionTurn`, `signalsTopicChange`,
  `looksLikeSourceDatasetContinuation`.
- `perception.go`: `IsFreshExternalInfoRequest`.

**Why this is the wrong layer.** Each function works until the next synonym
("let's pivot", "switching gears", "kill that job") and then mis-routes — wrong
tool surface, wrong envelope, inherited context that shouldn't carry. This is a
brittleness treadmill, and it is a **regression against a decision already made**:
keyword `Intent::matches()` was deprecated in favor of the embedding
`SemanticClassifier`, and `GuardSemanticClassifier` already does centroid-based
classification for the guards. The recent cron fixes (signalsTopicChange,
scheduling markers, run/rerun verbs) re-grew exactly the pattern that decision
retired. They are a temporary floor to be superseded, not the answer.

## Goal

Replace the **classification** in the turn-policy/intent layer with
embedding-centroid classification (extending `GuardSemanticClassifier`), so a
turn's category is decided by semantic similarity to calibrated exemplars, not by
literal phrase matching. Keep the **routing** (class → intent → `TurnEnvelopePolicy`
→ tool surface) deterministic in code — per the standing rule *code answers
routing; the model/embedder answers judgment*.

Non-goal: replacing the deterministic routing map or the hard safety gates
(financial-action verification, L1 injection decode, irreversible-tool
confirmation). Those stay code and stay overriding.

## Approach

Introduce a `TurnClassifier` that reuses the `GuardSemanticClassifier` machinery
(cached centroids, neutral-baseline subtraction, single per-turn embed, calibrated
per-category thresholds, `EmbedTask.classification` prefix, `embedding_version`
fingerprint). It scores the **user turn** against a set of turn categories and
returns a `TurnClassification{ Scores map[string]float64, Top string, Margin float64 }`.

### Category taxonomy (each replaces one or more phrase lists)

| Category | Replaces | Drives |
|---|---|---|
| `INTENT_TASK_ACTION` | taskMarkers, run/rerun verbs, `looksLikeMemoryBackedActionTask` | intent=task; action envelopes |
| `INTENT_QUESTION` | questionMarkers, derivable/time/arith/runtime fact helpers | intent=question |
| `INTENT_CODE` | codeMarkers, `looksLikeSourceBackedCodeTask` | intent=code |
| `INTENT_CREATIVE` | creativeMarkers, `looksLikeBoundedAuthoringTask` | intent=creative |
| `INTENT_SOCIAL` | `isSocialConversationalTurn`, `<50-char` default | conversational / light envelope |
| `PROFILE_SCHEDULING` | `looksLikeSchedulingTask` | FocusedScheduling (cron tool) |
| `PROFILE_WEB_READ` | `looksLikePublicWebReadTurn`, `IsFreshExternalInfoRequest` | FocusedWebRead |
| `PROFILE_DELEGATION` | `looksLikeSubagentDelegationTask` | FocusedDelegation |
| `PROFILE_INSPECTION` | `looksLikeFocusedInspectionTurn` | FocusedInspection |
| `PROFILE_MEMORY_ACTION` | `looksLikeMemoryBackedActionTask` | FocusedMemoryAction |
| `TOPIC_SHIFT` | `signalsTopicChange` (negative signal) | break live-info inheritance |
| `CORRECTION_CONTINUATION` | `looksLikeCorrectionTurn`, `looksLikeSourceDatasetContinuation` | inherit prior live-info obligation |
| `CONTEXT_SETTING_ONLY` | `isContextSettingOnlyTurn` | no-mutating-tools light envelope |

(Exact category set is a review point — some may merge; intent and profile may be
two classifier heads sharing one embed.)

### Decision policy

1. Embed the user turn once (classification task).
2. Score all categories; subtract the neutral baseline (cancels nomic's high
   per-text cosine, exactly as the guard classifier does today).
3. Intent = argmax over the `INTENT_*` heads above its calibrated threshold, else
   the deterministic **safe default** (`general`/standard envelope) — NOT a model
   call (operator chose pure-embedding, no hybrid fallback).
4. Profile = argmax over `PROFILE_*` heads above threshold; ties/low-confidence →
   the conservative default surface (current `toolProfileForTurn`).
5. `TOPIC_SHIFT` above threshold suppresses live-info inheritance;
   `CORRECTION_CONTINUATION` above threshold enables it. Both below → no
   inheritance (safe default).
6. Hard safety gates (financial/injection/irreversible) run **after** and remain
   deterministic and overriding regardless of classification.

### Confidence & safe defaults (no model fallback)

Because the operator chose pure-embedding (not hybrid), every head has a
calibrated threshold and a **deterministic safe default** when no head clears it.
Safe defaults are chosen to fail toward *less* capability/inheritance, never more
(e.g. ambiguous → standard envelope with the default tool surface, no inherited
web-read, no mutating-only surface). This makes a low-confidence classification
degrade to "ordinary turn", not to a wrong specialized envelope.

## Calibration & validation

This is the part that makes it "calibrated centroids", not "magic vectors":

- **Exemplar curation** per category (lexically diverse, paraphrase-rich), plus a
  **held-out labeled corpus** (extend `guard_embedder_soak_corpus.json` with turn
  categories) that is NOT reused as exemplars — the same anti-overfit rule the
  guard soak already enforces.
- **Threshold derivation** from the observed positive/negative score gap under the
  **pinned** runtime + task prefix (same method as `CompletionAssertionThreshold`
  and the pending-action floor).
- **Soak gate**: add a turn-classification arm to `scripts/run-embedder-soak.sh`
  so a runtime/prefix change fails loud and forces recalibration (reusing the
  `embedding_version` fingerprint + runtime pin/assert already in place).
- **Behavioral soak**: the existing behavior-soak + adversarial harness validate
  end-to-end (the cron/topic-switch cases become permanent adversarial cases).

## Migration plan (incremental, behind the classifier)

1. **Build `TurnClassifier`** (exemplars + threshold scaffolding + tests) with the
   soak arm — no consumer changes yet.
2. **Migrate the worst offenders first** (the cron pain): `PROFILE_SCHEDULING` vs
   `PROFILE_WEB_READ`, `TOPIC_SHIFT`/`CORRECTION_CONTINUATION`, and the
   `INTENT_TASK_ACTION` (run/rerun) decision. Each migration: classifier decides;
   the phrase-list function is deleted or reduced to a thin deterministic guard for
   genuinely-unambiguous tokens (e.g. an exact `/command`).
3. **Migrate intent** (`classifyIntent`) onto the `INTENT_*` heads; retire the
   `<50-char → conversational` default.
4. **Migrate the remaining helpers** (social, context-setting, delegation,
   inspection, memory-action) head by head, each gated by its soak number.
5. **Retire `containsAnyMarker`-based turn classifiers** once all consumers move.

Each step is independently shippable and reversible; a head is kept only if its
soak/behavioral number is at least as good as the phrase list it replaces
(disable-and-measure, the same gate as the advisory-posture program).

## Risks & mitigations

- **Embedding fragility / runtime drift** — the exact pain of the 2026-06-06
  regression. Mitigated by the discipline already built: task-prefix embedding,
  runtime pin + assert, `embedding_version` fingerprint, recalibration soak gate.
  This design does not add a new embedder; it reuses the pinned one.
- **Routing is mildly safety-relevant** (wrong tools = wrong capabilities).
  Mitigated by: safe-default-toward-less-capability, and the hard safety gates
  staying deterministic and overriding after classification.
- **Hot-path cost** — one extra embed per turn. The guard classifier already
  embeds per turn; centroids are cached once. Net cost is ~one embedding call,
  acceptable and already paid on the guard path (can share the single embed).
- **Calibration burden** — real, ongoing. This is the cost of correctness over
  brittleness; the soak gate makes drift loud instead of silent.

## What stays deterministic (explicitly)

- Class → `TurnEnvelopePolicy` → tool-surface mapping (routing).
- Hard safety gates: financial-action verification, L1 injection decode,
  irreversible-tool confirmation.
- Exact operator commands / aliases (`/clear`, slash-commands).

## Open questions for review

1. One classifier with multiple heads vs separate intent/profile classifiers
   (shared embed either way)?
2. Category granularity — merge the rarely-distinguished profiles?
3. Should `TOPIC_SHIFT`/`CORRECTION_CONTINUATION` be a margin between two centroids
   rather than two independent thresholds (they are mutually exclusive)?
4. Share the single per-turn embed between the turn classifier and the guard
   classifier to avoid double-embedding?
