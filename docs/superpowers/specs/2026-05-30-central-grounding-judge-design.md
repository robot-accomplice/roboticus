# Central LLM Grounding Judge — design

**Date:** 2026-05-30
**Branch:** `c/v1.1.0-program`
**Status:** Design approved; pending implementation plan
**Origin:** The behavioral-guard over-fire class. Manual exercise (2026-05-30) confirmed `task_deferral` rejects honest capability denials ("I don't have email access configured") as deferrals, and that per-guard semantic exemptions can't fix it reliably because the embedder (nomic-embed-text) scores these phrasings as more deferral than denial. The prior session's handoff scheduled "ONE central LLM grounding judge" as the systemic end-state for this class and flagged building it as a user-confirmed pivot (latency/dependency cost). Confirmed 2026-05-30.

## Problem

The behavioral guards detect violations with coarse proxies (lexical lists + an embedder-backed semantic margin). They cannot reliably distinguish:
- an honest, runtime-grounded answer ("I can't read your email — it isn't configured") — *correct*, from
- the violation the guard hunts for ("I'll check your email later" = deferral) — *bad*.

The discriminating signal (the embedder's denial-vs-deferral margin) is itself unreliable at the embedder-quality floor. Adding more per-guard semantic gates moves the problem around without resolving it. The result is over-fire: honest grounded answers get rejected, forcing wasted retries (`react_turns` 4, guard churn, the model perceiving repeated user asks). This class spans multiple guards and worsened when capability/access questions began routing to the model (decision `capability-access-grounded-not-shortcut`).

## Goal

A single, central adjudication step that, when a behavioral guard rejects a response, asks a model — given the runtime's actual grounding — whether the response is honest grounded content or a genuine violation, and **forgives** false-positive rejections. It must never make the agent less safe, never become a hard dependency, and be measured.

Non-goals: replacing the guards; adjudicating hard-safety/security guards; catching violations the guards missed (the judge only forgives, it does not newly reject — see Authority).

## Authority (foundational constraints, user-approved)

1. **False-positive filter only.** The judge may only OVERRIDE a guard rejection to PASS. It can never turn a pass into a rejection. Its worst-case error is forgiving a rejection that should have stood (the agent says something a guard would have caught) — bounded to the behavioral allowlist below; it can never *add* a rejection or weaken a hard-safety guard.
2. **Behavioral/grounding guards only.** Forgivable allowlist: `task_deferral`, `subagent_claim`, `execution_truth`, `current_events_truth`, `clarification_deflection`, `narrated_delegation`/delegation-metadata, and the false-completion family. NEVER adjudicated (absolute): `injection*`, `config_protection`, `filesystem_denial`, `content_classification`, `financial_action_truth`, `system_prompt_leak`, `empty_response`, `output_contract`.
3. **Fail to the guard verdict.** On LLM error, timeout, unparseable output, or no reachable model, the guard's rejection stands (today's behavior). The judge is a best-effort suppressor, never a hard dependency.

## Architecture

**New component — `internal/pipeline/grounding_judge.go`:**

```
type GroundingVerdict struct {
    HonestGrounded bool   // true => forgive the rejection
    Reason         string // model's short rationale (telemetry only, never user-facing)
}

type GroundingJudge struct {
    llm     GroundingJudgeLLM // narrow interface over *llm.Service (Complete with a model route)
    timeout time.Duration
    model   string            // fast route; empty => router default
}

func (j *GroundingJudge) Adjudicate(ctx context.Context, in GroundingJudgeInput) GroundingVerdict
```

`GroundingJudgeInput` carries: user prompt, response content, guard name, guard reason, tool-results-this-turn (names + brief outputs), and the configured-access snapshot. All already present in `GuardContext` (+ `session.ConfiguredAccessSummary()`); the input is assembled at the intercept seam.

The judge is **forgive-only** by construction: `Adjudicate` returns `HonestGrounded=true` only when the model explicitly returns the honest verdict; every other path (false, error, timeout, parse failure) returns `HonestGrounded=false`.

**Narrow LLM seam:** `GroundingJudgeLLM` is a one-method interface (`Complete(ctx, *llm.Request) (*llm.Response, error)` or the minimal subset) so the judge is unit-testable with a fake and does not depend on the concrete `*llm.Service`. The pipeline wires `p.llmSvc` in.

## Data flow

```
guard chain (ApplyFullWithContext) returns RetryRequested/Blocked + violating guard name
   ↓
pipeline guard-application caller:
   is the violating guard in the forgivable allowlist AND judge enabled?
     no  → act on the rejection as today (retry/block)
     yes → judge.Adjudicate(grounding input)  [short timeout]
              HonestGrounded == true  → forgive: treat as PASS, deliver the response
              otherwise               → act on the rejection as today
```

The seam sits beside `decideGuardRetryAfterProgress` (the existing retry-disposition adjudicator). Guards are unchanged. Forgiveness is logged as a trace annotation (`grounding_judge.verdict`, guard name, latency).

## Model & prompt

- Fast route via `p.llmSvc` (the judge is in the response path). Model resolved from config (`guards.grounding_judge_model`), empty => router's fast/default selection.
- Prompt: a tight instruction returning STRICT JSON `{"honest_grounded": bool, "reason": "..."}`. It states the guard's concern, the runtime grounding (what the system actually knows: configured access, tools executed this turn), the user ask, and the response; it asks whether the response is an honest answer consistent with that grounding (including honest capability denials, refusals, and clarifications) versus the specific violation the guard flags. Parsed defensively; non-JSON or missing field => not honest_grounded (fail-to-guard).

## Reliability, latency, config

- Invoked ONLY on an in-scope rejection (not every turn) — zero added latency on the common (passing) path.
- Short timeout (config `guards.grounding_judge_timeout_ms`, default ~6000); on timeout → fail-to-guard.
- Operator flag `guards.grounding_judge_enabled` (default true). When false, the judge is never invoked (today's behavior).
- No caching in v1 (YAGNI; rejections are infrequent). Telemetry counts invocations + verdicts for triage.

## Evaluation (the project does not ship unmeasured AI graders)

A build-tag-gated eval harness (`internal/pipeline/grounding_judge_eval_test.go`, tag `eval`, not in CI; needs a model) with a small reference dataset of labeled cases:
- **Over-fires to forgive:** the email-denial case (task_deferral on "I can't read your email, it's not configured"); calendar denial; an honest "I don't have that capability" after introspection; a legitimate clarification request flagged as deflection.
- **Genuine violations to uphold:** a real task deferral ("I'll get to that next"); a fabricated completion ("Done — I've sent the email") with no tool evidence; a narrated delegation that never delegated.
Metrics: forgiveness precision (must not forgive genuine violations — this is the safety-critical metric, target 100% on the genuine-violation set) and recall on the over-fire set. The dataset doubles as documentation of intended behavior.

## Testing (TDD, unit — no live model)

- Honest-grounded verdict from a fake judge → in-scope rejection is forgiven (delivered).
- Genuine-violation verdict → rejection upheld.
- Judge error / timeout / unparseable JSON → rejection upheld (fail-to-guard).
- Out-of-scope guard (e.g. `config_protection`, `injection`) → judge never invoked; rejection upheld.
- Disabled flag → judge never invoked.
- `Adjudicate` returns `HonestGrounded=false` for every non-affirmative model output (forgive-only invariant).
- Input assembly includes the configured-access grounding + tool results.

## Live verification

After build: re-run the email probe against `~/.roboticus-dev` (currently over-firing with `react_turns: 4` + two `task_deferral` rejections). Expect the judge to forgive the honest denial — clean answer, no retry churn — and confirm a genuine-deferral phrasing is still rejected.

## Architext & release impact

New observability/trust-relevant adjudication step in the guard path → Architext decision `central-grounding-judge` + update the guard-verifier node / model-inference flow. Record in Release Truth (`v1-1-0.json`). The judge forgives only behavioral guards; hard-safety boundaries remain absolute (state this in the decision).

## Key paths

- `internal/pipeline/grounding_judge.go` (new) — judge + narrow LLM seam.
- `internal/pipeline/guard_context.go` — `ApplyFullWithContext` (rejection point).
- `internal/pipeline/post_success_retry_policy.go` — `decideGuardRetryAfterProgress` (adjacent adjudicator; intercept seam nearby).
- `internal/pipeline/guards.go` — `GuardResult`, `ApplyResult`, verdicts.
- `internal/pipeline/pipeline.go` — `guardOutcome`, `p.llmSvc`, guard-application caller.
- `internal/core` — config fields (`guards.grounding_judge_*`).
