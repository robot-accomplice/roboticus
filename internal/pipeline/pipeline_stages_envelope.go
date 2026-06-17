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
