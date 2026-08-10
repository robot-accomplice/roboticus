// Code organization: part of package agent, split from loop.go by responsibility to honor the ~500-line cap.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"roboticus/internal/agent/littlelamb"
	"roboticus/internal/llm"
	"roboticus/internal/textutil"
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

type textFallbackToolCall struct {
	Name     string
	Argument string
	Selected bool
}

type textFallbackToolCallEnvelope struct {
	ToolCall *struct {
		Name      string          `json:"name"`
		Params    json.RawMessage `json:"params"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"tool_call"`
	ToolCalls []struct {
		Name      string          `json:"name"`
		Params    json.RawMessage `json:"params"`
		Arguments json.RawMessage `json:"arguments"`
	} `json:"tool_calls"`
}

func (l *Loop) applyTextFallbackToolCalls(ctx context.Context, req *llm.Request, resp *llm.Response) {
	if resp == nil || len(resp.ToolCalls) > 0 || req == nil || len(req.Tools) == 0 {
		return
	}
	call, ok := parseTextFallbackToolCall(resp.Content, req.Tools)
	if !ok {
		return
	}
	resp.ToolCalls = []llm.ToolCall{{
		ID:   fmt.Sprintf("text_fallback_tool_call_%d", l.TurnCount()),
		Type: "function",
		Function: llm.ToolCallFunc{
			Name:      call.Name,
			Arguments: call.Argument,
		},
	}}
	resp.Content = ""
	resp.FinishReason = "tool_calls"
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		status := "info"
		reason := "text fallback tool call parsed"
		if !call.Selected {
			status = "warning"
			reason = "text fallback tool call was not on selected tool surface"
		}
		obs.RecordEvent("text_fallback_tool_call_parsed", status,
			reason,
			"The model emitted the documented JSON fallback tool-call format. The framework converted it into the canonical tool-call path so selected-surface policy, execution, evidence, and diagnostics remain centralized.",
			map[string]any{
				"tool_name": call.Name,
				"selected":  call.Selected,
			},
		)
	}
	log.Debug().
		Str("tool", call.Name).
		Bool("selected", call.Selected).
		Msg("parsed text fallback tool call into canonical tool-call path")
}

// draftWarrantsConstrainedRouter reports whether the model's draft is INADEQUATE — empty, a
// placeholder, promissory execution text on a direct-execution turn, or a false capability
// denial ("I can't access that") — the "the model punted instead of answering" cases the
// LittleLamb constrained caller exists to rescue. It gates applyLittleLambBackstop so a
// SUBSTANTIVE direct answer is trusted and kept, never second-guessed into an over-fired
// tool call (condition 6): the router's adequacy-first prompt is correct, but a weak local
// model still force-tools a context-answerable turn (~50% DIRECT_ANSWER on a 3B in soak),
// so the trigger is narrowed here rather than trusting the weak router to decline.
//
// It reuses the same placeholder/promissory predicates loop_think uses for nonTerminalFiller,
// plus a focused inability check so LittleLamb keeps its core value (forcing the tool a
// false-denial turn needed). A missed inability (false negative here) degrades to the model's
// own draft being delivered; a substantive answer is trusted. This predicate is therefore the
// place a false denial gets caught, not a first pass in front of a later net -- the
// weak_model_floor guard that used to rewrite such a turn into an honest blocker was removed
// after it was measured destroying correct answers.
//
// webActuationTurn extends the EXECUTION-CONTEXT qualifier for promissory drafts: a turn holding
// live element refs (a page was read and not yet navigated away) is an execution context in which
// "Next, I will fill in Full Name..." is narration to be replaced by the actual actuation, exactly
// as it is on a direct-execution turn. It is a qualifier on the promissory branch, NOT a blanket
// override: a SUBSTANTIVE answer on a web turn must still be kept. OR-ing it past the whole guard
// (as loop_think did through v1.6.0 HEAD) force-routed every post-read no-tool turn -- including a
// correct final answer -- through the weak constrained decoder, reinstating the v1.3.9 over-fire
// regression this guard exists to prevent.
func draftWarrantsConstrainedRouter(ctx context.Context, judge DraftAnswerJudge, session *Session, request, content string, webActuationTurn bool) bool {
	if strings.TrimSpace(content) == "" {
		return true
	}
	// EVIDENCE, not vocabulary. This gate used to OR together three phrase-matchers -- a
	// placeholder list, a promissory-prefix list ("let me check", "next, i will") and an
	// inability-phrase list ("cannot access", "unable to fetch"). Every one of them answered
	// "does this text look like a non-answer" by enumerating strings, and an enumeration only
	// ever covers the phrasings its author thought of.
	//
	// Turn 054fe3b7 is the proof: the model emitted "Assistant content: [assistant message]

	// Assistant requested tool browser_read_page with arguments {}." -- the placeholder the
	// list already knew about, wrapped in one line of prose -- and sailed past all three, because
	// the switch compares the WHOLE trimmed string. That answer described a tool call it never
	// made and finalized as the turn's result.
	//
	// The structural question is the one that was always meant: on a turn whose job is to DO
	// something, did any tool actually succeed? A draft with no tool evidence behind it warrants
	// the constrained router regardless of how it is worded, and a substantive answer backed by
	// real tool results does not, however it phrases itself.
	if !(isDirectExecutionTurn(session) || webActuationTurn) {
		return false
	}
	return !draftIsSupportedAnswer(ctx, judge, session, request, content)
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
func (l *Loop) applyLittleLambBackstop(ctx context.Context, req *llm.Request, resp *llm.Response, draftInadequate bool) {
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
				"constrained router skipped: the model already produced a substantive direct answer",
				"The model produced a substantive direct answer (not a placeholder or a promise to act), so the framework kept it instead of running the constrained tool-caller, which on a weak local model could force an unneeded tool and degrade a correct answer.",
				map[string]any{"draft_len": len(strings.TrimSpace(resp.Content))},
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
					"tool_arguments":  llBoundedSnippet(tc.Function.Arguments, 800),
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
func llBoundedSnippet(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	cut := max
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
func llTailSnippet(s string, max int) string {
	if len(s) <= max {
		return s
	}
	start := len(s) - max
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return "…" + s[start:]
}

func parseTextFallbackToolCall(content string, selected []llm.ToolDef) (textFallbackToolCall, bool) {
	for _, candidate := range fallbackJSONCandidates(content) {
		call, ok := parseTextFallbackToolCallCandidate(candidate, selected)
		if ok {
			return call, true
		}
	}
	return textFallbackToolCall{}, false
}

func parseTextFallbackToolCallCandidate(candidate string, selected []llm.ToolDef) (textFallbackToolCall, bool) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" || !strings.Contains(candidate, "tool_call") {
		return textFallbackToolCall{}, false
	}
	var env textFallbackToolCallEnvelope
	if err := json.Unmarshal([]byte(candidate), &env); err != nil {
		return textFallbackToolCall{}, false
	}
	if env.ToolCall != nil {
		if call, ok := buildTextFallbackToolCall(env.ToolCall.Name, env.ToolCall.Params, env.ToolCall.Arguments, selected); ok {
			return call, true
		}
	}
	for _, item := range env.ToolCalls {
		if call, ok := buildTextFallbackToolCall(item.Name, item.Params, item.Arguments, selected); ok {
			return call, true
		}
	}
	return textFallbackToolCall{}, false
}

func buildTextFallbackToolCall(name string, params, arguments json.RawMessage, selected []llm.ToolDef) (textFallbackToolCall, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return textFallbackToolCall{}, false
	}
	args := fallbackToolArguments(params, arguments)
	return textFallbackToolCall{
		Name:     name,
		Argument: args,
		Selected: fallbackToolNameSelected(name, selected),
	}, true
}

func fallbackToolArguments(params, arguments json.RawMessage) string {
	raw := params
	if len(raw) == 0 {
		raw = arguments
	}
	if len(raw) == 0 {
		return "{}"
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "{}"
	}
	if strings.HasPrefix(trimmed, "\"") {
		var unquoted string
		if err := json.Unmarshal(raw, &unquoted); err == nil && strings.TrimSpace(unquoted) != "" {
			return unquoted
		}
	}
	return trimmed
}

func fallbackToolNameSelected(name string, selected []llm.ToolDef) bool {
	for _, def := range selected {
		if strings.EqualFold(strings.TrimSpace(def.Function.Name), strings.TrimSpace(name)) {
			return true
		}
	}
	return false
}

func fallbackJSONCandidates(content string) []string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil
	}
	var candidates []string
	for _, block := range fencedCodeBlocks(trimmed) {
		if strings.Contains(block, "tool_call") {
			candidates = append(candidates, block)
		}
	}
	if strings.Contains(trimmed, "tool_call") {
		candidates = append(candidates, balancedJSONObjectCandidates(trimmed)...)
		if strings.HasPrefix(trimmed, "{") {
			candidates = append(candidates, trimmed)
		}
	}
	return candidates
}

func fencedCodeBlocks(content string) []string {
	var blocks []string
	remaining := content
	for {
		start := strings.Index(remaining, "```")
		if start < 0 {
			return blocks
		}
		afterStart := remaining[start+3:]
		if newline := strings.Index(afterStart, "\n"); newline >= 0 {
			afterStart = afterStart[newline+1:]
		}
		end := strings.Index(afterStart, "```")
		if end < 0 {
			return blocks
		}
		blocks = append(blocks, strings.TrimSpace(afterStart[:end]))
		remaining = afterStart[end+3:]
	}
}

func balancedJSONObjectCandidates(content string) []string {
	var candidates []string
	for idx := 0; idx < len(content); idx++ {
		if content[idx] != '{' {
			continue
		}
		if end, ok := balancedJSONObjectEnd(content[idx:]); ok {
			candidate := strings.TrimSpace(content[idx : idx+end])
			if strings.Contains(candidate, "tool_call") {
				candidates = append(candidates, candidate)
			}
			idx += end - 1
		}
	}
	return candidates
}

func balancedJSONObjectEnd(content string) (int, bool) {
	depth := 0
	inString := false
	escaped := false
	for idx, r := range content {
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' {
				escaped = true
				continue
			}
			if r == '"' {
				inString = false
			}
			continue
		}
		switch r {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return idx + 1, true
			}
		}
	}
	return 0, false
}
