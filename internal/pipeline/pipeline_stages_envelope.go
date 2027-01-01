// Code organization: part of package pipeline, split from pipeline_stages.go (~500-line cap).
package pipeline

import (
	"context"
	"math"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/pipeline/turnpolicy"

	"github.com/rs/zerolog/log"
)

func modelIdentityFromInferenceTrace(tr *trace.TraceRecorder, fallback string) string {
	for _, key := range []string{
		trace.TraceNSInference + ".routing.winner",
		trace.TraceNSInference + ".model",
	} {
		if v := traceStringMetadata(tr, key); v != "" {
			return v
		}
	}
	return strings.TrimSpace(fallback)
}

func traceStringMetadata(tr *trace.TraceRecorder, key string) string {
	if tr == nil {
		return ""
	}
	v, _ := tr.MetadataValue(key).(string)
	return strings.TrimSpace(v)
}

func annotateSelectedToolSurfaceForRCA(tr *trace.TraceRecorder, session *Session) {
	if tr == nil || session == nil {
		return
	}
	selected := session.SelectedToolDefs()
	names := make([]string, 0, len(selected))
	for _, def := range selected {
		name := strings.TrimSpace(def.Function.Name)
		if name != "" {
			names = append(names, name)
		}
	}
	tr.Annotate(trace.TraceNSInference+".routing.request_tool_count", len(selected))
	tr.Annotate(trace.TraceNSInference+".routing.selected_tool_count", len(selected))
	tr.Annotate(trace.TraceNSInference+".routing.selected_tools", names)
	tr.Annotate(trace.TraceNSInference+".routing.tool_count_source", "session.selected_tool_defs")
}

func concreteDiagnosticsRecorderFromContext(ctx context.Context) *turndiag.TurnDiagnosticsRecorder {
	if ctx == nil {
		return nil
	}
	v := ctx.Value(diagnosticsRecorderKey{})
	if v == nil {
		return nil
	}
	dr, _ := v.(*turndiag.TurnDiagnosticsRecorder)
	return dr
}

type diagnosticsRecorderKey struct{}

func WithDiagnosticsRecorder(ctx context.Context, dr *turndiag.TurnDiagnosticsRecorder) context.Context {
	if dr == nil {
		return ctx
	}
	return context.WithValue(ctx, diagnosticsRecorderKey{}, dr)
}

type turnEnvelopePolicyKey struct{}

func WithTurnEnvelopePolicy(ctx context.Context, policy turnpolicy.TurnEnvelopePolicy) context.Context {
	return context.WithValue(ctx, turnEnvelopePolicyKey{}, policy)
}

func turnEnvelopePolicyFromContext(ctx context.Context) turnpolicy.TurnEnvelopePolicy {
	if ctx == nil {
		return turnpolicy.TurnEnvelopePolicy{}
	}
	v := ctx.Value(turnEnvelopePolicyKey{})
	if v == nil {
		return turnpolicy.TurnEnvelopePolicy{}
	}
	policy, _ := v.(turnpolicy.TurnEnvelopePolicy)
	return policy
}

// widenEnvelopeForToolNotSelected widens the turn envelope when the agent loop
// signaled that a REAL registered tool was blocked tool_not_selected on a
// per-turn lightweight surface (the GENERAL case of agent-tool-use-consistency).
// The model deliberately reached for a registered tool the embedding pruner
// dropped; that is the design's "first pass proved the light surface
// insufficient" signal the Expanded() valve exists for. It widens via
// Expanded().applyToolPolicy and records a Rule-14 event so an RCA can see the
// widen trigger. Returns false (no widen) for non-light / non-expandable
// envelopes — a full surface already exposes the tool, so there is nothing to
// widen.
func (p *Pipeline) widenEnvelopeForToolNotSelected(ctx context.Context, session *Session, policy turnpolicy.TurnEnvelopePolicy, dr *turndiag.TurnDiagnosticsRecorder) bool {
	// Fire for any NARROW per-turn surface (a light budget OR a focused admission
	// list / tool cap), not only the light band: a focused envelope can withhold a
	// real registered tool the model needs just as a light budget can, and the model
	// must not stay hard-blocked for the whole turn. A full default surface already
	// exposes every tool, so there is nothing to widen.
	if session == nil || !policy.AllowRetryExpansion || !policy.AllowsToolSurfaceWiden() {
		return false
	}
	blockedTools := append([]string(nil), session.OffSurfaceRealToolBlockedTools()...)
	if !session.ConsumeOffSurfaceRealToolBlocked() {
		return false
	}
	expanded := policy.Expanded()
	if _, err := applyToolPolicy(ctx, expanded, session, p.pruner); err != nil {
		log.Debug().Err(err).Str("session", session.ID).Msg("tool-not-selected envelope expansion tool policy failed")
	}
	if dr != nil {
		dr.RecordEvent("turn_envelope_widened_for_tool_not_selected", "ok",
			"turn envelope widened after a real tool was blocked off-surface",
			"The model deliberately called a real registered tool the lightweight per-turn surface had pruned, so the turn was retried on the full tool surface instead of leaving the model hard-blocked. The lightweight band is a per-turn budget, not a capability boundary.",
			map[string]any{
				"contract_class":   "tool_not_selected_real_tool",
				"blocked_tools":    blockedTools,
				"from_weight":      string(policy.Weight),
				"to_weight":        string(expanded.Weight),
				"envelope_widened": true,
			},
		)
		p.storeTurnDiagnostics(ctx, dr)
	}
	return true
}

func latestUserMessageContentForPipeline(session *Session) string {
	if session == nil {
		return ""
	}
	msgs := session.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return msgs[i].Content
		}
	}
	return ""
}

func approximateSessionTokens(session *Session) int {
	if session == nil {
		return 0
	}
	totalChars := 0
	for _, m := range session.Messages() {
		totalChars += len(m.Content)
	}
	return int(math.Ceil(float64(totalChars) / 4.0))
}

// toolSchemaTokens estimates the tokens the hydrated tool definitions contribute
// to the assembled prompt. The chat template renders every selected tool's full
// JSON schema (name + description + parameters) inline into the system block, so on
// a tool-heavy turn this tool preamble — NOT the conversation — is the dominant
// term and the usual driver of a context-window overflow. Estimated with the same
// chars/4 heuristic as approximateSessionTokens so the two are additive.
func toolSchemaTokens(tools []llm.ToolDef) int {
	chars := 0
	for _, t := range tools {
		chars += len(t.Function.Name) + len(t.Function.Description) + len(t.Function.Parameters)
	}
	return int(math.Ceil(float64(chars) / 4.0))
}

// Context-pressure thresholds. The ratio pair is used when the serving route's window is known;
// the absolute pair is the fallback for an unknown window, and the tool counts are the secondary
// signal in both cases. Named, because a bare 8000 in a switch says nothing about which window it
// was ever meant to describe (Rule 3).
const (
	contextPressureHighRatio   = 0.75
	contextPressureMediumRatio = 0.50

	contextPressureHighTokens   = 8000
	contextPressureMediumTokens = 5000

	contextPressureHighTools   = 15
	contextPressureMediumTools = 8
)

// classifyContextPressure rates how close the assembled prompt is to the serving route's limit.
//
// `tokens` is the assembled-input estimate — conversation messages PLUS the hydrated tool-schema
// preamble — not messages alone: the tool preamble is often the dominant term, so a messages-only
// figure is blind to exactly the turns that overflow. `tools` is the hydrated tool COUNT, kept as
// a secondary signal. `window` is the resolved context window of the route this turn will be
// served by, or 0 when it is unknown.
//
// With a known window the rating is a FRACTION of that window. The absolute thresholds it
// replaces were window-blind: 8000 tokens is 49% of a 16384-token local host and 4% of a
// 200000-token cloud route, and calling both of those the same "high" describes neither.
//
// KOP-201, measured, and stated plainly because the handover claimed more: this function did NOT
// mask the 549666-token overflow on turn 0b059fbf0e0c43c7ba909d0075e5bf5e. That turn assembled
// 956 tokens, so "low" was the correct rating for what this function is given, and a
// window-relative rating would also have said "low". The overflow came from a later attempt in
// the same turn, and the record for that lives in the per-attempt trail
// (model_attempt_started.request_tokens), not here. This change fixes a real but separate defect:
// the rating ignored the window it was rating against.
func classifyContextPressure(tokens, tools, window int) string {
	if window > 0 {
		// tokens already includes toolSchemaTokens(selectedTools), so ratio measures
		// both conversation and hydrated tool schemas against the real window (#461).
		ratio := float64(tokens) / float64(window)
		switch {
		case ratio >= contextPressureHighRatio:
			return "high"
		case ratio >= contextPressureMediumRatio:
			return "medium"
		default:
			return "low"
		}
	}
	switch {
	case tokens >= contextPressureHighTokens || tools >= contextPressureHighTools:
		return "high"
	case tokens >= contextPressureMediumTokens || tools >= contextPressureMediumTools:
		return "medium"
	default:
		return "low"
	}
}

// prepareStreamInference sets up streaming inference via the StreamPreparer interface.
// Returns the fully-prepared LLM request in Outcome.StreamRequest so the SSE handler
// uses the same context (session history, memory, tools, system prompt) as standard inference.
//
// IMPORTANT (Rule 7.2): The SSE handler MUST call Pipeline.FinalizeStream after
// streaming completes, passing the assembled content. This ensures post-turn
// behavior (memory ingest, embedding, observer dispatch, assistant storage,
// nickname refinement) runs identically to the standard path.
func (p *Pipeline) prepareStreamInference(ctx context.Context, cfg Config, session *Session, msgID string) (*Outcome, error) {
	ctx = core.WithSessionID(ctx, session.ID)
	ctx = core.WithChannelLabel(ctx, cfg.ChannelLabel)

	var streamReq *llm.Request
	if p.streamer != nil {
		req, err := p.streamer.PrepareStream(ctx, session)
		if err != nil {
			return nil, core.WrapError(core.ErrLLM, "stream preparation failed", err)
		}
		streamReq = req
	}

	return &Outcome{
		SessionID:     session.ID,
		MessageID:     msgID,
		Stream:        true,
		StreamRequest: streamReq,
		streamSession: session,
		streamConfig:  &cfg,
	}, nil
}
