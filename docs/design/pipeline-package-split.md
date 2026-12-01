# Pipeline package split (KOP-441)

`internal/pipeline` is a god package. It holds 136 non-test files and about 55,700 lines. The
`Pipeline` struct had 42 fields before KOP-441 started. This document names the packages that come
out of `internal/pipeline`, the order of the extractions, and the rules that keep the split from
growing back.

## Rules

1. A sub-package of `internal/pipeline` never imports `internal/pipeline`. A sub-package can import
   a sibling sub-package. `TestPipelineSubpackagesDoNotImportPipeline` in `internal/archfitness`
   enforces this rule.
2. The field counts of `Pipeline` and `pipelineContext` only go down. `TestPipelineFieldCounts`
   fails when a count goes above its ceiling. It also fails when a count goes below its ceiling, so
   each change that removes a field lowers the ceiling in the same commit.
3. One extraction is one commit. Each commit moves files with `git mv`, so `git log --follow` keeps
   the history.
4. An extraction does not change behavior. A behavior change goes in a separate commit.

## Done

| Package | Contents | Effect on `Pipeline` |
|---------|----------|----------------------|
| `pipeline/classify` | The semantic classifiers, the intent classifier and `ClassifyIntentSemanticFirst`. | 4 classifier fields became `classify.Set`. 42 to 39 fields. |
| `pipeline/guards` | The guard chain, the guard registry, `GuardContext`, the hard-safety guards, the guard presets and `precomputeGuardScores`. | 3 guard fields (`guards`, `guardRegistry`, `usePresetGuards`) became `guards.Source`. 39 to 37 fields. |

`guard_retry.go` and `guard_retry_instructions.go` stay in `pipeline`. They drive inference again
after a guard asks for a retry, so they are stage code. `guard_contract.go` also stays, because
only `pipeline` reads it.

## Planned

The table gives the candidates in the planned order. The measure of coupling is the count of
methods on `*Pipeline` and the count of references to `pipelineContext` in the files. A cluster
with zero on both counts can move first. A cluster with methods on `*Pipeline` must first take its
inputs as parameters or through a small interface.

| Order | Package | Files | Lines | `*Pipeline` methods | `pipelineContext` refs |
|-------|---------|-------|-------|---------------------|------------------------|
| 1 | `pipeline/turnpolicy` | `turn_policy*.go` | 1,676 | 0 | 0 |
| 2 | `pipeline/tasksynth` | `task_synthesis*.go` | 784 | 0 | 0 |
| 3 | `pipeline/retrypolicy` | `post_success_retry_policy*.go`, `retry_cost_ceiling.go` | 960 | 0 | 0 |
| 4 | `pipeline/artifacts` | `artifact_expectations*.go` | 673 | 0 | 0 |
| 5 | `pipeline/trace` | `trace*.go` | 523 | 0 | 0 |
| 6 | `pipeline/botcmd` | `bot_commands*.go` | 736 | 0 | 0 |
| 7 | `pipeline/turndiag` | `turn_diagnostics*.go`, `turn_error.go` | 1,705 | 3 | 0 |
| 8 | `pipeline/posturn` | `post_turn*.go` | 1,149 | 15 | 0 |
| 9 | `pipeline/directturn` | `*_direct.go`, `direct_*.go` | 1,438 | 18 | 17 |

Zero on both counts does not prove that a cluster is free of `pipeline` types. A cluster can still
use a type that `pipeline` declares, for example `TurnEnvelopePolicy` or `TaskSynthesis`. In that
case the type moves with the cluster, and `pipeline` imports it. Measure each cluster with
`go build` after the move, not with this table alone.

Expected effect on the structs:

- `turndiag` removes `dr` and `rateLimits` from `pipelineContext`. It can also take
  `balanceProbe` and `modelHistory` from `Pipeline`.
- `botcmd` replaces `botCmds` and the `isBotCommand` flag with one handler value.
- `posturn` and `directturn` do not remove fields directly. They remove the largest groups of
  `*Pipeline` methods, which is the other half of the god-package problem.

## Order constraints

- `turnpolicy` and `tasksynth` come first. `pipelineContext` holds `policy` and `synthesis`, and
  later clusters read both types.
- `posturn` and `directturn` come last. They need the earlier types in leaf packages before their
  methods can leave `*Pipeline`.
- KOP-428 merged ahead of KOP-441 (ruling of 2026-11-28). New topic-detection code goes into the
  package that owns the stage, not into `pipeline`.
