package core

import (
	"context"
	"time"
)

type ctxKey int

const (
	ctxKeyModelOverride ctxKey = iota
	ctxKeySessionID
	ctxKeyTurnID
	ctxKeyChannelLabel
	ctxKeyNoEscalate
	ctxKeyModelCallTimeout
	ctxKeyRequestID
	ctxKeyLLMCaller
	ctxKeyDBWriter
	ctxKeyMemoryIngestDisabled
)

// WithDBWriter tags the context with the subsystem driving a DB write (e.g.
// "diagnostics", "hygiene", "pipeline_persist", "memory_consolidation",
// "agency", "treasury"). The db Store accumulates per-writer write count and
// total lock-hold at its single serialized writer, so an RCA can name which
// subsystem is monopolizing the writer (Rule 14) — the volume-domination the
// per-statement slow-hold log cannot see. An UNTAGGED writer accrues under
// "untagged" rather than being lost.
func WithDBWriter(ctx context.Context, writer string) context.Context {
	return context.WithValue(ctx, ctxKeyDBWriter, writer)
}

// DBWriterFromCtx returns the tagged DB writer, or "" when untagged.
func DBWriterFromCtx(ctx context.Context) string {
	if v, ok := ctx.Value(ctxKeyDBWriter).(string); ok {
		return v
	}
	return ""
}

// DB writer tags for WithDBWriter. Centralized so the tag sites and the db-layer
// write-fairness classification reference the SAME identifier — a literal typo at
// either end would silently misclassify a subsystem (e.g. a background loop treated
// as critical and never yielding the serialized writer), which the compiler cannot
// catch on bare string literals.
const (
	// DBWriterPipelinePersist tags the inference/request persistence path. It is a
	// CRITICAL writer (never yields): the user is waiting on it.
	DBWriterPipelinePersist = "pipeline_persist"
	// DBWriterDiagnostics tags the turn-diagnostics writer — the high-VOLUME
	// background writer (many fast writes) behind the 2026-06-26 startup stall.
	DBWriterDiagnostics = "diagnostics"
	// DBWriterHygiene tags the mechanic/hygiene maintenance writer (background loop).
	DBWriterHygiene = "hygiene"
	// DBWriterAppAutonomy tags the app-autonomy mode writer: the operator sets or revokes the
	// autonomy mode for one (app, action). It is rare and operator-driven, so it YIELDS like a
	// background loop. It is a separate tag from hygiene because the per-subsystem accounting
	// exists to NAME the subsystem holding the writer, and an operator action is not the
	// mechanic loop. The per-turn outcome and shadow rows are untagged, so they stay critical.
	DBWriterAppAutonomy = "app_autonomy"
	// DBWriterMemoryConsolidation tags the memory-consolidation writer (background loop).
	DBWriterMemoryConsolidation = "memory_consolidation"
	// DBWriterAgency tags the autonomous agency-evaluation writer (background loop).
	DBWriterAgency = "agency"
	// DBWriterTreasury tags the treasury-refresh state writer (background loop).
	DBWriterTreasury = "treasury"
	// DBWriterApprovalReconciler tags the periodic yield-resume approval reconciler
	// (overdue-approval expiry and resume-claim writes). Resumed turns re-tag as
	// DBWriterPipelinePersist when they enter the pipeline.
	DBWriterApprovalReconciler = "approval_reconciler"
	// DBWriterInferenceCost tags the async post-attempt inference_costs writer
	// running off the response path on llm.Service's background worker.
	DBWriterInferenceCost = "inference_cost"
	// DBWriterHeartbeat tags the periodic distributed heartbeat result recorder.
	DBWriterHeartbeat = "heartbeat"
)

// LLMCallerPipeline tags the turn's own inference. It is the only caller inside
// a turn: every other tagged caller runs off the response path.
const LLMCallerPipeline = "pipeline"

// WithLLMCaller tags the context with the subsystem driving an LLM call (e.g.
// "pipeline", "turn_analysis", "model_exerciser", "warmup"). It exists for
// RCA (Rule 14): when inference fails, the service logs which subsystem drove
// it, and an UNTAGGED caller is flagged so a background driver firing inference
// directly (bypassing the pipeline logger) can be identified instead of guessed.
func WithLLMCaller(ctx context.Context, caller string) context.Context {
	return context.WithValue(ctx, ctxKeyLLMCaller, caller)
}

// LLMCallerFromCtx returns the tagged LLM caller, or "" when untagged.
func LLMCallerFromCtx(ctx context.Context) string {
	if v, ok := ctx.Value(ctxKeyLLMCaller).(string); ok {
		return v
	}
	return ""
}

// WithRequestID attaches a request/correlation ID to the context. The HTTP
// gateway bridges chi's per-request ID into this key (chi's own ID lives under
// a private key only chi middleware can read) so the whole stack — and
// LogCtx — can stamp request_id on log lines without importing chi.
func WithRequestID(ctx context.Context, requestID string) context.Context {
	return context.WithValue(ctx, ctxKeyRequestID, requestID)
}

// RequestIDFromCtx extracts the request/correlation ID from the context (if set).
func RequestIDFromCtx(ctx context.Context) string {
	if v, ok := ctx.Value(ctxKeyRequestID).(string); ok {
		return v
	}
	return ""
}

// WithModelOverride attaches a model override to the context.
// The LLM service reads this to force a specific model, bypassing the router.
func WithModelOverride(ctx context.Context, model string) context.Context {
	return context.WithValue(ctx, ctxKeyModelOverride, model)
}

// ModelOverrideFromCtx extracts the model override from the context (if set).
func ModelOverrideFromCtx(ctx context.Context) string {
	if v, ok := ctx.Value(ctxKeyModelOverride).(string); ok {
		return v
	}
	return ""
}

// WithSessionID attaches a session ID to the context for per-session tracking.
func WithSessionID(ctx context.Context, sessionID string) context.Context {
	return context.WithValue(ctx, ctxKeySessionID, sessionID)
}

// SessionIDFromCtx extracts the session ID from the context (if set).
func SessionIDFromCtx(ctx context.Context) string {
	if v, ok := ctx.Value(ctxKeySessionID).(string); ok {
		return v
	}
	return ""
}

// WithTurnID attaches a turn ID to the context for per-turn observability.
func WithTurnID(ctx context.Context, turnID string) context.Context {
	return context.WithValue(ctx, ctxKeyTurnID, turnID)
}

// TurnIDFromCtx extracts the turn ID from the context (if set).
func TurnIDFromCtx(ctx context.Context) string {
	if v, ok := ctx.Value(ctxKeyTurnID).(string); ok {
		return v
	}
	return ""
}

// WithChannelLabel attaches the channel label to the context for routing/event persistence.
func WithChannelLabel(ctx context.Context, channel string) context.Context {
	return context.WithValue(ctx, ctxKeyChannelLabel, channel)
}

// ChannelLabelFromCtx extracts the channel label from the context (if set).
func ChannelLabelFromCtx(ctx context.Context) string {
	if v, ok := ctx.Value(ctxKeyChannelLabel).(string); ok {
		return v
	}
	return ""
}

// WithNoEscalate marks the request context as a no-escalate/no-fallback path.
func WithNoEscalate(ctx context.Context) context.Context {
	return context.WithValue(ctx, ctxKeyNoEscalate, true)
}

// NoEscalateFromCtx reports whether the context carries no-escalate semantics.
func NoEscalateFromCtx(ctx context.Context) bool {
	if v, ok := ctx.Value(ctxKeyNoEscalate).(bool); ok {
		return v
	}
	return false
}

// WithModelCallTimeout attaches the per-inference-call model/provider timeout
// to the context. This is intentionally distinct from any whole-turn deadline.
func WithModelCallTimeout(ctx context.Context, timeout time.Duration) context.Context {
	if timeout <= 0 {
		return ctx
	}
	return context.WithValue(ctx, ctxKeyModelCallTimeout, timeout)
}

// ModelCallTimeoutFromCtx extracts the per-inference-call timeout, if present.
func ModelCallTimeoutFromCtx(ctx context.Context) time.Duration {
	if v, ok := ctx.Value(ctxKeyModelCallTimeout).(time.Duration); ok {
		return v
	}
	return 0
}

// WithMemoryIngestDisabled marks the context so intermediate loop steps do not
// write turn memories into durable storage (used when PostTurnIngest is false, #325).
func WithMemoryIngestDisabled(ctx context.Context) context.Context {
	return context.WithValue(ctx, ctxKeyMemoryIngestDisabled, true)
}

// MemoryIngestDisabledFromCtx reports whether durable memory ingestion is
// disabled for this turn (#325).
func MemoryIngestDisabledFromCtx(ctx context.Context) bool {
	if v, ok := ctx.Value(ctxKeyMemoryIngestDisabled).(bool); ok {
		return v
	}
	return false
}

// TurnProgressFunc receives optional, model-authored intermediate status text
// emitted alongside tool calls on long multi-step turns (#441).
type TurnProgressFunc func(ctx context.Context, step int, text string)

type turnProgressKey struct{}

// WithTurnProgress attaches an intermediate progress callback to ctx.
func WithTurnProgress(ctx context.Context, fn TurnProgressFunc) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, turnProgressKey{}, fn)
}

// TurnProgressFromContext returns the progress callback on ctx, or nil.
func TurnProgressFromContext(ctx context.Context) TurnProgressFunc {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(turnProgressKey{}).(TurnProgressFunc)
	return fn
}

type maxReactTurnsKey struct{}

// WithMaxReactTurns attaches a per-turn ReAct iteration ceiling to ctx (e.g. agency.max_execution_turns).
// Only positive values narrow the loop's MaxTurns.
func WithMaxReactTurns(ctx context.Context, maxTurns int) context.Context {
	if maxTurns <= 0 {
		return ctx
	}
	return context.WithValue(ctx, maxReactTurnsKey{}, maxTurns)
}

// MaxReactTurnsFromCtx returns the per-turn ReAct iteration ceiling attached to ctx, or 0.
func MaxReactTurnsFromCtx(ctx context.Context) int {
	if ctx == nil {
		return 0
	}
	n, _ := ctx.Value(maxReactTurnsKey{}).(int)
	return n
}

type forceNoReasoningKey struct{}

// WithForceNoReasoning marks ctx so local hybrid-reasoning models run with NoReasoning=true
// (e.g. read-only autonomous agency turns when agency.read_only_no_reasoning is enabled).
func WithForceNoReasoning(ctx context.Context) context.Context {
	return context.WithValue(ctx, forceNoReasoningKey{}, true)
}

// ForceNoReasoningFromCtx reports whether ctx requires NoReasoning=true on local models.
func ForceNoReasoningFromCtx(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(forceNoReasoningKey{}).(bool)
	return v
}

type textDeltaCallbackKey struct{}

// WithTextDeltaCallback attaches a live token-delta observer to ctx so local
// streaming completions can forward spoken text chunks (e.g. to sentence-streaming
// TTS on listen turns) without bypassing tool execution or post-turn finalization.
func WithTextDeltaCallback(ctx context.Context, fn func(delta string)) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, textDeltaCallbackKey{}, fn)
}

// TextDeltaCallbackFromCtx returns the text-delta observer attached to ctx, if any.
func TextDeltaCallbackFromCtx(ctx context.Context) func(delta string) {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(textDeltaCallbackKey{}).(func(string))
	return fn
}
