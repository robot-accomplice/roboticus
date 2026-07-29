// Code organization: part of package agent, split from context_request.go (~500-line cap):
// the topic-selection, history-selection, and final request-assembly phases of the builder.
package agent

import (
	"fmt"
	"slices"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/llm"
)

// defaultCompressionTargetRatio is the ratio used when an operator turns
// PromptCompression on without tuning it. Unset must not fall through to
// SmartCompress's 0.1 clamp: that discards nine tenths of the prompt for someone who
// only asked for compression to be enabled, which reads as the framework losing
// context rather than obeying a setting.
const defaultCompressionTargetRatio = 0.6

// responseSpaceTightThreshold: below this many tokens of response headroom the shaping hint
// fires to keep the answer brief. Above it there is ample room, and advertising a large budget
// would invite verbosity -- the opposite of the intent -- so no hint is emitted. A small
// multiple of the floor; soak-tuned.
const responseSpaceTightThreshold = 4 * minCompletionBudget

// responseSpaceShaping returns a soft, size-aware system directive that keeps the answer
// complete-but-brief when response headroom is genuinely tight. Length is controlled by this
// generation-time shaping, not a hard max_tokens guillotine (which severed in-flight output).
// Returns ok=false when the window is unknown (no reliable budget) or headroom is ample.
func (cb *ContextBuilder) responseSpaceShaping(messages []llm.Message) (llm.Message, bool) {
	headroom := cb.completionBudget(messages)
	if headroom <= 0 || headroom > responseSpaceTightThreshold {
		return llm.Message{}, false
	}
	content := fmt.Sprintf("[Response space is limited this turn (about %d tokens remain). Give a complete, "+
		"self-contained answer, but be brief and skip preamble.]", headroom)
	return llm.Message{Role: "system", Content: content, ContextKind: llm.ContextKindExecutionOverlay}, true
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
	for _, currentTopicMsg := range slices.Backward(currentTopicMsgs) {
		if currentTopicMsg.Role == "user" {
			latestUserContent = currentTopicMsg.Content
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
	for i, chunk := range slices.Backward(chunks) {
		if chunkContainsLatestUser(chunk) {
			latestUserChunkIdx = i
			break
		}
	}

	for i, chunk := range slices.Backward(chunks) {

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
			for i, historyMessage := range slices.Backward(historyMessages) {
				if historyMessage.Role == "user" {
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

	// Dynamic grounding (per-inference local time + selected-tool count + proof obligations)
	// is emitted LAST — after the conversation history and any trailing overlay — so its
	// per-inference change (the timestamp) invalidates only the final tokens. This lets the
	// static preamble AND the growing history reuse the llama.cpp KV cache across a turn's
	// ReAct inferences and across turns; only the grounding + current turn re-prefill. Placing
	// it before the history (the prior arrangement) capped reuse at the static prefix and
	// re-prefilled the whole history every inference — the dominant local-host latency
	// (recorded-state RCA). Recency also helps: the model reads fresh grounding right before it
	// answers. Token cost was accounted in injectPreamble so the budget is unchanged.
	if strings.TrimSpace(cb.dynamicGroundingTail) != "" {
		result = append(result, llm.Message{Role: "system", Content: cb.dynamicGroundingTail, ContextKind: llm.ContextKindDynamicGrounding})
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
	// Rust gate anchor: the Rust implementation.
	//
	// The gate intentionally operates on `result` in place after all
	// upstream stages (tool pruning, memory compaction, hippocampus
	// summary, topic partitioning, anti-fade reminder) have landed
	// their contributions. That ordering matches Rust's arrangement
	// and preserves one clear invariant: compression never deletes
	// messages or moves them, so the index of every pipeline-injected
	// system note is unchanged after compression runs.
	//
	if cb.config.PromptCompression && !st.digestConsumed {
		ratio := cb.config.CompressionTargetRatio
		if ratio <= 0 {
			ratio = defaultCompressionTargetRatio
		}
		CompressContextMessages(result, ratio)
	}

	// Length is controlled by generation-time SHAPING, not a hard max_tokens guillotine (which
	// severed in-flight output before it reached an answer). Default no-limit; when response
	// headroom is genuinely tight a soft size-aware directive keeps the answer complete-but-brief.
	// Injected after compression so the directive is never compressed away.
	if msg, ok := cb.responseSpaceShaping(result); ok {
		result = append(result, msg)
	}

	return &llm.Request{
		Messages:       result,
		Tools:          cb.toolDefs,
		ToolChoice:     requiredToolChoice(session, cb.toolDefs),
		MaxTokens:      0, // no-limit: length is shaped in-prompt, not capped
		ContextBudget:  st.budget,
		IntentClass:    llmIntentClassForSession(session),
		AgentRole:      session.AgentRole(),
		TurnWeight:     session.TurnWeight(),
		TaskIntent:     session.TaskIntent(),
		TaskComplexity: session.TaskComplexity(),
	}
}
