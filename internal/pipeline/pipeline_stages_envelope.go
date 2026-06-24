// Code organization: part of package pipeline, split from pipeline_stages.go (~500-line cap).
package pipeline

import (
	"context"
	"math"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"strings"

	"github.com/rs/zerolog/log"
)

func modelIdentityFromInferenceTrace(tr *TraceRecorder, fallback string) string {
	for _, key := range []string{
		TraceNSInference + ".routing.winner",
		TraceNSInference + ".model",
	} {
		if v := traceStringMetadata(tr, key); v != "" {
			return v
		}
	}
	return strings.TrimSpace(fallback)
}

func traceStringMetadata(tr *TraceRecorder, key string) string {
	if tr == nil {
		return ""
	}
	v, _ := tr.MetadataValue(key).(string)
	return strings.TrimSpace(v)
}

func annotateSelectedToolSurfaceForRCA(tr *TraceRecorder, session *Session) {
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
	tr.Annotate(TraceNSInference+".routing.request_tool_count", len(selected))
	tr.Annotate(TraceNSInference+".routing.selected_tool_count", len(selected))
	tr.Annotate(TraceNSInference+".routing.selected_tools", names)
	tr.Annotate(TraceNSInference+".routing.tool_count_source", "session.selected_tool_defs")
}

func concreteDiagnosticsRecorderFromContext(ctx context.Context) *TurnDiagnosticsRecorder {
	if ctx == nil {
		return nil
	}
	v := ctx.Value(diagnosticsRecorderKey{})
	if v == nil {
		return nil
	}
	dr, _ := v.(*TurnDiagnosticsRecorder)
	return dr
}

func (p *Pipeline) verifyAssistantResult(session *Session, content string, tr *TraceRecorder) (VerificationContext, VerificationResult, VerifierSummary) {
	verifyCtx := BuildVerificationContext(session)
	verifyCtx.CertaintyClassifier = p.certaintyClass
	verifyResult := VerifyResponse(content, verifyCtx)
	AnnotateVerifierTrace(tr, verifyResult)
	return verifyCtx, verifyResult, SummarizeVerification(verifyResult)
}

type diagnosticsRecorderKey struct{}

func WithDiagnosticsRecorder(ctx context.Context, dr *TurnDiagnosticsRecorder) context.Context {
	if dr == nil {
		return ctx
	}
	return context.WithValue(ctx, diagnosticsRecorderKey{}, dr)
}

type turnEnvelopePolicyKey struct{}

func WithTurnEnvelopePolicy(ctx context.Context, policy TurnEnvelopePolicy) context.Context {
	return context.WithValue(ctx, turnEnvelopePolicyKey{}, policy)
}

func turnEnvelopePolicyFromContext(ctx context.Context) TurnEnvelopePolicy {
	if ctx == nil {
		return TurnEnvelopePolicy{}
	}
	v := ctx.Value(turnEnvelopePolicyKey{})
	if v == nil {
		return TurnEnvelopePolicy{}
	}
	policy, _ := v.(TurnEnvelopePolicy)
	return policy
}

func (p *Pipeline) maybeExpandTurnEnvelope(ctx context.Context, session *Session, policy TurnEnvelopePolicy, verifyResult VerificationResult, dr *TurnDiagnosticsRecorder) TurnEnvelopePolicy {
	if !policy.AllowRetryExpansion || policy.Weight != TurnWeightLight || session == nil {
		return policy
	}
	if verifyResult.HasIssue("off_topic_social_turn") {
		if dr != nil {
			dr.RecordEvent("turn_envelope_kept_light", "ok",
				"turn envelope stayed minimal for social-turn retry",
				"The system kept the lightweight envelope because widening context would reinforce the off-topic operational drift.",
				map[string]any{
					"weight":            string(policy.Weight),
					"blocking_issue":    "off_topic_social_turn",
					"allow_expansion":   policy.AllowRetryExpansion,
					"lightweight_tools": policy.LightweightToolSurface,
				},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
		return policy
	}
	expanded := policy.Expanded()
	if p.retriever != nil && session.MemoryContext() == "" {
		query := latestUserMessageContentForPipeline(session)
		if query != "" {
			mem := p.retriever.Retrieve(ctx, session.ID, query, 1024)
			if mem != "" {
				session.SetMemoryContext(mem)
			}
		}
	}
	if _, err := expanded.applyToolPolicy(ctx, session, p.pruner); err != nil {
		log.Debug().Err(err).Str("session", session.ID).Msg("turn envelope expansion tool policy failed")
	}
	if dr != nil {
		dr.RecordEvent("turn_envelope_expanded", "ok",
			"turn envelope widened for retry",
			"The system widened context and tool access before retrying.",
			map[string]any{
				"from_weight": string(policy.Weight),
				"to_weight":   string(expanded.Weight),
				"reason":      expanded.Reason,
			},
		)
		p.storeTurnDiagnostics(ctx, dr)
	}
	return expanded
}

// widenEnvelopeForCapabilityRetryFunc returns a per-attempt retry-preparation
// hook for the guard-retry loop (Defect C). When a guard-allowed retry is for a
// capability/authority falsehood AND the turn is on a per-turn lightweight
// envelope eligible for expansion, it widens the envelope (Expanded()) and
// re-applies the tool policy onto the session so the NEXT RunLoop attempt runs on
// the full surface instead of hitting the same 4-tool wall and refusing again.
// This is the DESIGN's widening valve (AllowRetryExpansion), not a blanket
// bypass. Records a Rule-14 event with the contract class and whether the
// envelope widened, so the next RCA can see why the retry path widened vs not.
// Returns nil when the turn is not a light, expandable envelope — non-light turns
// keep their surface unchanged and the hook is a no-op.
func (p *Pipeline) widenEnvelopeForCapabilityRetryFunc(ctx context.Context, session *Session, policy TurnEnvelopePolicy, dr *TurnDiagnosticsRecorder) func(ApplyResult, *GuardContext) {
	if !policy.AllowRetryExpansion || policy.Weight != TurnWeightLight {
		return nil
	}
	widened := false
	return func(result ApplyResult, _ *GuardContext) {
		if widened || !retryReasonIsCapabilityOrAuthorityFalsehood(result) {
			return
		}
		expanded := policy.Expanded()
		if _, err := expanded.applyToolPolicy(ctx, session, p.pruner); err != nil {
			log.Debug().Err(err).Str("session", session.ID).Msg("capability-retry envelope expansion tool policy failed")
		}
		widened = true
		if dr != nil {
			dr.RecordEvent("turn_envelope_widened_for_capability_retry", "ok",
				"turn envelope widened before a capability-denial retry",
				"A capability/authority refusal on a per-turn lightweight tool surface was retried on the full tool surface, because the lightweight band is a per-turn budget, not a capability boundary.",
				map[string]any{
					"contract_class":   "capability_or_authority_falsehood",
					"retry_reason":     result.RetryReason,
					"from_weight":      string(policy.Weight),
					"to_weight":        string(expanded.Weight),
					"envelope_widened": true,
				},
			)
			p.storeTurnDiagnostics(ctx, dr)
		}
	}
}

// widenEnvelopeForToolNotSelected widens the turn envelope when the agent loop
// signaled that a REAL registered tool was blocked tool_not_selected on a
// per-turn lightweight surface (the GENERAL case of agent-tool-use-consistency,
// not the capability-falsehood case Defect C already covers). The model
// deliberately reached for a registered tool the embedding pruner dropped; that
// is the design's "first pass proved the light surface insufficient" signal the
// Expanded() valve exists for. It widens via the SAME machinery as the
// capability hook (Expanded().applyToolPolicy) and records a distinct Rule-14
// event so an RCA can tell the two widen triggers apart. Returns false (no widen)
// for non-light / non-expandable envelopes — a full surface already exposes the
// tool, so there is nothing to widen.
//
// Reconciles with widenEnvelopeForCapabilityRetryFunc: that hook fires INSIDE the
// guard-retry loop when a capability/authority FALSEHOOD guard requested a retry;
// this fires when NO guard requested a retry but the surface was still starved.
// The retry loop calls at most one widen per attempt and only one of the two
// paths applies, so the surface is never double-widened.
func (p *Pipeline) widenEnvelopeForToolNotSelected(ctx context.Context, session *Session, policy TurnEnvelopePolicy, dr *TurnDiagnosticsRecorder) bool {
	// Fire for any NARROW per-turn surface (a light budget OR a focused admission
	// list / tool cap), not only the light band: a focused envelope can withhold a
	// real registered tool the model needs just as a light budget can, and the model
	// must not stay hard-blocked for the whole turn. A full default surface already
	// exposes every tool, so there is nothing to widen.
	if session == nil || !policy.AllowRetryExpansion || !policy.allowsToolSurfaceWiden() {
		return false
	}
	blockedTools := append([]string(nil), session.OffSurfaceRealToolBlockedTools()...)
	if !session.ConsumeOffSurfaceRealToolBlocked() {
		return false
	}
	expanded := policy.Expanded()
	if _, err := expanded.applyToolPolicy(ctx, session, p.pruner); err != nil {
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

func classifyContextPressure(tokens, tools int) string {
	switch {
	case tokens >= 8000 || tools >= 15:
		return "high"
	case tokens >= 5000 || tools >= 8:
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
