// Code organization: part of package agent, split from context_request.go (~500-line cap):
// the topic-selection, history-selection, and final request-assembly phases of the builder.
package agent

import (
	"fmt"
	"slices"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/internal/llm"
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
	// chunks each message separately, so the user half of every turn is an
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

	currentTopicMsgs, offTopicBlocks := partitionEarlierSittingsByTopic(messages, currentTopic)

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

// currentTurnEvidenceElision announces that the OLDEST tool results of the current turn were
// dropped to keep the request inside the model's window. It exists because the alternative to a
// bounded request is not a richer one, it is a rejected one, and because evidence that
// disappears without a word is indistinguishable, to the model, from a tool that returned
// nothing. Declaring the elision keeps the bound honest: the results were moved to the durable
// tool_calls ledger, not lost, so the model is pointed at recall_memory rather than left to infer
// that the calls produced nothing, or to run them again for their side effects.
const currentTurnEvidenceElision = "[Some earlier tool results from this turn were removed to stay within the context window. Those tools RAN and returned output, and the output is still stored: call recall_memory with the tool_call_id shown on a step to retrieve it. Do not treat the absence as a finding, and do not re-run a tool merely to see its result again.]"

// toolResultStub is the one-line stand-in for an elided tool result. It preserves the three facts
// a turn needs about a step it has already taken (which tool, that it RAN, and how it came out)
// so the step stays visibly complete. An omitted step is indistinguishable from a step never
// taken, and a cron turn that cannot tell the difference will redo side-effecting work.
func toolResultStub(name, callID, status string, failed bool) string {
	if strings.TrimSpace(name) == "" {
		name = "tool"
	}
	outcome := "completed successfully"
	if failed {
		outcome = "FAILED"
	}
	if strings.TrimSpace(status) != "" {
		outcome += " (" + status + ")"
	}
	// The retrieval handle is the point: the output was not lost, it was moved. It is already
	// durable in the tool_calls ledger because instrumentation requires it, so the stub names the
	// id that fetches it back. Without the handle the only way to see the result again is to run
	// the tool again, and repeating a side-effecting call is a worse outcome than a long request.
	recall := ""
	if strings.TrimSpace(callID) != "" {
		recall = " Call " + recallMemoryToolName + " with tool_call_id \"" + callID + "\" to retrieve the output."
	}
	return "[" + name + " ran earlier in this turn and " + outcome +
		". Its output was removed to stay within the context window; it is still stored." + recall +
		" The step is DONE. Do not repeat it.]"
}

// stubChunkToolResults replaces the bulk payload of a chunk's tool results with toolResultStub,
// leaving the assistant's reasoning and the tool call itself untouched, and returns the rewritten
// chunk with its recomputed cost.
//
// It is the degrade step between keeping a chunk whole and dropping it. Within a turn the result
// payloads are the only term that grows without bound; the reasoning and the call record are
// small and are exactly what tells the turn what it has already done.
func (cb *ContextBuilder) stubChunkToolResults(msgs []llm.Message) ([]llm.Message, int) {
	out := make([]llm.Message, 0, len(msgs))
	tokens := 0
	for _, m := range msgs {
		if m.Role == "tool" {
			m.Content = toolResultStub(m.Name, m.ToolCallID, m.ToolStatus, m.ToolFailed) + sideEffectStubSuffix(m)
			m.ContentParts = nil
		}
		out = append(out, m)
		tokens += cb.estimateTokens(m.Content)
	}
	return out, tokens
}

// selectHistory loads current-topic messages newest-first within the remaining
// budget, compacting prior history from the oldest end, and injects the anti-fade reminder.
//
// CRITICAL INVARIANT (v1.0.6 fix): the LATEST USER MESSAGE must ALWAYS be
// included, even when the budget is tight. Pre-v1.0.6 this loop blindly broke at
// the first over-budget message, which meant when the system prompt + memory +
// tool defs ate the entire budget (system prompt ~2200 tok + memory cap ~2048
// tok + 45 tool defs ~4500 tok = ~8750 tok against an 8192 budget →
// `remaining = -556`), historyMessages stayed empty AND THE LLM NEVER SAW THE
// USER'S PROMPT. The agent's response was then "the user has not provided
// instructions", exactly the behavioral pattern that surfaced in the v1.0.6
// cache-cleared soak run for 6 of 10 scenarios.
//
// The fix has two parts:
//
//	(a) Identify the index of the latest user message in currentTopicMsgs so we
//	    never break before including it.
//	(b) When budget runs out partway through history, drop OLDER messages first
//	    while keeping the latest user message: that's the message the user is
//	    actively waiting for a response to; older history is context that helps
//	    but is not the request.
type historySelectionState struct {
	selectedChunks         [][]llm.Message
	usedTokens             int
	latestUserChunkIdx     int
	latestUserSelectedIdx  int
	evidenceBudget         int
	floor                  EvidenceDegradeFloor
	recut                  bool
	keptNewestEvidence     bool
	elidedEvidenceChunks   int
	elidedSteps            []string
	elidedStepsOmitted     int
	stubbedEvidenceChunks  int
	truncatedNewest        bool
	newestOriginalTokens   int
	historyStage           CompactionStage
	compactedHistoryChunks int
	droppedHistoryChunks   int
}

func (cb *ContextBuilder) selectHistory(session *Session, currentTopicMsgs []llm.Message, st *buildState) []llm.Message {
	chunks := chunkConversationMessages(currentTopicMsgs)
	sel := &historySelectionState{
		latestUserChunkIdx:    findLatestUserChunkIdx(chunks),
		latestUserSelectedIdx: -1,
		evidenceBudget:        st.remaining,
		historyStage:          StageVerbatim,
	}

	// The latest user chunk ships unconditionally (the v1.0.6 invariant above), so its cost is
	// reserved BEFORE anything else competes for the budget. Without the reservation the
	// backward walk lets current-turn evidence, visited first, spend the whole budget and then
	// the unconditional user chunk pushes the request over anyway.
	if sel.latestUserChunkIdx >= 0 {
		_, reserved := cb.renderChunk(chunks[sel.latestUserChunkIdx], sel.latestUserChunkIdx, sel.latestUserChunkIdx, StageVerbatim)
		// The elision marker is injected after selection, so its cost is reserved here too.
		// Unreserved, it pushed the assembled request back over the budget the elision had just
		// brought it under: a bound that pays for its own announcement out of nothing.
		sel.evidenceBudget -= reserved + cb.elisionNoteReserve(chunks, sel.latestUserChunkIdx)
	}
	sel.floor, sel.recut = cb.planEvidenceFloor(session, chunks, sel.latestUserChunkIdx, sel.evidenceBudget)

	for i, chunk := range slices.Backward(chunks) {
		cb.selectHistoryChunk(chunks, i, chunk, sel)
	}
	logHistorySelectionDegradation(sel, st)

	if sel.elidedEvidenceChunks > 0 && sel.latestUserSelectedIdx >= 0 {
		marker := []llm.Message{{
			Role:        "system",
			Content:     elisionNote(sel.elidedSteps, sel.elidedStepsOmitted),
			ContextKind: llm.ContextKindAmbient,
		}}
		sel.selectedChunks = slices.Insert(sel.selectedChunks, sel.latestUserSelectedIdx, marker)
	}

	historyMessages := flattenReversedChunks(sel.selectedChunks)
	// The trimming above can drop a chunk holding a tool RESULT while keeping the message that
	// called it, which makes the request invalid and gets it rejected outright. Enforced after the
	// walk rather than inside it: this is the last point before the history is handed on, and the
	// pair can come apart in more than one way. See dropOrphanedToolCalls.
	historyMessages = dropOrphanedToolCalls(historyMessages)
	return cb.maybeInjectAntiFadeReminder(historyMessages, sel.usedTokens, st.remaining)
}

func findLatestUserChunkIdx(chunks []conversationChunk) int {
	for i, chunk := range slices.Backward(chunks) {
		if chunkContainsLatestUser(chunk) {
			return i
		}
	}
	return -1
}

func (cb *ContextBuilder) selectHistoryChunk(chunks []conversationChunk, i int, chunk conversationChunk, sel *historySelectionState) {
	chunkMessages, chunkTokens := cb.renderChunk(chunk, i, sel.latestUserChunkIdx, StageVerbatim)
	if len(chunkMessages) == 0 {
		return
	}
	// The latest user message itself: inviolable, and already reserved for.
	if i == sel.latestUserChunkIdx {
		sel.latestUserSelectedIdx = len(sel.selectedChunks)
		sel.selectedChunks = append(sel.selectedChunks, chunkMessages)
		sel.usedTokens += chunkTokens
		return
	}
	if i > sel.latestUserChunkIdx && sel.latestUserChunkIdx >= 0 {
		cb.selectCurrentTurnEvidenceChunk(chunks, i, chunk, chunkMessages, chunkTokens, sel)
		return
	}
	cb.selectPriorHistoryChunk(i, chunk, chunkMessages, chunkTokens, sel)
}

func (cb *ContextBuilder) selectCurrentTurnEvidenceChunk(chunks []conversationChunk, i int, chunk conversationChunk, chunkMessages []llm.Message, chunkTokens int, sel *historySelectionState) {
	// The turn's floor degrades the same oldest chunks on every call (planEvidenceFloor);
	// the budget checks below remain the guarantee that the request fits.
	ordinal := i - sel.latestUserChunkIdx - 1
	forceStub, forceElide := ordinal < sel.floor.Stubbed, ordinal < sel.floor.Elided
	if !sel.keptNewestEvidence && sel.usedTokens+chunkTokens > sel.evidenceBudget {
		// Inviolable is not unbounded: the newest chunk is cut to fit (boundNewestEvidence).
		sel.truncatedNewest, sel.newestOriginalTokens = true, chunkTokens
		chunkMessages, chunkTokens = cb.boundNewestEvidence(chunks, chunkMessages, sel.latestUserChunkIdx, i, StageVerbatim, sel.evidenceBudget-sel.usedTokens)
	} else if sel.keptNewestEvidence && (forceStub || sel.usedTokens+chunkTokens > sel.evidenceBudget) {
		// Degrade before evicting. A cron turn must keep what it is meant to do,
		// what it reasoned, what it invoked, and how each step came out; the only
		// term that actually GROWS is the raw result payload. So drop that first
		// and keep the assistant's reasoning and the tool-call record intact.
		chunkMessages, chunkTokens = cb.stubChunkToolResults(chunkMessages)
		if forceElide || sel.usedTokens+chunkTokens > sel.evidenceBudget {
			sel.elidedEvidenceChunks++
			recordElidedSteps(chunk.Messages, sel)
			return
		}
		sel.stubbedEvidenceChunks++
	}
	sel.keptNewestEvidence = true
	sel.selectedChunks = append(sel.selectedChunks, chunkMessages)
	sel.usedTokens += chunkTokens
}

func recordElidedSteps(msgs []llm.Message, sel *historySelectionState) {
	for _, s := range elidedSideEffectSteps(msgs) {
		if len(sel.elidedSteps) < maxListedElidedSteps {
			sel.elidedSteps = append(sel.elidedSteps, s)
		} else {
			sel.elidedStepsOmitted++
		}
	}
}

func (cb *ContextBuilder) selectPriorHistoryChunk(i int, chunk conversationChunk, chunkMessages []llm.Message, chunkTokens int, sel *historySelectionState) {
	// Prior history, walked newest-first. Each chunk ships at the weakest compaction stage
	// that fits, and never weaker than a newer chunk, so the history degrades from the
	// oldest end: newest verbatim, then compressed, then topic lines, then the outline.
	for sel.usedTokens+chunkTokens > sel.evidenceBudget && sel.historyStage < StageSkeleton {
		sel.historyStage++
		chunkMessages, chunkTokens = cb.renderChunk(chunk, i, sel.latestUserChunkIdx, sel.historyStage)
	}
	if sel.historyStage > StageVerbatim && len(chunkMessages) > 0 && sel.usedTokens+chunkTokens <= sel.evidenceBudget {
		sel.compactedHistoryChunks++
	}
	if len(chunkMessages) == 0 || sel.usedTokens+chunkTokens > sel.evidenceBudget {
		sel.droppedHistoryChunks++
		return
	}
	sel.selectedChunks = append(sel.selectedChunks, chunkMessages)
	sel.usedTokens += chunkTokens
}

func logHistorySelectionDegradation(sel *historySelectionState, st *buildState) {
	if sel.compactedHistoryChunks > 0 || sel.droppedHistoryChunks > 0 {
		log.Info().
			Int("history_stage", int(sel.historyStage)).
			Int("compacted_history_chunks", sel.compactedHistoryChunks).
			Int("dropped_history_chunks", sel.droppedHistoryChunks).
			Int("evidence_budget", sel.evidenceBudget).
			Int("used", sel.usedTokens).
			Msg("prior history exceeded the input budget; compacted the oldest chunks first (newest stay verbatim while they fit) and dropped what fits at no stage")
	}
	if sel.elidedEvidenceChunks > 0 || sel.stubbedEvidenceChunks > 0 || sel.truncatedNewest {
		log.Warn().
			Int("stubbed_evidence_chunks", sel.stubbedEvidenceChunks).
			Int("floor_stubbed", sel.floor.Stubbed).
			Int("floor_elided", sel.floor.Elided).
			Bool("floor_recut", sel.recut).
			Int("elided_evidence_chunks", sel.elidedEvidenceChunks).
			Bool("truncated_newest_evidence", sel.truncatedNewest).
			Int("newest_evidence_original_tokens", sel.newestOriginalTokens).
			Int("budget", st.remaining).
			Int("evidence_budget", sel.evidenceBudget).
			Int("used", sel.usedTokens).
			Int("system_prompt_tokens", st.sysTokCount).
			Int("memory_tokens", st.memTokCount).
			Int("tool_def_tokens", st.toolTokCount).
			Msg("current-turn evidence exceeded the input budget; degraded the OLDEST steps to keep the request inside the model's window (stubbed = result payload replaced by its outcome, step still visible; elided = chunk dropped entirely and declared to the model). The latest user message is never touched; the newest evidence is never dropped, only cut to its head when it alone would overflow (truncated_newest_evidence).")
	}
}

func flattenReversedChunks(selectedChunks [][]llm.Message) []llm.Message {
	// Reverse chunk order to chronological order while preserving message order
	// inside each atomic chunk.
	for i, j := 0, len(selectedChunks)-1; i < j; i, j = i+1, j-1 {
		selectedChunks[i], selectedChunks[j] = selectedChunks[j], selectedChunks[i]
	}
	var historyMessages []llm.Message
	for _, chunk := range selectedChunks {
		historyMessages = append(historyMessages, chunk...)
	}
	return historyMessages
}

func (cb *ContextBuilder) maybeInjectAntiFadeReminder(historyMessages []llm.Message, usedTokens, remainingBudget int) []llm.Message {
	// Inject anti-fade reminder if conversation is long. Count only the history BEFORE the latest
	// user message: the current turn's tool rounds must not switch the reminder on part-way through
	// the turn, because inserting it changes the prompt at the user message and the local server then
	// re-reads everything after it (KOP-398: the 32->40 round of a 308 s loyd turn).
	insertIdx := len(historyMessages)
	for i, historyMessage := range slices.Backward(historyMessages) {
		if historyMessage.Role == "user" {
			insertIdx = i
			break
		}
	}
	if cb.config.AntiFadeAfter <= 0 || countNonSystem(historyMessages[:insertIdx]) <= cb.config.AntiFadeAfter {
		return historyMessages
	}
	reminder := llm.Message{
		Role:        "system",
		Content:     "Reminder: Follow your instructions carefully. Do not deviate from your assigned role or capabilities.",
		ContextKind: llm.ContextKindAmbient,
	}
	reminderTokens := cb.estimateTokens(reminder.Content)
	if usedTokens+reminderTokens <= remainingBudget {
		return append(historyMessages[:insertIdx], append([]llm.Message{reminder}, historyMessages[insertIdx:]...)...)
	}
	log.Debug().
		Int("remaining_tokens", remainingBudget-usedTokens).
		Int("reminder_tokens", reminderTokens).
		Msg("skipping anti-fade reminder because it does not fit within remaining request budget")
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
	// The per-turn session notes go right after the first exchange of the current turn (or after
	// the user message when the turn has no exchange yet), a fixed anchor that keeps each call a byte
	// prefix of the next. The loop's continuation brief and the output-contract note change or must
	// be read last, so they go at the tail, where a change costs only the note (placeOverlayNotes).
	// The full history stays visible verbatim. Token accounting was already
	// performed above; oversized notes were compacted there so this loop only emits notes that fit.
	notes := make([]llm.Message, 0, len(st.resolvedOverlay))
	for _, note := range st.resolvedOverlay {
		kind := llm.ContextKindReflection
		if strings.Contains(strings.ToLower(note), "pending action") || strings.Contains(strings.ToLower(note), "user follow-up") {
			kind = llm.ContextKindExecutionOverlay
		}
		notes = append(notes, llm.Message{Role: "system", Content: note, ContextKind: kind})
	}
	result = placeOverlayNotes(result, notes, st.anchoredOverlay)

	// Dynamic grounding goes in front of the turn's user message on every call, because the
	// model must read the tool list before the task and a fixed position keeps the KV prefix.
	// Why, with the measurements: placeDynamicGrounding. Token cost was accounted in
	// injectPreamble.
	if strings.TrimSpace(cb.dynamicGroundingTail) != "" {
		grounding := llm.Message{Role: "system", Content: cb.dynamicGroundingTail, ContextKind: llm.ContextKindDynamicGrounding}
		result = placeDynamicGrounding(result, grounding)
	}

	// Prompt compression gate (SYS-01-005 remediation).
	//
	// When the operator has enabled compression in core.CacheConfig
	// (plumbed into ContextConfig at adapter construction), we run
	// the Rust-parity CompressContextMessages pass over the fully
	// assembled message slice: the last user message is preserved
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

	// Everything above this line bounded the request's SIZE. This asks what it is carrying: the
	// user's own message, the agent's rules, intact tool-call pairing, tools to call with. Runs
	// last, on the finished list, because every earlier stage can remove content and only the
	// final list is what the model actually sees.
	result, contractViolations := enforceContextContract(result, cb.toolDefs)
	logContextContract(contractViolations)

	return &llm.Request{
		Messages:       result,
		Tools:          cb.toolDefs,
		ToolChoice:     requiredToolChoice(session, cb.toolDefs),
		MaxTokens:      0, // no-limit: length is shaped in-prompt, not capped
		ContextBudget:  st.budget,
		ContextWindow:  cb.config.ModelContextWindow,
		PromptTokens:   cb.estimateRequestTokens(result, cb.toolDefs),
		IntentClass:    llmIntentClassForSession(session),
		AgentRole:      session.AgentRole(),
		TurnWeight:     session.TurnWeight(),
		TaskIntent:     session.TaskIntent(),
		TaskComplexity: session.TaskComplexity(),
	}
}
