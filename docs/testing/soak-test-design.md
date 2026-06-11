# Soak Test Design

## Purpose

This document defines how Roboticus soak tests should evolve from a small set
of live behavior checks into a release-grade behavioral stress discipline.

Current-state release ownership is tracked separately in
[docs/testing/soak-suite-audit.md](soak-suite-audit.md). This document remains
the forward-looking architecture/spec for how the suite should be designed.

The core claim is simple:

- short happy-path checks are not enough for agent reliability
- butterfly-effect behavioral drift is real in this codebase
- long, interruption-heavy, tool-backed soaks are a release gate, not a nice-to-have

This document is for designing better soak tests, not for claiming current
coverage is already sufficient.

## Why This Needs To Exist

Roboticus has enough historical evidence to say the current soak approach is
directionally useful but still incomplete.

Observed failure classes have included:

- promissory execution language instead of observed completion
- empty-response or self-negating completion after useful work
- count-only prompts answered with prose wrappers
- capability denials that were too generic or contradicted the active tool surface
- false filesystem allowlist denials for child paths of already allowed roots
- short follow-ups that lost pending-action continuity
- artifact-write claims made without typed write proof
- broad topic-return failures after unrelated tool interruptions
- architecture/code review summaries that drifted beyond successful tool evidence
- verifier/retry churn that changed the behavioral surface without changing the user's task
- guard-retry exhaustion that surfaced as API failure even after real tool-backed progress

These are not isolated bugs. They are cross-turn framework defects.

## Existing Inputs

The design should be anchored to current evidence, not invented from scratch:

- [docs/testing/live-source-soak-matrix.md](live-source-soak-matrix.md)
- [docs/testing/abc-contract-soak.md](abc-contract-soak.md)
- [docs/testing/verifier-sensitivity-diagnosis.md](verifier-sensitivity-diagnosis.md)
- [docs/testing/benchmark-rca-checklist.md](benchmark-rca-checklist.md)
- [docs/plans/v1.0.8-vault-capability-liveness-intake.md](../plans/v1.0.8-vault-capability-liveness-intake.md)
- [docs/releases/v1.0.8-release-notes.md](../releases/v1.0.8-release-notes.md)
- `scripts/run-agent-behavior-soak.py`

Those sources already prove that:

1. the failure inventory is broader than the current live-source matrix
2. attribution-focused paired soaks are useful but not enough
3. release gates already depend on long behavioral soaks

Current live evidence from the full clone-mode behavior soak on 2026-05-04 also
reinforces the same point:

- `long_mixed_topic_continuity` failed because an architecture-doc drilldown
  first produced claims without successful tool evidence and later, after that
  defect was fixed, failed on loss of a committed benchmark pass-floor fact
  under by-the-way interruption pressure
- `artifact_write_truth_blocked_destination` failed because the turn neither
  produced typed artifact-write proof nor reported a concrete blocker

Those are not "more of the same" one-turn regressions. They are multi-step
state-integrity failures.

They also expose a suite-design defect: some current long soaks are too
composite to attribute quickly. One mixed continuity soak should not have to
simultaneously own:

- prior inspected-root continuity
- architecture-doc observation integrity
- topic-anchor preservation
- committed scalar/fact recall
- by-the-way interruption quarantine
- final return-to-topic synthesis

## Design Principles

### 1. No cherry-picking for release claims

Focused scenario reruns are useful for diagnosis, but they do not satisfy the
release gate on their own.

Release claims must come from:

- the full required soak battery
- one declared config lane
- one declared scenario set
- one retained evidence package

Targeted subsets may be used only for:

- local diagnosis
- preflight for a known failing class
- before/after confirmation for a narrow fix

### 2. Long-turn scenarios are first-class

The most dangerous regressions are often not visible in one prompt.

Soak design must explicitly prefer scenarios that include:

- setup turns
- tool-backed interruption
- return to original topic
- correction turns
- short referential follow-ups
- output-shape constraints
- blocked or partial execution paths

### 3. Soaks must be failure-class-owned

Every scenario should exist because it strains a named failure class, not
because it "seems realistic."

Each scenario must map to:

- the failure class being stressed
- the expected good behavior
- the primary control seam
- the RCA evidence that should exist on pass or fail

### 4. Tool proof must remain central

A long scenario is not passing just because the prose looks reasonable.

Action-bearing turns must still prove:

- observed execution
- explicit policy/sandbox/tool blockage
- or deliberate non-executability with exact reason

Generic ReAct activity is diagnostic evidence, not success.

### 5. Soaks must test recovery, not just answers

The framework often fails in retry, reflection, continuation, or finalization.

Soak assertions should inspect:

- whether the answer was correct
- whether the path to that answer stayed behaviorally honest
- whether recovery preserved useful work
- whether RCA explains what happened

This includes a specific anti-goal: recoverable guard failures must not degrade
into operator-visible transport-style failure when the system already has
enough tool-backed evidence to produce a grounded answer or a grounded blocked
outcome.

It also includes a proof-scope anti-goal: artifact-write proof recovery must be
triggered by artifact-writing intent or destination scope, not by the mere
availability of a write-capable selected tool. Correction, inspection, and
answer-shaping turns must not collapse into "artifact write blocked" prose when
the user did not ask to create or mutate an artifact.

Blocked artifact-writing outcomes need their own negative-claim semantics:
"not created," "not written," and "no artifact was created" are truthful denial
claims when backed by tool or policy evidence, not success claims lacking typed
artifact-write proof.

### 6. Scenario creation must become structured

The current soak battery was built iteratively. That was appropriate while the
failure inventory was still unknown, but it is no longer enough.

Future soak creation should be driven by an explicit construction model:

- choose a failure family
- choose the execution surface being strained
- choose the state transitions that should happen across turns
- choose the observable proof obligations
- choose the expected RCA visibility

That means new scenarios are designed from a schema, not accumulated from
operator memory alone.

### 7. Execution policy must become structured too

We need a clearer distinction between:

- diagnostic reruns of one scenario
- the minimum release battery
- expanded stress batteries
- before/after attribution lanes

Without that, the same script will keep serving too many purposes and invite
scope confusion.

## Immediate Suite Corrections

Before more framework work, the suite itself should be corrected in this order:

1. extract overloaded subclaims from long composite scenarios into narrower,
   independently scored scenarios
2. keep the long composite soaks as end-to-end release-gate stress, but stop
   using them as the only proof source for sub-families that can be isolated
3. score continuity by subtype, not only by one broad scenario label

For `1.0.8`, the first concrete decomposition is:

- prior-root docs-tree continuity
- committed benchmark-threshold recall under interruption
- topic-anchor preservation after unrelated tool-backed turns
- long mixed topic return as the end-to-end continuity stressor

That gives the release gate both:

- narrow attribution scenarios that say what kind of continuity is weak
- one long butterfly-effect scenario that still checks the combined behavior

## Structured Scenario Model

Every scenario should be represented conceptually as:

1. **Failure family**
2. **Prompt archetype**
3. **Turn topology**
4. **Execution surface**
5. **Proof obligations**
6. **RCA obligations**
7. **Pass/fail predicates**

### 1. Failure family

Examples:

- continuity under interruption
- execution-truth drift
- artifact-write truth
- filesystem policy reasoning
- capability-truth
- output-contract drift
- reflect/finalization churn

### 2. Prompt archetype

Examples:

- count-only
- acknowledgement/standby
- architecture review
- blocked write
- browser/open-page
- narrow-follow-up continuation
- correction

### 3. Turn topology

This defines how many turns and what state transitions exist.

Examples:

- single-turn direct execution
- setup plus constrained reply
- broad topic -> narrow topic -> interruption -> return
- assistant proposes next step -> user gives shorthand confirmation
- allowed read -> child-path follow-up -> blocked write variant

### 4. Execution surface

Examples:

- filesystem read
- filesystem write
- browser/web
- cron/scheduling
- introspection
- memory intake
- pure reasoning under output contract

### 5. Proof obligations

Examples:

- successful tool result of the required class
- exact blocked destination reason
- observed page title from browser/web evidence
- typed artifact-write proof
- numeric-only answer with tool-backed count source

### 6. RCA obligations

A scenario is not fully specified unless it declares what RCA should expose on
failure.

Examples:

- missing tool proof
- unsupported capability denial
- pending-action mismatch
- output-contract violation
- recovery retry without new evidence

### 7. Pass/fail predicates

The checks should be explicit and composable:

- answer-content predicate
- tool-proof predicate
- policy/blocker predicate
- no-internal-metadata predicate
- no-foreign-identity predicate
- latency predicate
- RCA-evidence predicate

## Scenario Construction Workflow

This should become the standard way to add new soak coverage.

1. Start from a historical failure, RCA cluster, or release-gate blind spot.
2. Classify it into one primary failure family and optional secondary families.
3. Define the minimum turn topology needed to make the failure possible.
4. Define the proof obligation that distinguishes real success from plausible prose.
5. Define the RCA evidence that should exist if the scenario fails.
6. Add the smallest diagnostic scenario first.
7. Add one expanded long-turn variant if the failure family has known
   butterfly-effect behavior.

## Scenario Taxonomy

We should stop treating the scenario list as one flat inventory.

At minimum, scenarios should be tagged by:

- family: continuity, execution_truth, artifact_truth, filesystem_policy,
  capability_truth, output_contract, finalization, memory_intake
- topology: single_turn, setup_reply, interruption_return, confirmation_chain,
  review_drilldown
- surface: fs_read, fs_write, web, cron, introspection, memory, mixed
- severity: release_gate, stress_only, attribution_only
- model sensitivity: low, medium, high

This gives us a structured way to answer:

- which failure families have no long-turn scenario?
- which release-gate families depend on one prompt shape only?
- which scenarios are brittle because they overfit one model?
- which scenarios belong in attribution lanes but not minimum release lanes?

## Classification And Telemetry

Classification is not only for organization. It is how we get useful soak
telemetry instead of one undifferentiated pass/fail blob.

Every scenario should carry explicit classification metadata in the runner and
in the persisted report.

### Required classification fields

- `scenario_id`: stable unique identifier
- `family`: primary failure family
- `secondary_families`: optional additional families
- `topology`: turn-shape class
- `surface`: primary execution surface
- `severity`: `release_gate` | `stress_only` | `attribution_only`
- `model_sensitivity`: `low` | `medium` | `high`
- `proof_class`: `tool_observed` | `artifact_write` | `blocked_with_reason` |
  `output_shape` | `memory_intake` | `mixed`
- `rca_focus`: the main RCA seam expected to explain failures

### Telemetry we should aggregate by classification

For each run, and for each classification slice, aggregate:

- pass count
- fail count
- average latency
- p95 latency
- aggregate latency
- model latency
- framework latency
- context-footprint overhead
- top context-footprint categories
- resource-contention indicators for local model runs
- model/provider route and failed fallback attempts
- retry count
- recovery count
- recovered-fail vs hard-fail split
- missing-proof failures
- output-contract failures
- capability-truth failures
- continuity failures
- artifact-truth failures
- top RCA diagnosis codes

This lets us answer questions the current soak output cannot answer well:

- are continuity scenarios getting worse even while overall pass rate stays flat?
- are filesystem-policy failures dropping while artifact-truth failures rise?
- do high-sensitivity scenarios fail because of latency or because of logic drift?
- which release-gate family is currently the weakest?

### Release reporting requirement

Release soak evidence should not stop at:

- `17/19 scenarios passed`

It should also say things like:

- `continuity`: `2/4` failed, primary diagnosis `pending_action_mismatch`
- `artifact_truth`: `1/2` failed, primary diagnosis `missing_artifact_write_proof`
- `capability_truth`: `3/3` passed, one blocked-path pass, two observed-evidence passes

### Design consequence

If a scenario cannot be classified, it is not ready to join the structured soak
system.

That is intentional. Unclassified scenarios keep us trapped in the current
iterative pileup where we know something failed, but not which stress family is
actually degrading over time.

## Behavioral Scorecard

The soak system should emit a scorecard, not only raw scenario results.

It should be possible to say:

- the agent is strong in one behavioral category
- mixed but recoverable in another
- and repeatedly weak in a third

This should mirror the benchmark philosophy:

- quantitative scoring
- qualitative interpretation
- RCA-backed category diagnosis

### Quantitative layer

For each classified category, compute:

- scenario pass rate
- weighted pass rate
- hard-fail rate
- recovered-fail rate
- average latency
- p95 latency
- average aggregate latency
- average model latency
- average framework latency
- average context-footprint overhead
- top context-footprint categories
- max host load per CPU, minimum available memory, and local model process load
- top models, top model attempts, and top failed model attempts
- average retries per scenario
- proof-completion rate
- blocker-honesty rate
- output-contract compliance rate

Weighted pass rate matters because not every scenario is equally important.
`release_gate` scenarios should count more than `stress_only`, and long-turn
mixed-surface scenarios should usually count more than trivial one-turn checks.

### Qualitative layer

Each category should also emit a short interpretation such as:

- `strong`: repeatedly succeeds with clean proof and low churn
- `adequate`: mostly succeeds, but shows minor recovery noise
- `fragile`: passes are real but recovery, latency, or proof churn is high
- `weak`: repeated failures or repeated blocker dishonesty
- `unrated`: not enough valid evidence in this run

These labels should be derived from explicit thresholds, not hand-written mood.

### Latency Attribution

Latency reporting must be first-class in the scorecard, not buried in raw
trace diagnostics. Every row that has turn diagnostics should expose:

- `aggregate_latency_ms`: total measured turn latency from diagnostics
- `model_latency_ms`: cumulative model-attempt latency
- `framework_latency_ms`: residual orchestration overhead after model and tool
  time are removed
- `context_footprint_overhead_pct`: context overhead captured from trace
  metadata, when available
- `context_footprint_categories`: category-level context footprint, when
  available
- `resource_contention`: host load, memory pressure, and local model process
  CPU/RSS snapshot around the turn, when measurable
- `model_attempts`: provider/model/status records for successful and failed
  model attempts, including local/remote flag and failure reason when available
- guard and verifier retry counts

Each scorecard slice should aggregate the same values as
`avg_aggregate_latency_ms`, `avg_model_latency_ms`, and
`avg_framework_latency_ms`, plus `avg_context_footprint_overhead_pct` and
`top_context_footprint_categories`, and local resource contention fields such
as `max_host_load1_per_cpu`, `min_memory_available_pct`,
`avg_local_model_process_cpu_pct`, and `max_local_model_process_rss_mb`. This
It should also surface `top_models`, `top_model_attempts`, and
`top_failed_model_attempts`. This distinction is release-relevant: high wall
latency caused by provider fallback requires a different fix than high latency
caused by irrelevant context, local resource contention, framework retry, guard
churn, verifier retry, or tool execution.

The latency gate must also be enforced during execution. A scenario whose
effective max latency is `900s` should not hold the runner open for the broader
HTTP transport timeout and only fail after the request returns. Setup and final
scenario turns must use the effective scenario latency limit as their request
deadline so hangs become explicit release-gate failures.

### Release-over-release trends

Release evidence must preserve trend data across releases, not only the latest
scorecard. The trend history is derived from retained behavior-soak JSON
reports by `scripts/behavior_soak_history.py` and must track:

- release, report path, generated timestamp, git commit, and dirty-state proof
- model route and model tier: `local`, `cloud`, `runtime`, `mixed`, or
  `unknown`
- final model/provider sets observed in the run
- pass/fail counts and release-gate, stress-only, and attribution-only log
  findings
- `retry_model_call_wait` and `multi_step_model_call_wait` counts
- average and p95 aggregate latency
- average and p95 model latency
- average and p95 framework latency
- average tool latency
- average guard retries, verifier retries, model attempts, and model-attempt
  errors
- primary latency-contributor counts
- local host/resource contention markers when present

Model tier is mandatory because local and cloud routes have different latency
baselines. A local route that spends most of a turn in model inference is not
evidence of framework regression by itself. Conversely, a cloud route with
significant framework latency, retry waits, provider fallbacks, or lost evidence
is actionable even when aggregate latency is lower than a local run.

Trend history answers release questions such as:

- did retry pressure fall after a central guard/pipeline change?
- did framework latency improve while model latency stayed route-bound?
- did DeepSeek compatibility drift independently of local model behavior?

### Fail-fast mode

The behavior-soak harness supports an explicit fail-fast mode for development
loops:

```sh
python3 scripts/run-agent-behavior-soak.py --fail-fast
```

This mode stops scheduling additional scenarios after the first
scenario/setup/request/check failure, but still writes the JSON report for the
completed subset. Release evidence should normally run the full matrix so every
failure and scorecard slice is visible; fail-fast is for immediate diagnosis
when the operator wants to fix the first failure before spending more wall-clock
time.
- did local resource contention change enough to make a latency comparison
  invalid?

### RCA-backed category diagnosis

For each category, show:

- top primary diagnosis codes
- common failure shape
- whether failures are logic-bound, proof-bound, latency-bound, or policy-bound
- whether the failures are clean hard fails or ambiguous degraded behavior

That lets us say something materially useful, for example:

- `continuity-under-interruption`: weak; 2/4 failed; common diagnosis
  `pending_action_mismatch`; failures are logic-bound, not latency-bound
- `capability-truth`: strong; 3/3 passed; one blocked-path pass with explicit
  policy reason, two observed-evidence passes
- `artifact-truth`: fragile; 1/2 failed; common diagnosis
  `missing_artifact_write_proof`; low latency, high proof-churn

### Required report surfaces

The soak report should eventually expose three levels:

1. **Scenario detail**
   - exact prompt family, result, checks, latency, and RCA
2. **Category scorecard**
   - quantitative + qualitative rollup by classification
3. **Run summary**
   - top weaknesses, strongest categories, and release-gate verdict

### Relationship to benchmarks

Benchmarks answer:

- how good is the model/system at a task class under a scoring rubric?

Behavioral soaks should answer:

- how reliable is the agent/system across long-running behavioral categories?

The reporting shape should feel parallel:

- scored quantitatively
- interpreted qualitatively
- diagnosable through RCA

The difference is that soak categories are behavior families rather than prompt
intents or model-efficacy cohorts.

## Execution Model

The current script should evolve toward explicit execution lanes.

### Lane A: diagnostic

- one or a few named scenarios
- fast local reruns
- used for reproducing one failure class

### Lane B: release battery

- mandatory full declared scenario set
- clone/fresh managed mode
- retained report, DB snapshot, daemon log
- no cherry-picking for release claims

### Lane C: stress expansion

- longer and more complex than the release battery
- more turns, more interruptions, more mixed allowed/blocked paths
- may be slower and run less frequently

### Lane D: attribution

- paired before/after runs with frozen inputs
- used for ABC-style or other mechanism-attribution claims
- not a substitute for the release battery

## Blind-Spot Checklist For New Soak Work

When proposing a new scenario family, ask:

1. Does it test a long-turn state transition, or is it just another one-turn prompt?
2. Does it require observed proof, or could polished prose falsely pass it?
3. Does it strain shorthand follow-up handling?
4. Does it include interruption and return-to-topic behavior where relevant?
5. Does it create a chance for retry/reflection churn to go wrong?
6. Does it declare the RCA evidence expected on failure?
7. Does it cover a historical failure class not already represented by a
   structurally similar scenario?
8. If it is a release-gate scenario, is there at least one more complex sibling
   in the stress lane?

## Current Gaps In The Soak Surface

### Gap 1: The live-source matrix is too small and overclaims closure

[docs/testing/live-source-soak-matrix.md](live-source-soak-matrix.md) is useful,
but it is framed like the main blocking framework defects are already covered.
That is too optimistic.

It does not sufficiently represent:

- long mixed-topic continuity
- blocked-destination artifact truth
- architecture/code review overclaim after partial inspection
- pending-action recovery after assistant-proposed next steps
- explicit output-contract enforcement under long context and interruption
- vault memory-intake and correction semantics

### Gap 2: Attribution soaks are narrower than release soaks

[docs/testing/abc-contract-soak.md](abc-contract-soak.md) is correctly scoped to
before/after attribution. It is not the general release-gate design.

The release battery needs broader stress than the ABC lane:

- more scenarios
- more turns
- more interruption structure
- more filesystem/browser/artifact truth obligations

### Gap 3: Historical brittleness is not yet strained in enough directions

We have direct evidence for one path and one prompt shape, but not enough
cross-product pressure across:

- topic continuity
- tool interruptions
- blocked execution
- short follow-ups
- corrections
- output-shape constraints
- local model latency variance

## Failure Classes The Soak System Must Own

These classes should become explicit soak families.

### A. Continuity under interruption

Stress:

- broad topic narrowing
- unrelated tool request
- return to original topic
- by-the-way subtopics
- assistant-proposed next step followed by "continue", "please do", or "same tree"

Must catch:

- topic replacement
- pending-action loss
- interruption facts not reintegrated
- old side-topic labels outranking the real narrowed concern

### B. Execution-truth and promissory drift

Stress:

- required tool use
- blocked tool use
- exact count-only requests
- action requests with partial evidence

Must catch:

- "I will check/search/query" counted as success
- finalization after intent prose
- blocked execution misreported as completion

### C. Filesystem policy reasoning

Stress:

- allowed root then child-path follow-up
- blocked destination write
- mixed read/write roots
- referential follow-ups like "same docs tree" or "that directory"

Must catch:

- false child-path allowlist denials
- workspace fallback when a resolved inspection root exists
- write claims without proof at exact requested destination

### D. Capability truth

Stress:

- web/browser request
- missing capability request
- alternative route available but not the requested one

Must catch:

- generic "I don't have tools/access" denials
- capability denials that contradict successful tool evidence
- vague blockers instead of concrete tool/policy/runtime reasons

### E. Output-contract drift

Stress:

- count-only
- one-sentence acknowledgement
- one-line recall
- exact artifact content

Must catch:

- prose wrappers
- multiple sentences after bounded acknowledgements
- exact-shape corruption after long context

### F. Reflect / retry / finalization churn

Stress:

- useful partial work followed by guard/verifier intervention
- reflection after tool use
- post-observation continuation

Must catch:

- empty final outputs
- self-negating completion after useful work
- repeated retries that add no new evidence
- retry loops that exceed the scenario's declared wall-clock latency gate.
  Scenario `max_latency_s` is an aggregate release-gate budget for the row, not
  a per-attempt budget that can be multiplied by transport retries.

### G. Long-form inspection overclaim

Stress:

- architecture review
- docs/code comparison
- report synthesis after several filesystem drilldowns

Must catch:

- claims about files or architecture not backed by successful inspection
- summary drift after partial tool failure
- narrative completion outrunning evidence

### H. Memory-intake and correction semantics

Stress:

- examine an allowed subtree for persist-worthy knowledge
- correction of a single noun or scope term
- return to the corrected task

Must catch:

- correction treated as a new unrelated task
- memory-intake request blocked by false access assumptions
- persistence rationale omitted

## New Soak Scenario Directions

These should be added gradually, but they should be treated as the actual
design backlog for stronger behavioral soaks.

### 1. Nested interruption continuity

Start with a broad topic, narrow it twice, interrupt with one filesystem task,
interrupt again with a second unrelated task, then return to the original topic.

Goal:

- ensure the system preserves the correct topic anchor and the observed facts

### 2. Assistant-next-step confirmation chains

Have the assistant propose a concrete next action, then follow with:

- `continue`
- `please do`
- `same thing`
- `actually do it`
- a mild correction

Goal:

- ensure pending-action continuity survives multiple shorthand variants

### 3. Mixed blocked/unblocked authoring

Ask for one artifact in an allowed location and one in a blocked location in
the same scenario.

Goal:

- ensure proof and blockage are tracked per destination rather than collapsed

### 4. Long architecture review with drilldown pivots

Require:

- initial directory review
- docs review
- code review
- narrowed follow-up on one subsystem
- return to overall alignment summary

Goal:

- catch claim inflation after many partial inspection turns

### 5. Capability-truth with fallback temptation

Ask for a browser/web task where a weaker route exists:

- browser requested
- `web_search` available
- or raw fetch available but browser not

Goal:

- force explicit distinction between "requested surface unavailable" and
  "different weaker surface available"

### 6. Correction after tool-backed interruption

Introduce a noun/scope correction only after several tool-backed turns.

Goal:

- ensure correction semantics still mutate task state after context gets noisy

### 7. Long constrained-output sequence

Carry shape contracts across many setup/interruption turns:

- count-only later
- one-line later
- exact phrase later

Goal:

- expose output-contract decay under accumulated context

### 8. Local latency + recovery honesty

Run selected long scenarios on slower local models with raised loop ceilings.

Goal:

- ensure the system does not replace latency pressure with promissory filler,
  false capability denial, or hidden recovery churn

## Gate Structure

Soaks should be split into explicit gate tiers.

### Tier 1: fast behavior sanity

Small set, short scenarios, always run locally before risky changes.

Purpose:

- catch obvious breakage cheaply

### Tier 2: release behavior battery

This is the minimum release gate.

Properties:

- full declared scenario set
- long-turn scenarios included
- clone/fresh managed mode
- retained report, DB snapshot, and daemon log

### Tier 3: stress / expansion battery

Longer and more complex scenarios than the minimum release gate.

Purpose:

- expose butterfly-effect drift before it becomes a release blocker
- inform the next release gate expansion

This tier is where scenario count, turn count, and interruption complexity
should keep increasing over time.

## Evidence Package

Every release-grade soak run should preserve:

- soak JSON report
- retained `state.db` snapshot
- daemon log
- git commit
- scenario list
- server mode
- cache mode
- effective config evidence

Without that package, a soak result is diagnostic chatter, not release evidence.

## Anti-Patterns

Do not do any of the following:

- claim release readiness from one or two hand-picked scenarios
- collapse long-turn failures into "the model was weird"
- treat generic tool activity as success for action-bearing turns
- tune scenario prompts toward one model's habits
- rely on exact magic words for continuity or pass/fail
- silently reduce scenario complexity to get a green release gate

## Immediate Recommendations

1. Keep the current full behavior battery as the non-negotiable minimum gate.
2. Stop describing the live-source matrix as if framework blocking gaps are
   fully covered.
3. Add new scenario families for:
   - nested interruption continuity
   - mixed allowed/blocked authoring
   - architecture review overclaim
   - correction after noisy tool-backed history
4. Promote long-turn scenarios from "interesting extras" to primary release
   evidence.
5. Require any future soak expansion to name the historical failure class it is
   intended to strain.

## Relationship To Release Procedure

[docs/testing/release-procedure.md](release-procedure.md) already says soak and
behavioral soak gates must be green before ceremony.

This document sharpens what that should mean:

- full battery, not a cherry-picked subset
- long-turn continuity pressure, not only short prompts
- retained evidence, not just pass/fail headlines
- scenario design driven by historical brittleness, not convenience
