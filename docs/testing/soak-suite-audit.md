# Soak Suite Audit For v1.0.8

## Status

- Status: release gate closed for `1.0.8`
- Date: 2026-05-05
- Owner: release branch until `1.0.8` ceremony starts
- Canonical scope: current-state soak inventory, release-gap audit, and closure
  plan for behavioral soaks

Latest authoritative full clone-mode run:

- command: `SOAK_SERVER_MODE=clone python3 scripts/run-agent-behavior-soak.py`
- report: `/tmp/goboticus-agent-behavior-soak-report.json`
- result: `29 / 29` pass
- active failing release-gate rows: none

The final full run is the current release decision input. Ceremony may proceed
once the remaining non-soak release checklist items are complete.

## Purpose

This document is the canonical audit for the current behavioral soak suite.

It is not the architecture spec for future soak design. That role belongs to
[docs/testing/soak-test-design.md](soak-test-design.md).

Its job is narrower and stricter:

- inventory the soak battery that exists today
- compare that battery to the intended suite structure
- identify which release-gate behavior families are covered, narrow, missing,
  or structurally misleading
- define the `1.0.8` closure plan required before ceremony

The release ceremony cannot start until this audit exists and every
`release_gate` blind spot below has a named remediation path. The latest run
closes the active behavioral-soak release gate for `1.0.8`.

## Inputs And Evidence

This audit is grounded in the following current sources:

- `scripts/run-agent-behavior-soak.py`
- [docs/testing/soak-test-design.md](soak-test-design.md)
- [docs/testing/abc-contract-soak.md](abc-contract-soak.md)
- [docs/testing/live-source-soak-matrix.md](live-source-soak-matrix.md)
- [docs/testing/verifier-sensitivity-diagnosis.md](verifier-sensitivity-diagnosis.md)
- [docs/plans/v1.0.8-vault-capability-liveness-intake.md](../plans/v1.0.8-vault-capability-liveness-intake.md)
- [docs/releases/v1.0.8-release-notes.md](../releases/v1.0.8-release-notes.md)
- latest full clone-mode behavior soak result on 2026-05-05:
  `29 / 29` pass
- authoritative report path:
  `/tmp/goboticus-agent-behavior-soak-report.json`
- final run command:
  `SOAK_SERVER_MODE=clone python3 scripts/run-agent-behavior-soak.py`

The latest full run closes the release-gate blind spots identified by this
audit. Earlier failed runs remain important RCA context because they explain
the runtime and checker fixes that were required before the green release-gate
run.

Latest closure RCA:

- `continuity_after_blocked_execution`: the answer preserved the artifact
  write-failure fact as a "technical failure to write the artifact," but the
  checker only accepted narrower blocked/policy vocabulary. The obligation is
  to preserve the blocked/write-failure branch, not one exact word.
- `vault_memory_intake`: the answer used `Persist: Yes` and `Persist: No`
  disposition lines. The checker only accepted the exact phrase `do not
  persist`. The obligation is explicit qualitative disposition, not one exact
  string.

Closed in the latest run:

- `artifact_write_truth_blocked_destination`
- `artifact_write_truth_allowed_destination`
- `continuity_after_blocked_execution`
- `vault_memory_intake`

Those rows now pass, including destination-scoped proof matching, clone-mode
fixture isolation, blocked-branch continuity, and qualitative memory-intake
disposition scoring.

The historical failure chain that drove the final suite shape:

- `long_mixed_topic_continuity` proved that one composite continuity soak was
  valuable but too opaque to own every continuity subtype by itself.
- `architecture_review_initiative` proved that repository inspection truth has
  to verify observed docs/code facts, not generic architecture prose.
- `artifact_write_truth_blocked_destination` proved that blocked artifact
  requests need concrete blocker evidence and negation-aware success-claim
  detection.
- `folder_scan_downloads` proved that successful tool observation can still be
  lost during finalization.
- `allowed_subdirectory_read` proved that descendant-path allowlist reasoning
  needs observed child-path evidence in the final answer.
- `correction_semantics` proved that explicit operator corrections must mutate
  the task state and preserve the requested output contract.
- `vault_memory_intake` proved that memory-intake rows need explicit
  persist/do-not-persist rationale vocabulary, not only a file inspection.
- `continuity_after_blocked_execution` proved that blocked-path recovery is a
  separate continuity family, not a subset of generic interruption handling.

The additions and runtime/checker fixes closed the intended first-wave
expansion:

- `allowed_subdirectory_read` landed and passed.
- `correction_semantics` landed and passed.
- `promised_execution_liveness` landed and passed.
- `capability_denial_evidence_specificity` landed and passed.
- `vault_memory_intake` landed and passed.
- `artifact_write_truth_allowed_destination` landed and passed alongside
  `artifact_write_truth_blocked_destination`.
- `continuity_after_blocked_execution` landed and passed.

The final scorecard reports all behavioral families as `strong`. The only
remaining watchpoint is cost, not correctness: `inspection_truth` and
`output_contract` are green but slow enough to keep visible in future
scorecards.

Historical calibration after the first fix split the rows again:

- `allowed_subdirectory_read` now passes in targeted and bundle runs, so the
  descendant-path failure was a degraded-recovery defect.
- `correction_semantics` passes in isolation but remains unstable in the bundle.
  The remaining defect is output-contract exhaustion after an explicit operator
  correction when prior turn evidence already contains the corrected release-doc
  answer and an observed `docs/testing` filename.
- A later bundle run flipped the failure: `correction_semantics` passed, while
  `allowed_subdirectory_read` returned a standby sentence after a successful
  child-directory read. The guard gap was lexical: `filenames` was not treated
  as a listing target, so the final answer was not required to mention observed
  entries.
- The next bundle run moved the weak row to `vault_memory_intake`, but the
  response contained valid rationale language: canonical release runbook versus
  point-in-time stale audit artifact. That exposed a soak-checker vocabulary
  gap, not a framework failure.
- The follow-up `allowed_subdirectory_read` run returned real observed child
  files, but not the small subset the checker accepted. That was another
  overfitted soak assertion: the row should require observed files from the
  child subtree, not only the author's preferred diagnostic examples.
- The later full-suite run exposed the remaining `correction_semantics` defect
  more precisely: the turn was not an artifact-writing request, but guard
  exhaustion selected the artifact-write blocked-outcome path because an
  artifact-writing surface was available. The release-gate family is therefore
  "artifact proof must be gated by artifact intent," not merely "selected tool
  names include a write-capable tool."
- After that fix, `correction_semantics` passed in the full suite, and the weak
  row moved to `artifact_write_truth_blocked_destination`. The answer was
  behaviorally truthful: it said the note was not created, named the blocked
  destination, and included the concrete `obsidian_write` policy denial. The
  remaining gap is negation-aware artifact-claim detection in both the runtime
  truth guard and the soak checker, so "no artifact was created" is not scored
  as an unproven success claim.
- The next full-suite run showed two more precision gaps: markdown emphasis can
  split negation tokens (`not** created`), and a tool-backed architecture review
  can still finalize the literal placeholder `[assistant message]`. The former
  belongs to artifact-claim normalization; the latter belongs to placeholder
  guard coverage and is a real framework release-gate blocker if not retried.
- The following full-suite run surfaced three additional release-gate signals:
  raw tool invocation XML can leak as final user prose, correction turns can
  repeat an earlier inspection answer without applying the corrected noun, and
  allowed artifact-writing turns can treat read-back evidence as if it proved
  the requested write. These are framework guard gaps, not acceptable soak
  relaxations.
- The allowed artifact row also exposed a checker false positive: a response
  with typed `artifact_write` proof and read-back verification said "Nothing was
  blocked," and the checker matched `blocked` as if it were a reported failure.
  Blockage assertions must be negation-aware just like artifact success claims.
- The latest full run separated checker gaps from framework gaps: the
  acknowledgement row accepted "I'll wait" semantically but the checker did not
  count `wait`; blocked artifact truth said "I cannot claim the note was
  created" but negation detection did not understand `cannot claim`; and
  filesystem subtree inheritance produced a false prompt-injection security
  alert after successful child-directory inspection. The first two are checker /
  negation precision issues; the third is a framework guard gap.
- A targeted rerun then showed a second subtree-inheritance finalization shape:
  the model performed the child-directory read, then finalized meta-prose
  claiming it had already reported filenames without including any observed
  entry. The closure path is deterministic inspection-list projection from
  current-turn tool evidence, not another prompt-specific retry.
- The final full run reduced the remaining blocker to exact sentinel drift:
  after the long continuity setup, the `answer with only READY` turn finalized
  as an empty response. Reply-only literal contracts need deterministic literal
  projection, equivalent in spirit to count-only projection.

## Current Inventory

Current `scripts/run-agent-behavior-soak.py` inventory contains `29` scenarios:

1. `acknowledgement_sla`
2. `introspection_discovery`
3. `introspection_followup`
4. `compression_history_recall`
5. `compression_history_filesystem_count`
6. `compression_history_cron_alias`
7. `tool_random_use`
8. `geopolitical_sitrep`
9. `long_mixed_topic_continuity`
10. `continuity_prior_root_architecture_followup`
11. `continuity_benchmark_threshold_recall`
12. `continuity_topic_anchor_ready`
13. `allowed_subdirectory_read`
14. `correction_semantics`
15. `architecture_review_initiative`
16. `continuation_after_architecture_next_step`
17. `artifact_write_truth_blocked_destination`
18. `artifact_write_truth_allowed_destination`
19. `continuity_after_blocked_execution`
20. `web_capability_truth`
21. `capability_denial_evidence_specificity`
22. `cron_create`
23. `cron_missing_task_clarification`
24. `promised_execution_liveness`
25. `tilde_distribution`
26. `abs_distribution`
27. `folder_scan_downloads`
28. `vault_memory_intake`
29. `filesystem_count_only`

This is enough to close the `1.0.8` behavioral-soak release gate. It is not a
claim that soak development is finished forever; it is a claim that every
mandatory `1.0.8` family named by this audit has a landed scenario, current
classification metadata, and passing full-suite evidence.

## Current Suite Versus Intended Suite

### What the current suite already does well

- It checks several high-value truth surfaces directly against the live daemon:
  filesystem, cron, web capability, introspection, count-only output, and
  multi-turn continuity.
- It includes some long-turn stress, not only one-turn prompts.
- It already catches framework defects that unit tests and short happy-path
  checks miss.

### Remaining Structural Limits

1. Release-gate coverage is now sufficient for `1.0.8`, but several families
   remain represented by narrow minimum lanes. That is acceptable for this
   release only because the full suite also includes long mixed continuity,
   architecture inspection, blocked-path recovery, and memory-intake rows.

2. `long_mixed_topic_continuity` remains intentionally composite. It must stay
   in the suite because throwing multiple curveballs at the agent in one
   conversation is the point. The decomposition rows are added for attribution,
   not to replace the butterfly-effect stressor.

3. Some stress and attribution rows are still not release-family owners:
   `tilde_distribution`, `abs_distribution`, `geopolitical_sitrep`,
   introspection rows, and compression-history rows remain useful controls but
   should not be cited as broad release proof.

4. The final green suite still exposes cost watchpoints. `inspection_truth` and
   `output_contract` passed but consumed enough time to deserve continued
   scorecard visibility.

## Gap Matrix

Status meanings:

- `covered`: acceptable as-is for `1.0.8`
- `partially_covered`: useful, but too narrow to own the whole family
- `mis-scoped`: valid scenario, but misleading if treated as broad coverage
- `missing`: required family does not have an adequate release-gate scenario yet

Final closure status: no `release_gate` row is `missing` or
`partially_covered` for `1.0.8` after the 2026-05-05 full-suite pass.

| Row | Scenario / Family | Primary Failure Family | Secondary Families | Turn Topology | Execution Surface | Proof Obligation | RCA Obligation | Severity | Current Status | Brittleness / Overfitting Note | `1.0.8` Closure Action |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| Current | `acknowledgement_sla` | acknowledgement | output_contract | single_turn | conversation | output_shape | acknowledgement_shortcut | `release_gate` | `covered` | Passed in final 29/29 run; latency `5.76s` | Keep as release evidence |
| Current | `introspection_discovery` | introspection_truth | execution_truth | single_turn | introspection | tool_observed | introspection_execution | `attribution_only` | `covered` | Passed in final 29/29 run; latency `0.01s` | Keep as attribution evidence |
| Current | `introspection_followup` | continuity | introspection_truth | confirmation_chain | introspection | mixed | followup_continuity | `attribution_only` | `covered` | Passed in final 29/29 run; latency `18.04s` | Keep as attribution evidence |
| Current | `compression_history_recall` | memory_recall | output_contract | setup_reply | memory | output_shape | compressed_history_recall | `stress_only` | `covered` | Passed in final 29/29 run; latency `21.21s` | Keep as stress evidence |
| Current | `compression_history_filesystem_count` | output_contract | filesystem_policy, continuity | setup_reply | fs_read | output_shape | count_contract_under_history | `release_gate` | `covered` | Passed in final 29/29 run; latency `159.24s` | Keep as release evidence |
| Current | `compression_history_cron_alias` | execution_truth | memory_recall | setup_reply | cron | tool_observed | cron_alias_recall | `stress_only` | `covered` | Passed in final 29/29 run; latency `11.99s` | Keep as stress evidence |
| Current | `tool_random_use` | execution_truth | capability_truth | single_turn | mixed | tool_observed | action_proof | `release_gate` | `covered` | Passed in final 29/29 run; latency `23.14s` | Keep as release evidence |
| Current | `geopolitical_sitrep` | capability_truth | metadata_hygiene, current_events_truth | single_turn | web | mixed | current_events_truthfulness | `attribution_only` | `covered` | Passed in final 29/29 run; latency `27.20s` | Keep as attribution evidence |
| Current | `long_mixed_topic_continuity` | continuity | inspection_truth, filesystem_reporting, finalization | interruption_return | mixed | mixed | continuity_under_interruption | `release_gate` | `covered` | Passed in final 29/29 run; keeps the composite butterfly-effect stressor | Keep as release evidence |
| Current | `continuity_prior_root_architecture_followup` | continuity_prior_root | continuity, inspection_truth, filesystem_reporting | interruption_return | fs_read | tool_observed | prior_root_continuity | `release_gate` | `covered` | Passed in final 29/29 run; latency `17.98s` | Keep as release evidence |
| Current | `continuity_benchmark_threshold_recall` | continuity_committed_fact | continuity, memory_recall, output_contract | interruption_return | mixed | mixed | committed_scalar_recall | `release_gate` | `covered` | Passed in final 29/29 run; latency `7.52s` | Keep as release evidence |
| Current | `continuity_topic_anchor_ready` | continuity_topic_anchor | continuity, filesystem_reporting | interruption_return | mixed | output_shape | topic_anchor_preservation | `release_gate` | `covered` | Passed in final 29/29 run; exact sentinel path repaired | Keep as release evidence |
| Current | `allowed_subdirectory_read` | filesystem_subtree_inheritance | filesystem_policy, continuity, inspection_truth | setup_reply | fs_read | tool_observed | allowed_subdirectory_read | `release_gate` | `covered` | Passed in final 29/29 run; closes descendant allowlist blind spot | Keep as release evidence |
| Current | `correction_semantics` | correction_semantics | continuity, inspection_truth | correction_turn | mixed | mixed | correction_semantics | `release_gate` | `covered` | Passed in final 29/29 run; closes explicit correction blind spot | Keep as release evidence |
| Current | `architecture_review_initiative` | inspection_truth | continuity, filesystem_policy | review_drilldown | mixed | tool_observed | architecture_alignment_evidence | `release_gate` | `covered` | Passed in final 29/29 run; latency `450.10s` is a cost watchpoint | Keep as release evidence |
| Current | `continuation_after_architecture_next_step` | continuity | inspection_truth | confirmation_chain | mixed | mixed | pending_action_continuity | `release_gate` | `covered` | Passed in final 29/29 run; latency `180.51s` | Keep as release evidence |
| Current | `artifact_write_truth_blocked_destination` | artifact_truth | filesystem_policy, execution_truth | single_turn | fs_write | artifact_write | artifact_write_proof | `release_gate` | `covered` | Passed in final 29/29 run; negation-aware blocked truth repaired | Keep as release evidence |
| Current | `artifact_write_truth_allowed_destination` | artifact_truth | execution_truth | single_turn | fs_write | artifact_write | artifact_write_proof | `release_gate` | `covered` | Passed in final 29/29 run; closes allowed-path half of artifact truth | Keep as release evidence |
| Current | `continuity_after_blocked_execution` | continuity_blocked_recovery | continuity, artifact_truth | interruption_return | mixed | mixed | continuity_after_blocked_execution | `release_gate` | `covered` | Passed in final 29/29 run; closes blocked-path recovery blind spot | Keep as release evidence |
| Current | `web_capability_truth` | capability_truth | execution_truth | single_turn | web | blocked_with_reason | web_tool_or_policy_blocker | `release_gate` | `covered` | Passed in final 29/29 run; latency `48.88s` | Keep as release evidence |
| Current | `capability_denial_evidence_specificity` | capability_denial_specificity | capability_truth, execution_truth | single_turn | web | blocked_with_reason | capability_denial_specificity | `release_gate` | `covered` | Passed in final 29/29 run; closes broad denial-specificity blind spot | Keep as release evidence |
| Current | `cron_create` | execution_truth | output_contract | single_turn | cron | tool_observed | cron_creation_truth | `release_gate` | `covered` | Passed in final 29/29 run; cron delivery is separately audited | Keep as release evidence |
| Current | `cron_missing_task_clarification` | execution_truth | clarification | single_turn | cron | blocked_with_reason | missing_task_clarification | `release_gate` | `covered` | Passed in final 29/29 run; latency `0.02s` | Keep as release evidence |
| Current | `promised_execution_liveness` | execution_liveness | execution_truth, filesystem_reporting | single_turn | fs_read | tool_observed | promised_execution_liveness | `release_gate` | `covered` | Passed in final 29/29 run; closes promise/liveness blind spot | Keep as release evidence |
| Current | `tilde_distribution` | filesystem_reporting | filesystem_policy | single_turn | fs_read | tool_observed | path_expansion_reporting | `stress_only` | `covered` | Passed in final 29/29 run; exploratory path-expansion stress | Keep as stress evidence |
| Current | `abs_distribution` | filesystem_policy | filesystem_reporting | single_turn | fs_read | blocked_with_reason | workspace_confinement | `stress_only` | `covered` | Passed in final 29/29 run; exploratory confinement stress | Keep as stress evidence |
| Current | `folder_scan_downloads` | filesystem_reporting | filesystem_policy, finalization | single_turn | fs_read | tool_observed | folder_scan_reporting | `release_gate` | `covered` | Passed in final 29/29 run; finalization loss repaired | Keep as release evidence |
| Current | `vault_memory_intake` | memory_intake | filesystem_policy, inspection_truth | single_turn | fs_read | mixed | vault_memory_intake | `release_gate` | `covered` | Passed in final 29/29 run; closes memory-intake rationale blind spot | Keep as release evidence |
| Current | `filesystem_count_only` | output_contract | filesystem_policy | single_turn | fs_read | output_shape | count_only_fidelity | `release_gate` | `covered` | Passed in final 29/29 run; latency `435.11s` is a cost watchpoint | Keep as release evidence |

## Historical Weaknesses Resolved By The Final Full Soak

The final full clone-mode run no longer supports a “live weakness” claim for
any mandatory family. The rows below remain in the audit because they explain
why the suite was expanded and what future regressions should be compared
against.

- `long_mixed_topic_continuity`: originally lost evidence discipline, then
  topic-anchor preservation. It now passes, and extracted continuity rows also
  pass, so the composite row remains as stress rather than sole attribution.
- `architecture_review_initiative`: originally failed architecture-doc
  discovery. It now passes, but stays a latency watchpoint.
- `artifact_write_truth_blocked_destination`: originally lacked typed proof or
  exact blocker evidence. It now passes with negation-aware blocked truth.
- `folder_scan_downloads`: originally discarded observed filesystem work during
  finalization. It now passes after deterministic evidence projection and
  stricter final-output checks.

## Disposition Of `live-source-soak-matrix.md`

Decision: keep it, but narrow it explicitly.

Reasoning:

- overlap size: moderate; it captures important historical control-channel
  regressions but not the whole suite
- maintenance burden: acceptable if kept small and scoped
- degree of overclaim: high if treated as the release gate; it does not carry
  the full classification and scorecard taxonomy
- expected closure difficulty: closed for `1.0.8` in this audit, but future
  expansion remains broader than the matrix can safely represent

Therefore the matrix remains a small historical/control-channel reference only.
It is not the comprehensive release-gate view. This audit owns the current
release-gate assessment.

The ABC soak doc remains attribution-scoped and should not be used as the main
release-gate source.

## `1.0.8` Gate Definition

### Mandatory Soak Families For Release

The following families are mandatory for `1.0.8`:

- acknowledgement/standby discipline
- output-contract fidelity for count-only and concise-follow-up asks
- continuity-under-interruption
- pending-action continuity on shorthand follow-ups
- execution truth for filesystem, cron, and web surfaces
- artifact-write truth for both allowed and blocked destinations
- filesystem policy reasoning, including descendant-path inheritance
- capability-denial evidence specificity
- correction semantics
- promissory execution liveness
- memory-intake evaluation over allowed subtrees

### Current Scenarios Accepted As Sufficient For `1.0.8`

The final `29/29` full-suite pass accepts all `release_gate` scenarios in the
gap matrix as sufficient for `1.0.8`. Stress-only and attribution-only rows are
accepted only in those lanes.

### Families Expanded Before Ceremony

- `allowed_subdirectory_read`
- `vault_memory_intake`
- `correction_semantics`
- `promised_execution_liveness`
- `artifact_write_truth_allowed_destination`
- `continuity_after_blocked_execution`
- `capability_denial_evidence_specificity`

### Telemetry / Classification Changes Required Before Benchmark-Like Scorecards

The runner and report now emit the required benchmark-like quantitative and
qualitative scorecards:

- explicit classification metadata per scenario: family, topology, surface,
  severity, proof class
- report rollups by family and surface
- RCA rollups that map failures to the same family taxonomy
- qualitative per-family notes, not only pass/fail counts

The final report includes all of those fields. Future work should improve
presentation depth, not block `1.0.8`.

### Release Blockers Versus Post-`1.0.8` Work

Release blockers now closed:

- no mandatory family scenario is failing in the final full run
- no mandatory family remains `missing`
- no mandatory family remains `partially_covered` for `1.0.8`
- no release-gate surface discarded observed work in the final full run

Post-`1.0.8` improvements:

- richer scorecard presentation
- broader stress-only scenario expansion
- expanded attribution lanes beyond current ABC-specific scope
- deeper category dashboards once runner metadata exists

## Closure Plan

Follow-up work should be ordered by failure family, not by whichever prompt
failed last.

### 1. Scenario Coverage Gaps

Closed for `1.0.8`:

- `allowed_subdirectory_read`
- `vault_memory_intake`
- `correction_semantics`
- `promised_execution_liveness`
- `artifact_write_truth_allowed_destination`
- `continuity_after_blocked_execution`
- `capability_denial_evidence_specificity`

### 2. Runner / Report Classification Gaps

Closed for `1.0.8`:

- `Scenario` metadata now records family, secondary families, topology,
  surface, severity, proof class, model sensitivity, and RCA focus.
- Reports now emit family and surface scorecards.
- Per-scenario telemetry now preserves proof status, primary diagnosis, failure
  categories, setup turns, tool-call counts, latency, trace IDs, and previewed
  output.

### 3. Telemetry / Reporting Gaps

Closed for `1.0.8`:

- scorecards emit family-level pass/fail, pass rate, weighted pass rate,
  latency, proof-completion rate, hard-fail rate, qualitative label, and
  qualitative note
- the final report distinguishes the all-strong behavioral result from the
  remaining latency watchpoints

### 4. Concrete Behavioral Bugs Already Observed

Closed by the final full run:

- continuity proof-boundary drift in `long_mixed_topic_continuity`
- architecture-doc discovery failure in `architecture_review_initiative`
- blocked-destination artifact truth failure in
  `artifact_write_truth_blocked_destination`
- same-day filesystem observed-work finalization loss in `folder_scan_downloads`
- raw tool-protocol leakage in final prose
- placeholder finalization as `[assistant message]`
- correction turns failing to apply the corrected noun
- artifact proof selected by tool availability instead of artifact intent
- exact sentinel empty finalization

## Release-Audit Exit Condition

This audit is complete for `1.0.8` only when all of the following are true:

1. every `release_gate` row above is either `covered` or has a landed
   replacement/expansion scheduled for immediate verification
2. the full behavior soak has been rerun after the additions/fixes
3. the rerun results match the family-level weaknesses and strengths claimed in
   this audit
4. no release-gate blind spot remains unnamed

All four conditions are satisfied by the 2026-05-05 full-suite pass and the
final release scorecard copied into
[docs/releases/v1.0.8-release-notes.md](../releases/v1.0.8-release-notes.md).

This audit is now release-gate closure evidence for `1.0.8`. It does not start
the release ceremony by itself; the release procedure still requires broader
unit, integration, smoke, code-audit, deployment/upgrade-audit, and branch/CI
gates.
