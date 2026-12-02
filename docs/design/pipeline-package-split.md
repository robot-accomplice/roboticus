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
3. One extraction is one commit. A commit that moves whole files uses `git mv`, so
   `git log --follow` keeps the history. A commit that moves functions out of a mixed file puts
   them in a file with the same base name in the new package, so `git log -S` finds the history.
4. An extraction does not change behavior. A behavior change goes in a separate commit.

## Done

| Package | Contents | Effect on `Pipeline` |
|---------|----------|----------------------|
| `pipeline/classify` | The semantic classifiers, the intent classifier and `ClassifyIntentSemanticFirst`. | 4 classifier fields became `classify.Set`. 42 to 39 fields. |
| `pipeline/guards` | The guard chain, the guard registry, `GuardContext`, the hard-safety guards, the guard presets and `precomputeGuardScores`. | 3 guard fields (`guards`, `guardRegistry`, `usePresetGuards`) became `guards.Source`. 39 to 37 fields. |
| `pipeline/turntext` | The turn-text predicates: the intent lexicon (`ContainsAnyMarker`), the inspection path parser and 44 `looksLike*` and helper functions from 15 files. The package declares no types. | No field change. It removes the shared base that `turnpolicy`, `tasksynth` and `artifacts` all call. |
| `pipeline/artifacts` | The artifact contract of a turn: `ExpectedArtifactSpec`, `ArtifactPromptContract`, the prompt parsers, the artifact-write predicates and the comparison of written artifacts and claims against the contract. The 3 `artifact_expectations*.go` files moved whole. `looksLikeArtifactWriteTurn` moved out of `text_predicates.go`. | No field change. It removes the artifact types that `tasksynth` and `turnpolicy` call. |
| `pipeline/tasksynth` | Task synthesis: `TaskSynthesis`, `SynthesizeTaskState`, the planned-action names, the retrieval decision and `DecideRetrievalStrategy`. The 3 `task_synthesis*.go` files moved whole, less the action gate. | No field change. It removes `TaskSynthesis`, which `turnpolicy` and the later clusters read. |
| `pipeline/perception` | The perception artifact of a turn: `PerceptionArtifact`, `SourceOfTruth`, `BuildPerception` and `BuildPerceptionClassified`. `perception.go` moved whole. `verificationRequiresFreshness` moved out of `text_predicates.go`. | No field change. It removes `PerceptionArtifact`, which `turnpolicy` reads. |
| `pipeline/turnpolicy` | The turn envelope policy: `TurnEnvelopePolicy`, `DeriveTurnEnvelopePolicy`, `DeriveTurnEnvelopePolicyClassified`, the tool profiles, the turn weights and `DefaultTokenBudget`. The 5 `turn_policy*.go` production files moved whole, less `turn_policy_filter.go`. | No field change. It removes the policy type that `pipelineContext` holds and the later clusters read. |
| `pipeline/retrypolicy` | The post-success retry policy: `ExecutionProgress`, `RetryDisposition`, `DecideGuardRetryAfterProgress`, `GuardExhaustionMustFailClosed`, the outcome recovery and the projections of web-read, scheduler and reply-only-literal evidence. The 6 `post_success_retry_policy*.go` files moved whole. `RequestedActionClass`, `RequestedActionClasses` and 5 retry-only predicates moved out of `text_predicates.go`. `FormatWebEvidenceAttribution` and its prefix moved out of `projection_passthrough_guard.go`. | No field change. It removes the retry decision that the guard-retry loop and the inference stage call. |
| `pipeline/trace` | The trace recorder of a turn: `TraceRecorder`, `TraceSpan`, `PipelineTrace`, the `TraceNS*` namespaces and the `Annotate*Trace` helpers. The 4 `trace*.go` files moved whole. `TraceRecorder.Start` is new, because the inference stage read the unexported start time. | No field change. It removes the recorder type that `pipelineContext` holds and every stage writes to. |
| `pipeline/botcmd` | The in-chat slash commands: `BotCommandHandler`, `CommandFunc`, the `/status`, `/model`, `/breaker`, `/memory` and `/clear` handlers, and the cron status counts. The 2 `bot_commands*.go` files and `cron_status.go` moved whole. `Reply` is new: a command returns only a session ID and text, and `pipeline.Outcome` has unexported fields, so it cannot move. `SetEmbeddings` is new, because the pipeline set the unexported `embeddings` field. | No field change. `botCmds` now holds a `*botcmd.BotCommandHandler`. |
| `pipeline/turndiag` | The turn diagnostics: `TurnDiagnosticsRecorder`, `TurnDiagnosticSummary`, `TurnDiagnosticEvent`, `TurnError`, `TurnIdentity`, the status rules, the reconciliation, the rate-limit fold and the retry cost ceiling. The 9 `turn_diagnostics*.go` production files, `turn_error.go` and `retry_cost_ceiling.go` moved whole. `Sink` is new: it holds the store, the flush timeout and the balance probe. Its `Flush` and `AppendEvent` methods replace 2 of the 3 `*Pipeline` methods, and the third became the function `foldRateLimitObservation`. The status constants (`StatusRunning`, `StatusOK`, `StatusDegraded`, `StatusError`, `StatusWarning`), `NeedsDerivedNarrative`, `DiagnosticFinalRoute`, `AnnotateTurnError`, `GuardRetryDecisionWithCostCeiling`, `BoolToInt` and `DiagnosticToInt` are now exported, because the stages call them. | No field change. `dr` and `rateLimits` stay in `pipelineContext`. Only their types moved. `balanceProbe` stays in `Pipeline`, and `diagSink` copies it into each `Sink`. |
| `pipeline/posturn` | The post-turn memory writers: `Ingest`, the chunker, the executive growth, the procedure promotion, the reflection, the quality gate, the tool facts and the unresolved-question filter. The 5 `post_turn*.go` files, `quality_gate.go`, `tool_facts.go` and `unresolved_question_filter.go` moved whole. `ExecutiveContext` and the verification helpers moved out of `executive_subgoals.go`. `Ingestor` is new: it holds the store, the background worker, the error bus, the embedding client, the diagnostics sink and 2 function fields (`ExecutiveContext` and `Checkpoint`). The 15 `*Pipeline` methods became methods on `Ingestor`. `Ingest`, `DispatchToObservers`, `ReflectOnTurn`, `GrowExecutiveState`, `PromoteProcedureToWorkflow`, `TruncatePreview` and `TurnUnsafeToIngest` are now exported, because `pipeline` or its tests call them. | No field change. It removes 15 methods from `*Pipeline`. |

`turn_policy_filter.go` stays in `pipeline`. It applies the policy to the tool surface through the
pipeline tool pruner, so `applyToolPolicy` and `applyPersonaToolPolicy` are now functions in that
file, not methods on `TurnEnvelopePolicy`. `AlwaysIncluder` stays there too.

`retry_cost_ceiling.go` moved with `turndiag`, not with `retrypolicy`, because it declares a
method on `TurnDiagnosticsRecorder`. The retry policy shares 3 quoting helpers (`PromptDirectiveIsUntrusted`,
`OffsetInQuotedSpan` and `ReplyOnlyLiteralRe`) with the output-contract code in `pipeline`, and 2
HTML helpers (`ContainsHTMLMarkup` and `StripHTML`) with the direct stages. These 5 helpers moved
to `turntext`, so that both packages call one copy.

`guard_retry.go` and `guard_retry_instructions.go` stay in `pipeline`. They drive inference again
after a guard asks for a retry, so they are stage code. `guard_contract.go` also stays, because
only `pipeline` reads it.

The test of `annotateSelectedToolSurfaceForRCA` stays in `pipeline`, in `trace_test.go`, because that function is in `pipeline_stages_envelope.go` and reads the pipeline `Session`. In `pipeline`, local variables named `trace` are now `pt`, so that they do not hide the package name.

`TestCmdStatus_TellsTheTruth` stays in `pipeline`, in `bot_commands_status_test.go`, because it writes the turn diagnostics row through the pipeline and reads it back through `/status`. The `isBotCommand` flag stays in `pipelineContext`: stage 1 sets it from the input and the config, and it is a decision about the turn, not about the handler.

`diagnostics_sink.go` in `pipeline` holds `diagSink`, `storeTurnDiagnostics` and `appendTurnDiagnosticEvent`. They wrap `turndiag.Sink`. `diagSink` builds the `Sink` on each call, so a test that sets `store` or `balanceProbe` on a `Pipeline` sees the change. `turn_error_test.go` stays in `pipeline`, because it drives a real `Pipeline`. The 2 full-turn tests that read the persisted diagnostics row (`TestPipelineRun_PersistsTaskSynthesisDecisionFacts` and `TestPipelineRun_PersistsAppliedLearningRetrievalPlanEvent`) stay in `pipeline`, in `pipeline_run_diagnostics_test.go`, for the same reason.

`posturn_ingestor.go` in `pipeline` holds `postTurn` and the `PostTurnIngest` wrapper. `postTurn` builds the `Ingestor` on each call, like `diagSink`. `Ingest` reads the `Ingestor` in a background closure, so the closure sees the fields as they were when `PostTurnIngest` was called. Before the move, the closure read the live `Pipeline` fields. Nothing sets these fields after construction, so the behavior is the same. `buildExecutiveContext` and `verificationSubgoals` stay in `pipeline`, because they read the pipeline `Session` and the turn-text helpers that the stages share. `maybeCheckpoint` stays too, because it reads the checkpoint policy on `Pipeline`. The `Ingestor` gets both through its function fields. The tests of `GrowExecutiveState`, `ReflectOnTurn`, `PostTurnIngest` and the observer dispatch stay in `pipeline`, because they drive a real `Pipeline`. The orphaned `appendTurnDiagnosticEvent` wrapper is removed.

Two side moves go with `posturn`. `ParseInferenceParams` and `InferenceParams` moved to `trace`, and the framework-scaffold output filter moved to `turntext` as `SanitizeFrameworkMemoryScaffold`, because both `posturn` and the stages call them. `truncate` moved to `turntext` as `Truncate` for the same reason.

The action gate (`ActionGateDecision` and `MapPlannedAction`) stays in `pipeline`, in
`action_gate.go`. It reads `DecompositionResult`, and the decomposition stage owns that type. The
turn-classification test fixtures moved to `pipeline/classify/classifytest`, so that `pipeline`
and its sub-packages share one copy. Production code does not import that package.

## Planned

The table gives the candidates in the planned order. The two count columns show the methods on
`*Pipeline` and the references to `pipelineContext` in the files. A cluster with methods on
`*Pipeline` must first take its inputs as parameters or through a small interface.

| Order | Package | Files | Lines | `*Pipeline` methods | `pipelineContext` refs |
|-------|---------|-------|-------|---------------------|------------------------|
| 1 | `pipeline/directturn` | `*_direct.go`, `direct_*.go` | 1,435 | 18 | 17 |

Zero on both counts does not make a cluster a leaf. The first plan put `turnpolicy` first because
both counts are zero. A trial move showed that `turnpolicy` calls more than 20 predicates and
4 types (`TaskSynthesis`, `ToolPruner`, `Session`, `PerceptionArtifact`) that other files in
`pipeline` declare. Measure each cluster before the move: compute the closure of the names it
calls, then confirm with `go build -gcflags=-e` after a trial move.

Expected effect on the structs:

- `directturn` does not remove fields directly. Like `posturn`, it removes a large group of
  `*Pipeline` methods, which is the other half of the god-package problem.

## Order constraints

- `turnpolicy` comes before the later clusters. `pipelineContext` holds `policy` and
  `synthesis`, and the later clusters read both types.
- `posturn` and `directturn` come last. They need the earlier types in leaf packages before their
  methods can leave `*Pipeline`.
- KOP-428 merged ahead of KOP-441 (ruling of 2026-11-28). New topic-detection code goes into the
  package that owns the stage, not into `pipeline`.
