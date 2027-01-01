// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"roboticus/internal/agent/littlelamb"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/textutil"
	"maps"
	"strings"
	"unicode/utf8"

	"github.com/rs/zerolog/log"
)

const (
	// llConvoMaxMessages bounds how many recent turns feed the constrained router. The
	// router's PRIMARY adequacy signal is the un-truncated draft; the conversation is
	// supplementary context to tell a context-answerable DIRECT_ANSWER from a give-up,
	// so it is bounded to keep the minimal-prompt router lean. A referent older than this
	// window is backstopped by augment-not-replace draft preservation (a wrong force can
	// never destroy a correct answer), and the fire/change ratio is measured in soak.
	llConvoMaxMessages = 8
	// llConvoMaxPerMessage caps each rendered message. Truncation keeps the TAIL — the
	// answerable referent ("the values are X") is usually most recent — on a rune
	// boundary so the router prompt stays valid UTF-8.
	llConvoMaxPerMessage = 800
)

// Adequacy basis values. They name WHAT decided the constrained router's gate, which an RCA
// cannot infer from the boolean alone.
const (
	draftBasisEmpty            = "empty_draft"                // nothing to keep, so the router may choose a tool
	draftBasisReplayTranscript = "provider_replay_transcript" // the model echoed the engine's tool-history grammar instead of calling
	draftBasisNonEmpty         = "non_empty_draft"            // the model produced prose; it stands
)

func draftWarrantsConstrainedRouter(session *Session, content string) bool {
	inadequate, _ := draftRouterGate(session, content)
	return inadequate
}

// draftRouterGate decides whether the constrained router may fire, and reports the basis.
//
// The question used to go to the answer judge: one model round trip per think turn, to decide
// whether the model's own prose counted as an answer. That judge is deleted, so the gate is
// deterministic: only an EMPTY draft lets the router act. Forcing a tool onto prose the model
// chose to write is the measured over-fire this gate exists to prevent (soak-observed:
// get_memory_stats on a "repeat the value I gave you" turn), and a non-empty draft is kept.
//
// One non-empty draft is not prose: the engine's own tool-history replay grammar echoed back
// (llm.IsProviderReplayTranscript). It describes a call the model did not make (turn 8a121094),
// so it is the exact case the router exists for. The engine writes that grammar, so recognising
// it is structural, not a reading of the model's meaning.
func draftRouterGate(_ *Session, content string) (bool, string) {
	if strings.TrimSpace(content) == "" {
		return true, draftBasisEmpty
	}
	if llm.IsProviderReplayTranscript(content) {
		return true, draftBasisReplayTranscript
	}
	return false, draftBasisNonEmpty
}

// applyLittleLambBackstop runs the LittleLamb constrained ROUTER as the deterministic
// tool-caller: it fires whenever a think turn produced NO tool call after both native
// tool-calling and the text fallback above (a valid native call — including a
// multi-tool one, which the single-call grammar cannot represent — is kept as-is),
// and a LittleLamb caller is wired (default-on when the bundled chat host is enabled;
// nil = no sidecar / opted out, no behavior change). It asks the grammar-constrained sidecar /completion
// router to choose, from the on-surface tools PLUS a DIRECT_ANSWER option, what the
// turn needs:
//   - DecisionToolCall: rewrite the response onto the canonical tool-call path so
//     policy, execution, evidence, and diagnostics stay centralized (exactly as the
//     text fallback does), letting the turn make grounded progress -- the turn ends up
//     carrying real tool evidence instead of a tool_call_count=0 confabulation.
//   - DecisionDirectAnswer: the router declined a tool, so the model's existing
//     unconstrained answer is KEPT — this is what stops a conversational / no-tool
//     turn from being force-tooled (the over-fire a tool-only backstop had).
//
// FAIL-OPEN: any router error is logged and swallowed so the turn falls through with the
// model's own draft. The router never blocks a turn.
func (l *Loop) applyLittleLambBackstop(ctx context.Context, req *llm.Request, resp *llm.Response, draftInadequate bool, adequacyBasis string) {
	if l == nil || l.littleLamb == nil || resp == nil || len(resp.ToolCalls) > 0 || req == nil || len(req.Tools) == 0 {
		return
	}
	// Trigger narrowing (condition 6): only run the constrained router when the model's
	// draft is INADEQUATE (empty / placeholder / promissory execution text) — i.e. the model
	// punted instead of answering, which is exactly what LittleLamb is for. Forcing a tool
	// onto a SUBSTANTIVE direct answer is a net-negative over-fire: the weak local router
	// picks a wrong tool (soak-observed: get_memory_stats on a "repeat the value I gave you"
	// turn) and the forced tool round-trip degrades the already-correct answer into raw tool
	// noise. Soak-proven on a 3B local primary (the tier whichllm auto-selects), where the
	// pre-narrowing DIRECT_ANSWER rate was ~50%. A substantive draft is kept as-is.
	if !draftInadequate {
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("littlelamb_skipped_adequate_draft", "info",
				"constrained router skipped: draft treated as adequate (basis="+adequacyBasis+")",
				"The framework kept the model's own draft instead of running the constrained tool-caller, which on a weak local model could force an unneeded tool and degrade a correct answer. The basis records what decided that: a judgement that the draft answers the request, or this turn's earlier tool evidence standing in for one.",
				map[string]any{
					"draft_len": len(strings.TrimSpace(resp.Content)),
					// basis distinguishes an ADJUDICATED adequate draft from one trusted on
					// evidence alone with the judge never asked (turn 8a121094). The evidence
					// count itself is already on draft_rejected_as_answer.
					"basis": adequacyBasis,
				},
			)
		}
		return
	}
	// Readiness gate: skip while the bundled sidecar is loading its model, so a no-tool
	// turn during the load window fails open in ~2s (the health probe) instead of
	// stalling on the router's 60s /completion timeout.
	if llm.BundledChatSidecarLoading() {
		return
	}
	convo := recentConversation(req)
	draft := resp.Content
	decision, tc, err := l.littleLamb.Route(ctx, convo, draft, req.Tools)
	if err != nil {
		// Fail-open, but RECORD it (Rule 14 / no-silent-failures): a router silently
		// erroring every turn (sidecar wedged, schema drift) must be visible in recorded
		// state, not only a log line, so a steady-state degradation is diagnosable.
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("littlelamb_route_failed", "warning",
				"constrained router failed; fell through to the honest-failure path",
				"The constrained tool-caller could not reach a decision (sidecar error), so the framework left the turn to the existing honest-failure path.",
				map[string]any{"error": err.Error()},
			)
		}
		log.Warn().Err(err).Msg("littlelamb constrained router failed; falling through to the honest-failure path")
		return
	}
	// Rule 14: record what the router SAW (conversation + draft) and CHOSE on BOTH
	// decisions, so an over-fire (or a wrong direct-answer) is replayable from recorded
	// state — this is the exact path v1.3.9 failed on, and it must be RCA-able.
	routeDetails := func(extra map[string]any) map[string]any {
		d := map[string]any{
			"router_conversation": llBoundedSnippet(convo, 1200),
			"router_draft":        llBoundedSnippet(draft, 1200),
		}
		maps.Copy(d, extra)
		return d
	}
	switch decision {
	case littlelamb.DecisionDirectAnswer:
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("littlelamb_routed_direct_answer", "info",
				"constrained router selected a direct answer (no tool needed)",
				"The constrained router was offered the on-surface tools plus a DIRECT_ANSWER option and chose to answer directly, so the framework kept the model's unconstrained reply instead of forcing a tool call.",
				routeDetails(nil),
			)
		}
		log.Debug().Msg("littlelamb routed to a direct answer; keeping the unconstrained reply")
	case littlelamb.DecisionToolCall:
		resp.ToolCalls = []llm.ToolCall{tc}
		// Augment, do NOT replace (the v1.3.9 fix): KEEP the drafted answer (resp.Content)
		// alongside the forced tool call. loop_think blanks only genuine placeholder /
		// promissory filler (nonTerminalFiller); a real drafted answer is preserved in
		// history, so a wrong force can never irreversibly destroy a correct answer.
		resp.FinishReason = "tool_calls"
		if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
			obs.RecordEvent("littlelamb_tool_call_forced", "info",
				"constrained router forced a valid tool call",
				"The model emitted no tool call, so the framework grammar-forced a valid, on-surface tool call through the bundled chat sidecar so the turn could make grounded progress instead of failing.",
				routeDetails(map[string]any{
					"tool_name":       tc.Function.Name,
					"tool_arguments":  llBoundedSnippet(agenttools.RedactToolInput(tc.Function.Arguments), 800),
					"draft_preserved": strings.TrimSpace(draft) != "",
				}),
			)
		}
		log.Debug().
			Str("tool", tc.Function.Name).
			Msg("littlelamb forced a constrained tool call into the canonical tool-call path")
	}
}

// llBoundedSnippet caps a diagnostic string at a rune boundary so a recorded router
// input/decision stays bounded and valid UTF-8 in the turn-diagnostics payload.
func llBoundedSnippet(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	cut := maxLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return textutil.TruncateBytes(s, cut) + "…"
}

// recentConversation renders the tail of the conversation for the constrained
// router. The router pairs it with the model's drafted reply (resp.Content) to
// judge whether that reply already handles the request; feeding the recent turns
// (not just the last user message) lets it tell a legitimate context-answerable
// DIRECT_ANSWER ("repeat the values I gave you") from a give-up, closing the
// history gap the draft-only prompt still had. Bounded and per-message truncated
// because the json_schema grammar does the forcing, not full-context comprehension
// — the context only needs to be enough to judge adequacy, not a fat prompt.
func recentConversation(req *llm.Request) string {
	if req == nil || len(req.Messages) == 0 {
		return ""
	}
	start := max(len(req.Messages)-llConvoMaxMessages, 0)
	var b strings.Builder
	for _, m := range req.Messages[start:] {
		if m.Role == "system" {
			continue
		}
		content := strings.TrimSpace(m.Content)
		if content == "" {
			continue
		}
		b.WriteString(m.Role)
		b.WriteString(": ")
		b.WriteString(llTailSnippet(content, llConvoMaxPerMessage))
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// llTailSnippet keeps the LAST max bytes of s on a rune boundary (the answerable
// referent is usually most recent), prefixing "…" when truncated. Byte-slicing a
// multibyte rune would emit invalid UTF-8 into the router prompt, corrupting the very
// context the router judges adequacy against.
func llTailSnippet(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	// textutil.TailBytes owns rune-safe tail truncation; this adds only the elision mark. Keeping a
	// second hand-rolled copy of the rune walk is how two implementations of one rule drift.
	return "…" + textutil.TailBytes(s, maxLen)
}

func (l *Loop) recordTextRecoveredToolCalls(ctx context.Context, resp *llm.Response) {
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil && resp != nil && len(resp.ToolCallRecoveryShapes) > 0 {
		obs.RecordEvent("tool_call_recovered_from_text", "warning",
			"tool call(s) recovered from assistant text; the native tool channel was empty",
			"The model expressed a tool call as text instead of using the structured tool channel. The framework recovered it so the turn could still act, and recorded which text shape it matched so the prompt guidance for that shape can be judged on evidence.",
			map[string]any{
				"shapes": resp.ToolCallRecoveryShapes,
				"count":  len(resp.ToolCalls),
			})
	}

}
