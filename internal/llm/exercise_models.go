// exercise_models.go is the pipeline-mode exercise orchestrator — the
// business logic behind `roboticus models exercise`. CLI commands and the
// `/api/models/exercise` route are thin connectors to this function so
// baselines reflect the same runtime request path.
//
// What lives here: warm-up sequencing, per-model iteration loop,
// per-prompt dispatch, quality scoring, per-intent aggregation,
// cross-model result accumulation.
//
// What lives in the caller (CLI): progress rendering, final report
// formatting, user confirmation, config loading, score flushing via
// admin API, model enumeration from config. Those are connector
// concerns — they change shape between CLI and HTTP surfaces, but the
// orchestration is identical.
//
// This is the v1.0.6 consolidation of the formerly separate
// `models exercise` and `models baseline` commands. They differed only
// in selector (one model vs many) and output shape (single-model
// detail vs cross-model comparison). Both are now one command that
// invokes this orchestrator; display is a thin shell around
// OnPromptFn callbacks and the returned ExerciseReport.

package llm

import (
	"context"
	"io"
	"time"

	"roboticus/internal/hostresources"
	"roboticus/internal/modelstate"
)

type ExerciseOutcomeClass string

const (
	ExerciseOutcomeCleanPass             ExerciseOutcomeClass = "clean_pass"
	ExerciseOutcomeSlowPass              ExerciseOutcomeClass = "slow_pass"
	ExerciseOutcomeProviderTimeout       ExerciseOutcomeClass = "provider_timeout"
	ExerciseOutcomeProviderUnreachable   ExerciseOutcomeClass = "provider_unreachable"
	ExerciseOutcomeModelUnavailable      ExerciseOutcomeClass = "model_unavailable"
	ExerciseOutcomeInvalidRequest        ExerciseOutcomeClass = "invalid_request"
	ExerciseOutcomeAuthenticationFailure ExerciseOutcomeClass = "provider_authentication_failure"
	ExerciseOutcomeCreditExhausted       ExerciseOutcomeClass = "provider_credit_exhausted"
	ExerciseOutcomeCircuitOpen           ExerciseOutcomeClass = "provider_circuit_open"
	ExerciseOutcomeProviderServerError   ExerciseOutcomeClass = "provider_server_error"
	ExerciseOutcomeProviderSelection     ExerciseOutcomeClass = "provider_selection_failure"
	ExerciseOutcomeRunnerFailure         ExerciseOutcomeClass = "runner_failure"
	ExerciseOutcomeTransportError        ExerciseOutcomeClass = "transport_error"
	ExerciseOutcomeValidityAmbiguous     ExerciseOutcomeClass = "validity_ambiguous"
	ExerciseOutcomeEmptyResponse         ExerciseOutcomeClass = "empty_response"
	ExerciseOutcomeQualityGateFailure    ExerciseOutcomeClass = "quality_gate_failure"
	// ExerciseOutcomeCodingToolchainUnavailable means the GRADER lacked the toolchain, so the coding
	// axes could not be evaluated. It is an environment fact, never a model verdict, and it is listed
	// in ledgervocab.ExerciseInfraFailureClasses so it is excluded from the scorecard and cannot reach the
	// router priors. Previously this situation was indistinguishable from a compile failure and was
	// recorded as quality_gate_failure at 0.00 with a rationale asserting the artifact did not
	// compile -- an accusation the model had not earned.
	ExerciseOutcomeCodingToolchainUnavailable ExerciseOutcomeClass = "coding_toolchain_unavailable"
	ExerciseOutcomeResponseRejected           ExerciseOutcomeClass = "response_rejected"

	// Framework-driving and precise provider failures. Before these existed,
	// each fell through to transport_error (or provider_timeout via the latency
	// heuristic) and was excluded from efficacy — which SILENTLY hid the
	// framework's own inability to drive a model behind a "transport hiccup"
	// label (grader defect #6). They stay excluded from the QUALITY mean (a
	// model must not be penalized for a framework guard or a wrong model id),
	// but the accurate class makes them VISIBLE in the degraded rows instead of
	// invisible. A provider that RESPONDED is never transport_error.
	ExerciseOutcomeModelNotFound               ExerciseOutcomeClass = "model_not_found"
	ExerciseOutcomeForcedToolChoiceUnsupported ExerciseOutcomeClass = "forced_tool_choice_unsupported"
	ExerciseOutcomeParseEmptyChoices           ExerciseOutcomeClass = "parse_empty_choices"
	ExerciseOutcomeMaxTurnsExceeded            ExerciseOutcomeClass = "max_turns_exceeded"
)

type ExerciseWarmupMode string

const (
	ExerciseWarmupAuto  ExerciseWarmupMode = "auto"
	ExerciseWarmupSkip  ExerciseWarmupMode = "skip"
	ExerciseWarmupForce ExerciseWarmupMode = "force"
)

// ModelSender is the pluggable transport for dispatching a single
// scored-prompt call against a model. It returns the response content,
// observed latency, optional turn/phase telemetry, and any transport
// error. The concrete implementation decides whether the call goes through
// the pipeline (CLI baseline flow) or directly to the LLM; the orchestrator
// doesn't care.
//
// Implementations MUST honor ctx cancellation. Callers rely on this
// for clean Ctrl-C behavior during long baseline runs.
type ModelSender func(ctx context.Context, model, content string, timeout time.Duration) (PromptDispatch, error)

// ExercisePhaseTimings captures prompt-level latency attribution. It is kept
// deliberately simple: model inference, tool execution, and residual framework
// overhead, plus optional per-stage timings for deeper RCA.
type ExercisePhaseTimings struct {
	TotalMs             int64 `json:"total_ms"`
	ModelInferenceMs    int64 `json:"model_inference_ms"`
	ToolExecutionMs     int64 `json:"tool_execution_ms"`
	FrameworkOverheadMs int64 `json:"framework_overhead_ms"`
	// PrefillMs/PrefillTokens and DecodeMs/DecodeTokens split ModelInferenceMs into the two
	// phases the runtime measures separately, summed over the turn's attempts. Without the
	// split, model inference is one opaque number and no lever can be chosen: a turn that
	// spends 90% of its time evaluating the prompt and one that spends 90% generating need
	// opposite fixes and were indistinguishable here. Zero when the runtime does not report.
	PrefillMs     float64 `json:"prefill_ms,omitempty"`
	PrefillTokens int     `json:"prefill_tokens,omitempty"`
	DecodeMs      float64 `json:"decode_ms,omitempty"`
	DecodeTokens  int     `json:"decode_tokens,omitempty"`
	// DecodeTokensPerSec is the runtime's REPORTED generation rate for the turn's last
	// attempt. Reported, never derived: see Response.DecodeTokensPerSec.
	DecodeTokensPerSec float64 `json:"decode_tokens_per_sec,omitempty"`

	// ContextWindowTokens, ContextWindowSource and InputBudgetTokens are the window the turn was
	// ACTUALLY budgeted against, its provenance ("sidecar", "table", "unknown") and the input
	// budget derived from it, read from the turn's own context_budget_resolved event (KOP-408).
	// A benchmark that does not record the budget it applied cannot be shown to be comparable:
	// a model run on the 8k unknown-window fallback otherwise looks like a model that failed.
	ContextWindowTokens int    `json:"context_window_tokens,omitempty"`
	ContextWindowSource string `json:"context_window_source,omitempty"`
	InputBudgetTokens   int    `json:"input_budget_tokens,omitempty"`

	InferenceAttempts      int              `json:"inference_attempts,omitempty"`
	ToolCallCount          int              `json:"tool_call_count,omitempty"`
	GuardRetryCount        int              `json:"guard_retry_count,omitempty"`
	ReplaySuppressionCount int              `json:"replay_suppression_count,omitempty"`
	StageMs                map[string]int64 `json:"stage_ms,omitempty"`
}

// ToolFault is one tool call the turn's ledger recorded as NOT succeeding, carried verbatim.
//
// It exists because a failed tool call used to reach the benchmark as silence. The refusal text
// and the call's duration were both read out of the ledger and discarded, so a write the sandbox
// refused was indistinguishable from a model that chose to write nothing -- and the framework's
// refusal was scored as the model's quality (Qwen2.5-Coder-7B CODING, 0.76 -> 0.21, 2026-08-04).
//
// Status is the ledger's own value, not a normalized enum: a benchmark that renames the evidence
// on the way out cannot afterwards be used to settle what happened.
type ToolFault struct {
	ToolName   string
	Status     string
	Output     string
	DurationMs int64
}

// PromptDispatch is the transport result for one exercised prompt.
type PromptDispatch struct {
	ResponseText string
	// DecodeTokensPerSec is the generation rate the RUNTIME reported, zero when it did not.
	// Carried rather than recomputed: only the runtime can separate prompt evaluation from
	// generation, and a rate derived from total latency is a different quantity.
	DecodeTokensPerSec float64
	// WrittenArtifact is code the model delivered to disk via a file-writing
	// tool this turn, recovered from the tool_calls ledger. The coding grader
	// falls back to it when the chat response summarizes the work instead of
	// echoing the code (defect #3), so a file-written solution is graded rather
	// than scored ~0.1 as "no artifact found".
	WrittenArtifact string
	// ToolSucceeded is true when the tool_calls ledger recorded a value-bearing
	// tool that succeeded this turn (status=success, non-empty output). It grounds
	// the TOOL_USE grade on real tool INVOCATION rather than chat keywords (defect
	// #5), so a correct tool use the phrasing happens to miss is still credited.
	ToolSucceeded bool
	// SucceededTools lists the bare names of tools that succeeded with non-empty output (#301).
	SucceededTools []string
	// RecallMemoryAllEmpty is true when recall_memory succeeded at least once and
	// every succeeding recall_memory call returned only recall_empty lines (#435).
	RecallMemoryAllEmpty bool
	// ToolAttempted is true when the turn invoked ANY tool, successful or not. Needed to tell a
	// model that confabulated over a FAILED tool from one that never called a tool at all.
	ToolAttempted bool
	// ToolOutput is the concatenated output of the succeeded value-bearing tool
	// calls, for the #14 answer-grounding check: a distinctive token echoed in the
	// answer proves the model USED the result rather than confabulating past it.
	ToolOutput string
	// LedgerConsulted records that the ledger was actually read for this turn.
	LedgerConsulted bool
	// LedgerFault describes a failure to READ the tool ledger for this turn, empty when the read
	// was clean. A missing signal and an absent one grade the same and mean opposite things, so
	// the difference is carried to the grader and stated on the row.
	LedgerFault string
	// ToolFaults are the turn's non-success tool calls. A benchmark cannot attribute a low score
	// to the framework rather than the model without them.
	ToolFaults       []ToolFault
	LatencyMs        int64
	TurnID           string
	PhaseTimings     *ExercisePhaseTimings
	ResponseRejected bool
}

// PromptOutcome is the per-prompt result surfaced to the OnPromptFn
// callback. Carries enough context for the caller to render progress
// lines, update live dashboards, or persist per-prompt audit rows.
// The orchestrator has already categorized the outcome via Passed +
// Quality; callers use those rather than reinterpreting Content/Err.
type PromptOutcome struct {
	PromptIndex     int            // 1-based index within TotalPrompts for this model
	TotalPrompts    int            // iterations × len(ExerciseMatrix)
	Prompt          ExercisePrompt // the prompt that was dispatched
	Model           string
	Iteration       int // 1-based iteration number
	TotalIterations int
	// LatencyMs is whole prompt dispatch latency. ModelLatencyMs is the
	// model-attributable portion used by benchmark scorecards.
	LatencyMs       int64
	ModelLatencyMs  int64
	PromptTimeoutMs int64
	// DecodeTokensPerSec is the model's real GENERATION rate as reported by the runtime that
	// produced the tokens, zero when unreported. This is what "tok/s" means everywhere else,
	// and it is the number a model comparison needs.
	DecodeTokensPerSec float64
	// PrefillMs is the OTHER half of the same measurement: wall time the runtime spent
	// evaluating the prompt before it generated anything. Zero when unreported.
	PrefillMs        float64
	TurnID           string
	Content          string  // response text (empty on err)
	Quality          float64 // measured quality for evaluable rows
	Passed           bool    // true iff response is evaluable and meets the pass-quality floor
	OutcomeClass     ExerciseOutcomeClass
	Err              error // transport error, nil on success
	PhaseTimings     *ExercisePhaseTimings
	ResourceStart    *hostresources.Snapshot
	ResourceEnd      *hostresources.Snapshot
	ModelStateStart  *modelstate.Snapshot
	ModelStateEnd    *modelstate.Snapshot
	ArtifactEvidence *CodingArtifactEvidence
	// GradingReasons is the rubric's own account of the score: which expectation
	// was met, which was missed, and what each was worth. A row shows this instead
	// of the model's prose when it fails, because the question a failure raises is
	// why it failed, and 80 truncated characters of response never answered it.
	GradingReasons []string
	// LedgerFault marks a row whose tool signals could not be READ. It is not a deduction: it
	// says the grade, whatever it is, rests on less evidence than it should. That is worth
	// stating even on a row that scored top marks, where a rationale is otherwise suppressed.
	LedgerFault string
	// ToolFaults are this row's non-success tool calls. Distinct from LedgerFault: that says the
	// evidence could not be read, this says the evidence was read and records a tool that failed.
	// Both bear on whether a low score belongs to the model or to the framework around it.
	ToolFaults []ToolFault
	// FrameworkFault is set when some of those faults were the FRAMEWORK refusing rather than the
	// model calling a tool badly. Non-empty means this row's score may not measure the model.
	FrameworkFault string
}

// OnPromptFn is invoked once per scored prompt AFTER the call
// returns (success, timeout, or error). Callers use this for
// streaming a result trailer onto the prefix line the orchestrator
// already printed. Pass nil if no per-prompt callback is needed —
// the orchestrator is silent by default (beyond the prefix print).
type OnPromptFn func(o PromptOutcome)

// OnPromptHeaderFn is invoked once per model after warm-up and before the first
// scored prompt row. It lets presentation surfaces render table headers without
// moving scored-loop timing knowledge out of the exercise orchestrator.
type OnPromptHeaderFn func(totalPrompts int)

// ExerciseRequest bundles the parameters for one end-to-end exercise
// run against N models. All dispatch-shaped fields are pluggable so
// the orchestrator can be reused across CLI, HTTP, and future runtime
// callers without duplicating the iteration loop.
type ExerciseRequest struct {
	// Models is the list of model identifiers to exercise. Order is
	// preserved in the returned report. Must be non-empty.
	Models []string

	// IntentFilter optionally narrows the canonical ExerciseMatrix to a single
	// intent class. The exercise factory owns this filtering so connectors do
	// not drift into ad hoc prompt subsets.
	IntentFilter *IntentClass

	// PromptFilter optionally narrows the canonical ExerciseMatrix to one exact
	// row in the form INTENT:Cn, for RCA-grade scope diagnosis.
	PromptFilter string

	// PromptFilters optionally narrows the canonical ExerciseMatrix to multiple
	// exact INTENT:Cn rows. This is used for resumable baselines where completed
	// rows should be skipped without skipping the whole model.
	PromptFilters []string

	// Iterations is the number of passes each model makes through
	// ExerciseMatrix. Values < 1 are coerced to 1.
	Iterations int

	// SendPrompt is the transport for scored prompts. Required.
	SendPrompt ModelSender

	// SendWarmup is the transport for warm-up calls. Usually the
	// same underlying layer as SendPrompt but with a WarmupSender
	// signature (it receives a fixed prompt — WarmupPrompt). Required.
	SendWarmup WarmupSender

	// OnPrompt, if non-nil, is invoked for each scored prompt AFTER
	// the call returns. The orchestrator has already printed a
	// "[N/M] INTENT:Cx ... " prefix with spinner to req.Progress
	// before the call dispatched, so typical OnPrompt implementations
	// just print the result trailer (pass/fail + quality + latency)
	// ending with a newline. Callers that only need the final
	// report can leave this nil.
	OnPrompt OnPromptFn

	// OnPromptHeader, if non-nil, is invoked after warm-up and before scored
	// prompt rows begin. Callers use this for human table headers; it has no
	// effect on scoring, dispatch, or aggregation.
	OnPromptHeader OnPromptHeaderFn

	// Progress receives warm-up progress lines from RunWarmupStage.
	// Nil is treated as io.Discard. Independent from OnPrompt
	// because warm-up is a pre-scoring phase, not a scored prompt.
	Progress io.Writer

	// WarmupMode controls whether local warm-up is applied. Empty means auto:
	// local models warm, cloud models skip. Skip bypasses warm-up even for
	// local models; force warms every model.
	WarmupMode ExerciseWarmupMode

	// SampleModelState captures provider/model runtime state for the exact model
	// under test. It is optional but strongly recommended for benchmarks so
	// empty/failed rows can be attributed to real model readiness instead of
	// guessed after the fact.
	SampleModelState func(ctx context.Context, model string) *modelstate.Snapshot

	// IsLocal reports whether a model is local-hosted (and thus
	// should go through warm-up). Required — implementations read
	// config or router metadata to answer.
	IsLocal func(model string) bool

	// ModelTimeout returns the per-call timeout for a model.
	// Required. The warm-up cold-call gets 2× this value.
	ModelTimeout func(model string) time.Duration

	// UnreachableLocalProviders optionally carries run-scope local-provider
	// failure state across repeated ExerciseModels calls. CLI callers exercise
	// one model per resumable plan, so provider health cannot be inferred from
	// a single call-local map.
	UnreachableLocalProviders map[string]struct{}
}

// ModelExerciseResult is the per-model outcome of an ExerciseModels run.
// Carries the warm-up telemetry (separate from scored averages by
// design — see warmup_stage.go) alongside the aggregated scored data.
type ModelExerciseResult struct {
	Model      string
	Skipped    bool
	SkipReason string

	// Warmup is the two-call warm-up stage outcome. Zero-valued
	// when the model was cloud-hosted (Skipped=true) or when the
	// caller passed isLocal=false.
	Warmup WarmupStageResult

	// Scored prompt aggregate counters.
	Pass, Fail int
	AvgQuality float64

	// Per-intent breakdown. IntentQuality values are already-averaged
	// over the model's iterations × matrix-entries-for-that-intent.
	IntentQuality        map[string]float64
	IntentAttempts       map[string]int
	IntentEfficacyCounts map[string]int
	Latencies            map[string][]int64 // intent → model-attributable observations, in ms
	PhaseLatencies       map[string][]int64 // phase key → every observation, in ms
}

// ExerciseReport is the final aggregated outcome of an ExerciseModels
// call, one result per input model. Order matches ExerciseRequest.Models.
type ExerciseReport struct {
	Models []ModelExerciseResult
}
