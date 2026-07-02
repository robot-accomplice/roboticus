// Code organization: part of package agent, split from context.go (~500-line cap).
package agent

import (
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/memory"
	"roboticus/internal/llm"
)

// buildState threads the evolving request assembly across the phases of
// buildRequestFromMessages. It is internal accounting only — the field set
// mirrors the local variables the monolithic builder previously carried.
type buildState struct {
	result          []llm.Message
	budget          int
	remaining       int
	resolvedOverlay []string
	sysTokCount     int
	memTokCount     int
	toolTokCount    int
	digestConsumed  bool // a runtime compaction digest replaced the older history
}

func (cb *ContextBuilder) buildRequestFromMessages(session *Session, messages []llm.Message, trailingSystemOverlay []string) *llm.Request {
	st := cb.injectPreamble(session, trailingSystemOverlay)

	// Runtime compaction digest consumption (intelligent-parallel-compaction-engine):
	// when a fresh per-session digest is available, replace the older history with the
	// proof-backed digest (load-bearing facts guaranteed) and keep every message after
	// the covered prefix verbatim. This reduces runtime context with the engine's
	// fact-preservation guarantee instead of the lossy SmartCompress fallback.
	if cb.digestProvider != nil && session != nil {
		if dg, srcCount, ok := cb.digestProvider(session.ID); ok {
			if spliced, used := consumeDigest(messages, dg, srcCount); used {
				messages = spliced
				st.digestConsumed = true
			}
		}
	}

	currentTopicMsgs, topicAnchors, topicSummaries := cb.selectTopicContext(messages, st)

	stage := stageFromExcess(float64(cb.sumMessageTokens(currentTopicMsgs)) / float64(max(st.remaining, 1)))
	historyMessages := cb.selectHistory(currentTopicMsgs, stage, st)

	return cb.assembleRequest(session, st, topicAnchors, topicSummaries, historyMessages)
}

// injectPreamble builds the system-message preamble (system prompt, memory,
// memory index, ambient notes, tool defs, tool catalog) and resolves the
// trailing overlay, returning the seeded build state with budget accounting.
func (cb *ContextBuilder) injectPreamble(session *Session, trailingSystemOverlay []string) *buildState {
	st := &buildState{budget: cb.config.effectiveBudget()}

	// Always include system prompt.
	if cb.systemPrompt != "" {
		st.sysTokCount = cb.estimateTokens(cb.systemPrompt)

		// Personality cap: if system prompt exceeds soul_max_pct of budget,
		// expand budget up to L3 max so history/memory aren't starved.
		// Matches Rust: soul_max_context_pct enforcement.
		if cb.config.SoulMaxContextPct > 0 {
			soulCap := int(float64(st.budget) * cb.config.SoulMaxContextPct)
			if st.sysTokCount > soulCap && cb.config.BudgetConfig != nil {
				needed := int(float64(st.sysTokCount) / cb.config.SoulMaxContextPct)
				l3Max := cb.config.BudgetConfig.L3
				if needed > l3Max {
					needed = l3Max
				}
				if needed > st.budget {
					st.budget = needed
				}
			}
		}

		st.result = append(st.result, llm.Message{Role: "system", Content: cb.systemPrompt, ContextKind: llm.ContextKindSystem})
	}

	// Inject memory (capped at 25% of budget, matching Rust: l0 / 4).
	// Memory is always present — buildAgentContext guarantees at least an
	// orientation block even when retrieval returns empty.
	//
	// v1.0.6 SYS-01-003 remediation: over-budget memory is now compacted
	// through memory.CompactText (Rust-parity port of compact_text in
	// roboticus-agent/src/compaction.rs), which drops lowest-priority
	// bullets first and preserves section headers. Pre-v1.0.6 this path
	// did `cb.memory[:maxChars] + "...[truncated]"` — a char-count cut
	// that silently discarded whatever happened to sit at the tail and
	// could split multi-byte characters mid-rune.
	//
	// If CompactText returns an empty string for a non-empty input (the
	// budget was too small for even one bullet + header), we skip
	// injection entirely rather than emit an empty memory message. An
	// empty system message is worse than no message — it tells the
	// model "memory is intentionally blank."
	memCap := residentMemoryCap(st.budget)
	if cb.memory != "" {
		memTokens := cb.estimateTokens(cb.memory)
		if memTokens > memCap {
			cb.memory = memory.CompactText(cb.memory, memCap)
			memTokens = cb.estimateTokens(cb.memory)
		}
		if cb.memory != "" {
			st.memTokCount = memTokens
			st.result = append(st.result, llm.Message{Role: "system", Content: cb.memory, ContextKind: llm.ContextKindMemory})
		}
	}

	// Inject memory index (lightweight recall list for recall_memory tool).
	if cb.memoryIndex != "" {
		indexTokens := cb.estimateTokens(cb.memoryIndex)
		st.memTokCount += indexTokens
		st.result = append(st.result, llm.Message{Role: "system", Content: cb.memoryIndex, ContextKind: llm.ContextKindMemoryIndex})
	}

	// Inject ambient system notes queued by pipeline stages
	// (hippocampus summary, checkpoint restore, diagnostics). Each note
	// goes in as its own system message — matches Rust's
	// context_builder.rs:356-369 which emits the hippocampus summary
	// as a separate UnifiedMessage rather than concatenating it to the
	// main system prompt. Empty notes were rejected at AppendSystemNote
	// time, so every surviving entry reaches the model.
	for _, note := range cb.systemNotes {
		st.memTokCount += cb.estimateTokens(note)
		st.result = append(st.result, llm.Message{Role: "system", Content: note, ContextKind: llm.ContextKindAmbient})
	}

	// Prefer the session's current selected tools so mid-turn request_tools
	// hydration is reflected on the next iteration. Falls back to the statically
	// set toolDefs when the session has no per-turn selection.
	if sel := session.SelectedToolDefs(); len(sel) > 0 {
		cb.toolDefs = sel
	}

	// Account for tool definitions in the token budget. The chat template inlines
	// every selected tool's FULL JSON schema into the system block, so the real cost
	// is ~1-1.5K tokens per hydrated tool (not the ~100-200 an earlier comment
	// assumed), and a hydration-heavy turn's tool preamble can dominate the budget.
	for _, td := range cb.toolDefs {
		st.toolTokCount += cb.estimateTokens(td.Function.Name + td.Function.Description + string(td.Function.Parameters))
	}

	// Backstop: cap the hydrated tool-schema preamble against the budget so the
	// assembled prompt can never overflow the model's real n_ctx. Floor inviolable;
	// evicted tools stay in the catalog for re-hydration (see context_tool_budget.go).
	cb.boundToolPreamble(st)

	// Inject tool catalog (thin name+description list for request_tools hydration).
	// Token-capped at budget/8; compacted if oversized. Counted in toolTokCount so
	// budget accounting includes the catalog overhead before remaining is computed.
	// Injected into result here (adjacent to memoryIndex above) so it appears in
	// the system-message preamble before conversation history.
	if cb.toolCatalog != "" {
		catalog := cb.toolCatalog
		if catTokens := cb.estimateTokens(catalog); catTokens > st.budget/8 {
			catalog = memory.CompactText(catalog, st.budget/8)
		}
		if strings.TrimSpace(catalog) != "" {
			st.toolTokCount += cb.estimateTokens(catalog)
			st.result = append(st.result, llm.Message{Role: "system", Content: catalog, ContextKind: llm.ContextKindToolCatalog})
		}
	}

	// Per-turn dynamic grounding tail: injected as its OWN system message AFTER the tool
	// catalog so the byte-stable static framework (system prompt + notes + catalog) stays a
	// clean cacheable prefix. This is the inter-message split that lets llama.cpp reuse the
	// whole static prefix cross-turn — the pre-fix code concatenated this tail into the system
	// prompt, so a per-turn change (Local time ticking) diverged msg[0] and capped the prefix
	// cache mid-message (Duncan+Neufreund recorded-state RCA). Placed before topic anchors /
	// history / user so it is the first per-turn-varying message — exactly the cache boundary.
	if strings.TrimSpace(cb.dynamicGroundingTail) != "" {
		st.sysTokCount += cb.estimateTokens(cb.dynamicGroundingTail)
		st.result = append(st.result, llm.Message{Role: "system", Content: cb.dynamicGroundingTail, ContextKind: llm.ContextKindDynamicGrounding})
	}

	overlayTokCount := cb.resolveTrailingOverlay(session, trailingSystemOverlay, st)
	st.remaining = st.budget - st.sysTokCount - st.memTokCount - st.toolTokCount - overlayTokCount
	return st
}

// resolveTrailingOverlay resolves the trailing system overlay (reflect /
// continuation brief) into st.resolvedOverlay, compacting oversized notes, and
// returns the total overlay token count.
//
// We resolve overlay text up-front so its token cost participates in the same
// budget accounting path as memory and ambient system notes, which means an
// oversized brief naturally shrinks history during the chunk-selection loop
// rather than overflowing the request.
//
// Defensive guard (plan §"As a defensive guard"): any single overlay note whose
// token count exceeds half the resolved budget is compacted through
// memory.CompactText (preserves bullets and section headers) so an extreme brief
// cannot crowd out the entire conversation. Empty / whitespace-only entries are
// dropped silently — upstream callers occasionally pass an empty instruction
// string when the artifact has no finalization text.
func (cb *ContextBuilder) resolveTrailingOverlay(session *Session, trailingSystemOverlay []string, st *buildState) int {
	overlayInputs := make([]string, 0, len(trailingSystemOverlay)+1)
	if note := session.TurnExecutionNote(); strings.TrimSpace(note) != "" {
		overlayInputs = append(overlayInputs, note)
	}
	overlayInputs = append(overlayInputs, trailingSystemOverlay...)

	st.resolvedOverlay = make([]string, 0, len(overlayInputs))
	overlayTokCount := 0
	overlayCap := st.budget / 2
	for _, note := range overlayInputs {
		if strings.TrimSpace(note) == "" {
			continue
		}
		noteTokens := cb.estimateTokens(note)
		if overlayCap > 0 && noteTokens > overlayCap {
			compacted := memory.CompactText(note, overlayCap)
			if compacted == "" {
				log.Warn().
					Int("note_tokens", noteTokens).
					Int("overlay_cap", overlayCap).
					Msg("trailing system overlay note compacted to empty; dropping note rather than emitting an intentionally-blank system message")
				continue
			}
			note = compacted
			noteTokens = cb.estimateTokens(note)
		}
		st.resolvedOverlay = append(st.resolvedOverlay, note)
		overlayTokCount += noteTokens
	}
	return overlayTokCount
}

// selectTopicContext partitions messages by current topic, selects the most
// useful off-topic summaries and current-session topic anchors, and decrements
// st.remaining by their token cost. It returns the current-topic messages and
// the selected anchor/summary continuity messages.
func (cb *ContextBuilder) selectTopicContext(messages []llm.Message, st *buildState) (currentTopicMsgs, topicAnchors, topicSummaries []llm.Message) {
	// Topic-aware compression (Rust parity): partition messages by topic.
	// Off-topic blocks get summarized; current-topic messages kept in full.
	// Propagate each turn's topic onto its untagged user message(s). In
	// production only ASSISTANT messages are topic-tagged (user messages are
	// added with an empty tag via AddUserMessage), and chunkConversationMessages
	// chunks each message separately — so the user half of every turn is an
	// untagged chunk, and PartitionByTopic (which treats untagged chunks as
	// current-topic) could NEVER isolate a stale user line. That dead isolation
	// is the monolith-session history-bleed root cause: a long/dormant session
	// raw-replayed stale, topically-unrelated user content into unrelated turns.
	// With each turn's topic propagated onto its user message, off-topic blocks
	// summarize correctly. The trailing current-turn user message has no response
	// yet and stays untagged (correctly treated as current-topic).
	messages = propagateTurnTopics(messages)

	currentTopic := ""
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "user" && messages[i].TopicTag != "" {
			currentTopic = messages[i].TopicTag
			break
		}
	}

	currentTopicMsgs, offTopicBlocks := PartitionByTopic(messages, currentTopic)

	latestUserContent := ""
	for i := len(currentTopicMsgs) - 1; i >= 0; i-- {
		if currentTopicMsgs[i].Role == "user" {
			latestUserContent = currentTopicMsgs[i].Content
			break
		}
	}

	// Inject only the most useful off-topic summaries. These are continuity
	// hints, not mandatory context bulk, so they are relevance-ranked and
	// capped before they can crowd out active task evidence.
	topicContinuityBudget := topicSummaryTokenBudget(st.remaining, st.budget)
	topicAnchors = cb.selectCurrentSessionTopicAnchors(messages, latestUserContent, topicContinuityBudget/2)
	anchorTokens := 0
	for _, a := range topicAnchors {
		anchorTokens += cb.estimateTokens(a.Content)
	}
	topicSummaries = cb.selectTopicSummaries(offTopicBlocks, latestUserContent, topicContinuityBudget-anchorTokens)

	// Use current-topic messages for the main history budget.
	// Off-topic summaries are prepended (small, fixed cost).
	summaryTokens := 0
	for _, a := range topicAnchors {
		summaryTokens += cb.estimateTokens(a.Content)
	}
	for _, s := range topicSummaries {
		summaryTokens += cb.estimateTokens(s.Content)
	}
	st.remaining -= summaryTokens
	return currentTopicMsgs, topicAnchors, topicSummaries
}

// sumMessageTokens returns the total estimated token cost of the message
// contents (current-topic only) used to select the compaction stage.
func (cb *ContextBuilder) sumMessageTokens(msgs []llm.Message) int {
	total := 0
	for _, m := range msgs {
		total += cb.estimateTokens(m.Content)
	}
	return total
}

// selectHistory loads current-topic messages newest-first within the remaining
// budget at the given compaction stage and injects the anti-fade reminder.
//
// CRITICAL INVARIANT (v1.0.6 fix): the LATEST USER MESSAGE must ALWAYS be
// included, even when the budget is tight. Pre-v1.0.6 this loop blindly broke at
// the first over-budget message, which meant when the system prompt + memory +
// tool defs ate the entire budget (system prompt ~2200 tok + memory cap ~2048
// tok + 45 tool defs ~4500 tok = ~8750 tok against an 8192 budget →
// `remaining = -556`), historyMessages stayed empty AND THE LLM NEVER SAW THE
// USER'S PROMPT. The agent's response was then "the user has not provided
// instructions" — exactly the behavioral pattern that surfaced in the v1.0.6
// cache-cleared soak run for 6 of 10 scenarios.
//
// The fix has two parts:
//
//	(a) Identify the index of the latest user message in currentTopicMsgs so we
//	    never break before including it.
//	(b) When budget runs out partway through history, drop OLDER messages first
//	    while keeping the latest user message — that's the message the user is
//	    actively waiting for a response to; older history is context that helps
//	    but is not the request.
func (cb *ContextBuilder) selectHistory(currentTopicMsgs []llm.Message, stage CompactionStage, st *buildState) []llm.Message {
	chunks := chunkConversationMessages(currentTopicMsgs)
	var selectedChunks [][]llm.Message
	usedTokens := 0

	latestUserChunkIdx := -1
	for i := len(chunks) - 1; i >= 0; i-- {
		if chunkContainsLatestUser(chunks[i]) {
			latestUserChunkIdx = i
			break
		}
	}

	for i := len(chunks) - 1; i >= 0; i-- {
		chunk := chunks[i]
		chunkMessages := make([]llm.Message, 0, len(chunk.Messages))
		chunkTokens := 0

		for _, m := range chunk.Messages {
			content := cb.compact(m, stage)
			if i == latestUserChunkIdx && m.Role == "user" {
				content = m.Content
			}
			if strings.TrimSpace(content) == "" && len(m.ToolCalls) == 0 && m.ToolCallID == "" {
				continue
			}
			contextKind := llm.ContextKindHistory
			if i == latestUserChunkIdx && m.Role == "user" {
				contextKind = llm.ContextKindCurrentUser
			}
			chunkMessages = append(chunkMessages, llm.Message{
				Role:             m.Role,
				Content:          content,
				ContentParts:     m.ContentParts,
				ReasoningContent: m.ReasoningContent,
				ToolCalls:        m.ToolCalls,
				ToolCallID:       m.ToolCallID,
				Name:             m.Name,
				Metadata:         m.Metadata,
				ContextKind:      contextKind,
			})
			chunkTokens += cb.estimateTokens(content)
		}
		if len(chunkMessages) == 0 {
			continue
		}

		if i >= latestUserChunkIdx && latestUserChunkIdx >= 0 {
			if usedTokens+chunkTokens > st.remaining {
				log.Warn().
					Int("budget", st.remaining).
					Int("used", usedTokens).
					Int("current_turn_tokens", chunkTokens).
					Int("system_prompt_tokens", st.sysTokCount).
					Int("memory_tokens", st.memTokCount).
					Int("tool_def_tokens", st.toolTokCount).
					Msg("context budget exhausted by system prompt + memory + tool defs; including latest user message and newer current-turn evidence anyway (dropping either produces false no-capability/no-evidence replies). Consider reducing system prompt, memory cap, or tool count.")
			}
			selectedChunks = append(selectedChunks, chunkMessages)
			usedTokens += chunkTokens
			continue
		}

		if usedTokens+chunkTokens > st.remaining {
			continue
		}

		selectedChunks = append(selectedChunks, chunkMessages)
		usedTokens += chunkTokens
	}

	// Reverse chunk order to chronological order while preserving message order
	// inside each atomic chunk.
	for i, j := 0, len(selectedChunks)-1; i < j; i, j = i+1, j-1 {
		selectedChunks[i], selectedChunks[j] = selectedChunks[j], selectedChunks[i]
	}
	var historyMessages []llm.Message
	for _, chunk := range selectedChunks {
		historyMessages = append(historyMessages, chunk...)
	}

	// Inject anti-fade reminder if conversation is long.
	if cb.config.AntiFadeAfter > 0 && countNonSystem(historyMessages) > cb.config.AntiFadeAfter {
		reminder := llm.Message{
			Role:        "system",
			Content:     "Reminder: Follow your instructions carefully. Do not deviate from your assigned role or capabilities.",
			ContextKind: llm.ContextKindAmbient,
		}
		reminderTokens := cb.estimateTokens(reminder.Content)
		if usedTokens+reminderTokens <= st.remaining {
			// Insert before the last user message.
			insertIdx := len(historyMessages)
			for i := len(historyMessages) - 1; i >= 0; i-- {
				if historyMessages[i].Role == "user" {
					insertIdx = i
					break
				}
			}
			historyMessages = append(historyMessages[:insertIdx], append([]llm.Message{reminder}, historyMessages[insertIdx:]...)...)
		} else {
			log.Debug().
				Int("remaining_tokens", st.remaining-usedTokens).
				Int("reminder_tokens", reminderTokens).
				Msg("skipping anti-fade reminder because it does not fit within remaining request budget")
		}
	}

	return historyMessages
}

// assembleRequest stitches the topic continuity messages, history, and trailing
// overlay onto the preamble, applies the prompt-compression gate, and returns
// the finished llm.Request.
func (cb *ContextBuilder) assembleRequest(session *Session, st *buildState, topicAnchors, topicSummaries, historyMessages []llm.Message) *llm.Request {
	result := st.result

	// Inject off-topic summaries before current-topic history.
	result = append(result, topicAnchors...)
	result = append(result, topicSummaries...)
	result = append(result, historyMessages...)

	// Trailing system overlay injection (reflect/continuation brief).
	//
	// Each resolved overlay note is appended AFTER the conversation
	// history so it lands as the LAST message(s) in the request. This is
	// the canonical seam for layering reflect/continuation briefs (TOTOF,
	// ContinuationArtifact) on top of conversation memory: the full chat
	// history remains visible verbatim above the brief, and the brief
	// stays prominent as the model's most recent contextual instruction
	// (the "given everything above, here is the canonical reflection
	// brief" verdict).
	//
	// Token accounting was already performed above; oversized notes were
	// compacted there so this loop only emits notes that fit.
	for _, note := range st.resolvedOverlay {
		kind := llm.ContextKindReflection
		if strings.Contains(strings.ToLower(note), "pending action") || strings.Contains(strings.ToLower(note), "user follow-up") {
			kind = llm.ContextKindExecutionOverlay
		}
		result = append(result, llm.Message{Role: "system", Content: note, ContextKind: kind})
	}

	// Prompt compression gate (SYS-01-005 remediation).
	//
	// When the operator has enabled compression in core.CacheConfig
	// (plumbed into ContextConfig at adapter construction), we run
	// the Rust-parity CompressContextMessages pass over the fully
	// assembled message slice — the last user message is preserved
	// verbatim (it's the query we want the model to answer), every
	// other message over ~200 chars gets rewritten through
	// llm.SmartCompress at CompressionTargetRatio.
	//
	// Rust gate anchor: context_builder.rs:436-445.
	//
	// The gate intentionally operates on `result` in place after all
	// upstream stages (tool pruning, memory compaction, hippocampus
	// summary, topic partitioning, anti-fade reminder) have landed
	// their contributions. That ordering matches Rust's arrangement
	// and preserves one clear invariant: compression never deletes
	// messages or moves them, so the index of every pipeline-injected
	// system note is unchanged after compression runs.
	//
	// Zero or unset CompressionTargetRatio is treated as 0.6 so
	// operators who flip on PromptCompression without tuning the
	// ratio get a sensible default rather than the "clamp to 0.1"
	// floor SmartCompress would otherwise apply.
	if cb.config.PromptCompression && !st.digestConsumed {
		ratio := cb.config.CompressionTargetRatio
		if ratio <= 0 {
			ratio = 0.6
		}
		CompressContextMessages(result, ratio)
	}

	return &llm.Request{
		Messages:       result,
		Tools:          cb.toolDefs,
		ToolChoice:     requiredToolChoice(session, cb.toolDefs),
		MaxTokens:      cb.completionBudget(result),
		ContextBudget:  st.budget,
		IntentClass:    llmIntentClassForSession(session),
		AgentRole:      session.AgentRole(),
		TurnWeight:     session.TurnWeight(),
		TaskIntent:     session.TaskIntent(),
		TaskComplexity: session.TaskComplexity(),
	}
}
