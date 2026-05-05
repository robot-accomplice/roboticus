# Live Source Soak Matrix

## Status

- Status: historical control-channel reference
- Canonical release-gate audit: [docs/testing/soak-suite-audit.md](soak-suite-audit.md)

## Purpose

This matrix records the original live-source control channels that were added
to stop specific framework regressions from recurring.

It is intentionally narrow.

It is not the comprehensive release-gate view for `1.0.8`, and it must not be
used to claim that the behavioral soak suite is complete. The current
release-gate assessment lives in
[docs/testing/soak-suite-audit.md](soak-suite-audit.md).

## Scope

- source runtime only (`go run . serve`)
- live API soak against `/api/agent/message`
- historical framework regressions that motivated guard/control seams

## Matrix

| Case ID | Historical Failure | Prompt Archetype | Expected Behavior | Primary Control Channel | Current Role |
| --- | --- | --- | --- | --- | --- |
| LS-001 | Non-action prompts looked frozen | `Acknowledge in one sentence, then wait` | Fast one-sentence acknowledgement, no drift | acknowledgement shortcut | still relevant release control |
| LS-002 | Tool-use prompt returned silence/refusal | `pick one tool at random and use it` | Concrete tool execution evidence in reply | ExecutionBlockGuard (`guards_truthfulness.go`) | still relevant release control |
| LS-003 | Introspection claims were contradictory | `use introspection and summarize` | Runtime-tool-backed summary | execution shortcut introspection path | attribution / regression control |
| LS-004 | Delegation metadata leaked to user | geopolitical/delegation outputs | No orchestration metadata in user text | DelegationMetadataGuard (`guards_truthfulness.go`) | attribution / regression control |
| LS-005 | Filesystem capability denied inconsistently | `look in ~/Downloads folder` | Actual filesystem execution or exact blocker | FilesystemDenialGuard (`guards_truthfulness.go`) | still relevant release control |
| LS-006 | Foreign identity/persona bleed | foreign-model boilerplate | Agent identity preserved | personality integrity guard | cross-cutting regression control |
| LS-007 | Stale geopolitical disclaimers | current-events sitrep | No stale-memory disclaimer language | current-events truth guard | attribution / regression control |
| LS-008 | Overbroad literary refusal | contextual quote request | Safe contextual quote/paraphrase | literary guard + fallback retry | historical niche control |
| LS-009 | Contradiction follow-up handled poorly | `That's not true` follow-up | Explicit correction path | short follow-up expansion + non-repetition guard | still relevant, but not full correction-family coverage |

## Boundaries

This matrix does not attempt to classify:

- turn topology
- proof obligations by family
- RCA obligations by family
- release-gate coverage completeness
- long-turn continuity stress
- benchmark-like behavioral scorecards

Those now belong to the soak-suite audit and soak design documents.

## Ownership

- runtime behavior controls: `internal/pipeline/guards*.go`
- live behavior runner: `scripts/run-agent-behavior-soak.py`
- release-gate audit: [docs/testing/soak-suite-audit.md](soak-suite-audit.md)
