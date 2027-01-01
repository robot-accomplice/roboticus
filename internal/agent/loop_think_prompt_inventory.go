// Code organization: part of package agent, split from loop_think.go (~500-line cap).
//
// This file records WHAT PROMPT was assembled for a turn -- the section inventory, lengths, hash and
// the optional full text -- so a prompt-assembly claim ("## Tool Use is duplicated", section drift,
// bloat) is settled from RECORDED STATE rather than source archaeology (Rule 14). It is separate
// from the think loop because it observes the request rather than deciding anything about it.
package agent

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"roboticus/internal/llm"
)

// promptFullTextEnvVar gates the OPTIONAL full-text capture of the assembled
// system prompt in the per-turn diagnostic trail. Off by default: the section
// inventory + length + hash settle duplication/bloat/drift questions from
// recorded state without persisting the full prompt every turn (diagnostic-store
// bloat) or its per-turn [BOUNDARY:<hex>] nonces. When set to "1", the
// boundary-STRIPPED full text is attached so a deeper RCA can read the exact
// assembled prompt; the strip guarantees no nonce reaches diagnostics.
const promptFullTextEnvVar = "ROBOTICUS_DIAG_PROMPT_FULLTEXT"

// EventContextBudgetResolved is the per-turn diagnostic event that records the model context
// window the turn was budgeted against. Exported because the model benchmark reads it back to
// stamp the applied window on each exercise row (KOP-408).
const EventContextBudgetResolved = "context_budget_resolved"

// ContextBudgetResolvedDetails is the typed payload for EventContextBudgetResolved.
// Shared by the producer (Loop.recordPromptInventory) and consumer (modelbench) so
// key renames are compile-time facts rather than silent zero-value decodes (KOP-461).
type ContextBudgetResolvedDetails struct {
	ModelContextWindow       int    `json:"model_context_window"`
	ModelContextWindowSource string `json:"model_context_window_source"`
	ModelContextWindowRoute  string `json:"model_context_window_route"`
	SidecarCtxSize           int    `json:"sidecar_ctx_size"`
	InputBudget              int    `json:"input_budget"`
}

// DetailsMap converts the typed payload into the map accepted by InferenceObserver.RecordEvent
// through its own JSON tags so producer and consumer share one key definition.
func (d ContextBudgetResolvedDetails) DetailsMap() map[string]any {
	raw, err := json.Marshal(d)
	if err != nil {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	return m
}

// recordPromptInventory captures the assembled, model-facing system prompt as a
// bounded RCA artifact (ordered section inventory with per-section occurrence
// counts + char lengths, total length, SHA-256 content hash) into the per-turn
// diagnostic trail, exactly once per turn. Rule 14: this is what lets a
// prompt-assembly claim — "## Tool Use is duplicated", section drift, bloat — be
// settled from RECORDED STATE instead of source-archaeology. The system prompt
// is stable across a turn's ReAct iterations, so the one-shot guard avoids
// re-recording an identical inventory on every think pass.
func (l *Loop) recordPromptInventory(ctx context.Context, req *llm.Request) {
	if req == nil {
		return
	}
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil {
		return
	}

	// The resolved window and the budget derived from it, recorded ONCE per turn. The benchmark
	// reads this event back to stamp the applied window on each exercise row (KOP-408).
	//
	// Nothing recorded these, and their absence cost two wrong diagnoses in one session: the only
	// trace of the budget was the "context budget exhausted" warning, which fires ONLY when the
	// budget is blown. So a correct budget looked identical to no budget at all, and the window had
	// to be back-solved from the warning's other fields. A number the system routinely gets wrong
	// must be observable when it is RIGHT, not merely when it fails.
	// Provenance, not decoration: the window was recorded for three days on two
	// hosts with no way to tell that it was a guess off the model name rather than
	// the serving sidecar's real --ctx-size. "sidecar" is measured; "table" is a
	// guess; "unknown" is neither.
	budgetDetails := ContextBudgetResolvedDetails{
		ModelContextWindow:       l.modelContextWindow(),
		ModelContextWindowSource: l.modelContextWindowSource(),
		ModelContextWindowRoute:  l.modelContextWindowRoute(),
		SidecarCtxSize:           l.sidecarCtxSize(),
		InputBudget:              l.context.InputBudget(),
	}
	obs.RecordEvent(EventContextBudgetResolved, "info",
		"context window resolved and input budget derived",
		"Recorded the model context window this turn was budgeted against, where that window came from, and the resulting input budget, so an over- or under-sized budget is visible in recorded state instead of being inferred from an overflow warning.",
		budgetDetails.DetailsMap())
	if l.context != nil {
		if fullEst := l.context.estimateRequestTokens(req.Messages, req.Tools); fullEst > 0 {
			obs.SetSummaryField("request_approx_tokens", fullEst)
		}
	}

	// The tool-schema backstop's decision, recorded where an observer exists.
	//
	// The backstop runs deep in the ContextBuilder build path, which carries no
	// context.Context and so cannot reach an observer; until now it emitted a
	// log.Warn() and nothing else, so neither an eviction nor its frozen-set
	// counterpart was visible in recorded state (Rule 13). The facts are parked on the
	// builder during the build and consumed here, exactly once per eviction.
	if f, ok := l.context.consumeToolEviction(); ok {
		status, summary := "warn", "evicted tool schemas to fit the input budget"
		detail := "Recorded that the tool-schema backstop cut tools from the prompt to fit the input budget. The evicted tools stay in the always-injected catalog, so the model can re-hydrate them via request_tools, but the cut changes the rendered tool prefix and clears the llama.cpp KV cache, which costs a full re-prefill on the next turn."
		if f.Evicted == 0 {
			// Nothing was cut because the protected set covered the whole surface. This
			// is the frozen-set decision's accepted cost being paid: the prompt ships
			// over the tool budget rather than breaking the frozen prefix.
			status, summary = "warn", "kept the protected tool set over the input budget"
			detail = "Recorded that the protected tool set (the mandatory floor plus the frozen persona surface) cost more than the tool budget allowed, and was kept whole anyway. This is the frozen-set decision's accepted cost: the rendered tool prefix stays byte-identical so the KV cache survives, and the assembled prompt may exceed the model's real context window. A persona surface that trips this repeatedly is a configuration problem to fix in OS.toml."
		}
		obs.RecordEvent("context_tool_schemas_bounded", status, summary, detail,
			map[string]any{
				"evicted":          f.Evicted,
				"kept":             f.Kept,
				"tool_budget":      f.ToolBudget,
				"kept_tool_tokens": f.KeptToolTokens,
				// The two fields that tell a normal hydration-driven eviction apart from
				// the frozen-set path. frozen_protected is 0 on a ranked turn.
				"frozen_protected": f.FrozenProtected,
				"protected_cost":   f.ProtectedCost,
				"over_budget":      f.ProtectedCost > f.ToolBudget,
			})
	}
	// The memory yield is the other half of the same decision: when the kept tool surface
	// leaves the conversation less than its floor, the memory bands give way. A non-zero
	// residual means they could not cover it, and the newest tool result may still be stubbed.
	if f, ok := l.context.consumeMemoryYield(); ok {
		status, summary := "warn", "memory bands yielded to keep the conversation floor"
		if f.Frozen {
			status, summary = "info", "memory bands stayed frozen to preserve the KV prefix"
		} else if f.Residual > 0 && f.IndexYielded == 0 && f.MemoryYielded == 0 {
			status, summary = "info", "no memory bands were present to cover the conversation floor"
		} else if f.Residual > 0 {
			status, summary = "error", "memory bands could not cover the conversation floor"
		}
		obs.RecordEvent("context_memory_yielded", status, summary,
			"Recorded that the fixed preamble (system prompt, kept tool schemas, catalog, memory, overlay) left the conversation less than its floor, so the memory index and then active memory were compacted. Index entries stay reachable through recall_memory. A non-zero residual means the preamble still breaches the floor after memory is gone.",
			map[string]any{
				"deficit":        f.Deficit,
				"index_yielded":  f.IndexYielded,
				"memory_yielded": f.MemoryYielded,
				"residual":       f.Residual,
				"frozen":         f.Frozen,
			})
	}

	// Stable prefix: byte-stable within a session, so record its inventory once.
	if systemPrompt, ok := assembledSystemPrompt(req.Messages); ok {
		l.mu.Lock()
		already := l.promptInventoryRecorded
		l.promptInventoryRecorded = true
		l.mu.Unlock()
		if !already {
			l.emitPromptBand(obs, "system_prompt_assembled",
				"captured the assembled system-prompt section inventory + content hash",
				"Recorded the model-facing STABLE system-prompt prefix's section list, total size, and a content fingerprint so prompt duplication, bloat, or drift can be diagnosed from recorded state.",
				systemPrompt)
		}
	}

	// Dynamic grounding tail (## Active Skill Guidance, proof obligations, capability snapshot, runtime
	// metadata) is injected as its OWN system message AFTER the tool catalog and VARIES per turn. A
	// one-shot guard would capture only the first turn's tail and miss the very section an RCA needs to
	// confirm from recorded state whether the matched skill body actually reached the model on a given
	// turn. So re-record it whenever its content hash changes.
	if tail, ok := assembledDynamicTail(req.Messages); ok {
		inv := BuildPromptInventory(tail)
		l.mu.Lock()
		changed := inv.SHA256 != l.dynamicTailHash
		l.dynamicTailHash = inv.SHA256
		l.mu.Unlock()
		if changed {
			l.emitPromptBand(obs, "dynamic_grounding_assembled",
				"captured the assembled dynamic grounding-tail inventory + content hash",
				"Recorded the per-turn DYNAMIC system tail (skill guidance, proof obligations, capability snapshot, runtime metadata) section list, total size, and a content fingerprint so an RCA can confirm from recorded state whether the matched skill body reached the model this turn.",
				tail)
		}
	}
}

// emitPromptBand records one model-facing prompt band (the stable prefix or the dynamic grounding tail)
// as a diagnostics event: its section inventory, total size, and content hash, plus the sanitized full
// text when the ROBOTICUS_DIAG_PROMPT_FULLTEXT gate is set. Dedup is the CALLER's concern (the stable
// prefix records once; the dynamic tail records whenever its hash changes), so this helper only builds
// and emits.
func (l *Loop) emitPromptBand(obs llm.InferenceObserver, event, summary, detail, text string) {
	details := PromptInventoryDetails(BuildPromptInventory(text))
	if os.Getenv(promptFullTextEnvVar) == "1" {
		// Boundary-stripped so the captured text never carries the per-turn
		// [BOUNDARY:<hex>] nonces into the diagnostics store.
		details["full_text"] = StripBoundaryMarkers(text)
	}
	obs.RecordEvent(event, "ok", summary, detail, details)
}

// assembledSystemPrompt returns the model-facing system prompt from the request
// messages. The prompt is identified by ContextKind == llm.ContextKindSystem,
// not bare role "system" — memory, memory-index, ambient notes, and tool
// catalogs also ride as role "system" messages, so role alone would capture the
// wrong (or concatenated) text. The base system prompt is injected first
// (context.go injectPreamble), so the first ContextKindSystem message is it.
func assembledSystemPrompt(messages []llm.Message) (string, bool) {
	for _, m := range messages {
		if m.ContextKind == llm.ContextKindSystem {
			return m.Content, true
		}
	}
	return "", false
}

// assembledDynamicTail returns the model-facing DYNAMIC grounding tail: the separate system message
// (ContextKind == llm.ContextKindDynamicGrounding) the daemon injects AFTER the tool catalog so the
// stable prefix stays byte-stable for the KV cache. It carries the per-turn "## Active Skill Guidance"
// (matched instruction-skill body), proof obligations, capability snapshot, and runtime metadata, none
// of which the stable-prefix capture sees.
func assembledDynamicTail(messages []llm.Message) (string, bool) {
	for _, m := range messages {
		if m.ContextKind == llm.ContextKindDynamicGrounding {
			return m.Content, true
		}
	}
	return "", false
}

func isCompactedToolResultStub(content string) bool {
	return strings.Contains(content, "Its output was removed to stay within the context window") ||
		strings.Contains(content, overflowCompactedToolStub)
}

// recordRequestToolResultStubs records the compacted tool-result stubs actually
// sent in req.Messages for this model attempt so claims that outputs were
// stripped or compacted can be verified against recorded state (#263).
func (l *Loop) recordRequestToolResultStubs(ctx context.Context, turn int, req *llm.Request) {
	if req == nil {
		return
	}
	toolMessages := 0
	var stubs []map[string]any
	for _, m := range req.Messages {
		if m.Role != "tool" {
			continue
		}
		toolMessages++
		if isCompactedToolResultStub(m.Content) {
			if m.ToolCallID != "" {
				l.mu.Lock()
				if l.compactedToolCalls == nil {
					l.compactedToolCalls = make(map[string]string)
				}
				l.compactedToolCalls[m.ToolCallID] = m.Name
				l.mu.Unlock()
			}
			stubs = append(stubs, map[string]any{
				"tool_call_id": m.ToolCallID,
				"tool_name":    m.Name,
				"stub":         m.Content,
			})
		}
	}
	obs := llm.InferenceObserverFromContext(ctx)
	if obs == nil || toolMessages == 0 {
		return
	}
	obs.RecordEvent("request_tool_result_stubs", "info",
		"recorded compacted tool result stubs sent in model request",
		"Recorded each compacted tool-result stub and its tool_call_id sent to the model on this attempt so compaction/stripping claims can be verified from recorded state.",
		map[string]any{
			"turn":               turn,
			"tool_message_count": toolMessages,
			"stub_count":         len(stubs),
			"stubs":              stubs,
		})
}

// recordEvictionRegretIfMatched emits a context_eviction_regret diagnostic event
// when the model explicitly re-fetches a previously compacted tool result via
// recall_memory(tool_call_id=...) in the same loop (KOP-179).
func (l *Loop) recordEvictionRegretIfMatched(ctx context.Context, toolName, rawArgs string) {
	if toolName != "recall_memory" || strings.TrimSpace(rawArgs) == "" {
		return
	}
	var args struct {
		ToolCallID string `json:"tool_call_id"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil || strings.TrimSpace(args.ToolCallID) == "" {
		return
	}
	callID := strings.TrimSpace(args.ToolCallID)
	l.mu.Lock()
	evictedTool, evicted := l.compactedToolCalls[callID]
	turn := l.turnCount
	l.mu.Unlock()
	if !evicted {
		return
	}
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("context_eviction_regret", "warning",
			"model re-fetched a compacted tool result",
			"A tool result that context compaction replaced with a stub was later re-fetched by tool_call_id via recall_memory, indicating the compaction bound was tighter than the task needed.",
			map[string]any{
				"turn":                 turn,
				"evicted_tool_call_id": callID,
				"evicted_tool_name":    evictedTool,
				"refetch_tool":         toolName,
			})
	}
}
