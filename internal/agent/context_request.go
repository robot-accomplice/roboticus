// Code organization: part of package agent, split from context.go (~500-line cap).
package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/memory"
	"roboticus/internal/llm"
)

// buildState threads the evolving request assembly across the phases of
// buildRequestFromMessages. It is internal accounting only: the field set
// mirrors the local variables the monolithic builder previously carried.
type buildState struct {
	result          []llm.Message
	budget          int
	remaining       int
	resolvedOverlay []string
	anchoredOverlay int // the first anchoredOverlay resolvedOverlay entries are per-turn session notes; the rest go at the tail
	sysTokCount     int
	memTokCount     int
	toolTokCount    int
	overlayTokCount int
	digestConsumed  bool // a runtime compaction digest replaced the older history
}

// browserReadSupersededStub replaces the content of a browser page snapshot (native browser_read_page
// or an MCP browser tool result) that a newer read has superseded. It keeps the message (and its
// tool-call pairing) intact while dropping the stale page dump.
const browserReadSupersededStub = "[previous browser page snapshot, superseded by a later one; its element refs are stale. Re-read the current page if you need fresh content or refs.]"

// mcpBrowserSnapshotFloor is the content length above which an MCP browser tool result is treated as a
// full page snapshot (dead weight once superseded) rather than a small action acknowledgement. The
// native browser_read_page is always a snapshot regardless of size; MCP browser tools (e.g. the
// Playwright fallback, which returns an accessibility snapshot after every action) are size-gated so a
// short "clicked"/"closed" ack is not collapsed.
const mcpBrowserSnapshotFloor = 1500

// isBrowserPageSnapshot reports whether a tool result is a browser page dump that a later read
// supersedes: the native browser_read_page, or a large MCP browser tool result (the Playwright
// fallback path returns a full snapshot per action). Keeping only the latest such result is the
// dominant context-growth control for multi-step web navigation on EITHER path: the native path was
// covered before, but an agent that fell back to the MCP browser tools accumulated snapshots
// uncollapsed and overflowed the context window.
func isBrowserPageSnapshot(m llm.Message) bool {
	if m.Role != "tool" {
		return false
	}
	if m.Name == "browser_read_page" {
		return true
	}
	return strings.HasPrefix(m.Name, "mcp__") &&
		strings.Contains(strings.ToLower(m.Name), "browser") &&
		len(m.Content) >= mcpBrowserSnapshotFloor
}

// dropSupersededBrowserReads returns a request-only copy of messages where every browser page snapshot
// (native browser_read_page OR a large MCP browser result, e.g. the Playwright fallback) EXCEPT the
// most recent is collapsed to browserReadSupersededStub. Only the latest read reflects the current
// page; earlier ones are dead weight (their refs/snapshot are invalidated by any later action). The
// assistant's tool calls between reads still record what was done. Does not mutate the session
// history: it copies before editing.
func dropSupersededBrowserReads(messages []llm.Message) []llm.Message {
	last := -1
	for i := range messages {
		if isBrowserPageSnapshot(messages[i]) {
			last = i
		}
	}
	if last < 1 {
		return messages
	}
	out := make([]llm.Message, len(messages))
	copy(out, messages)
	for i := 0; i < last; i++ {
		if isBrowserPageSnapshot(out[i]) && out[i].Content != browserReadSupersededStub {
			out[i].Content = browserReadSupersededStub
			out[i].ContentParts = nil
			out[i].Metadata = nil
		}
	}
	return out
}

// buildRequestOnce builds one request. With forceDigest false, a compaction digest waits while the
// prompt ledger can extend the previous request (buildRequestFromMessages); the result says whether
// it waited and whether the ledger kept the previous request.
func (cb *ContextBuilder) buildRequestOnce(session *Session, messages []llm.Message, trailingSystemOverlay []string, forceDigest bool) (req *llm.Request, digestDeferred, kept bool) {
	// Purge superseded page reads: once a later browser_read_page exists, an earlier read's element
	// refs are stale and its (large) page content is dead weight, so collapse it to a stub. The
	// action trail (browser_click/type tool calls) already records what was done. This is the
	// dominant context-growth source for multi-step web navigation. Request-only; does not mutate
	// the session history.
	// Number the session messages so the prompt ledger can tell them from what the builder adds.
	history := stampSessionSeq(messages)
	messages = dropSupersededBrowserReads(history)
	st := cb.injectPreamble(session, trailingSystemOverlay)

	// Runtime compaction digest consumption (intelligent-parallel-compaction-engine):
	// when a fresh per-session digest is available, replace the older history with the
	// proof-backed digest (load-bearing facts guaranteed) and keep every message after
	// the covered prefix verbatim. This reduces runtime context with the engine's
	// fact-preservation guarantee instead of the lossy SmartCompress fallback.
	if cb.digestProvider != nil && session != nil {
		if dg, srcCount, boundaryFP, ok := cb.digestProvider(session.ID); ok {
			if !forceDigest && cb.ledgerCanExtend(session, history, st) {
				digestDeferred = true
			} else if spliced, used := consumeDigest(messages, dg, srcCount, boundaryFP); used {
				messages = spliced
				st.digestConsumed = true
			}
		}
	}

	// Provenance (KOP-311): wrap each third-party tool result in the untrusted-content envelope.
	// After digest splicing, because consumeDigest fingerprints the stored message bytes; before
	// budgeting, so the envelope bytes are counted. Request-only.
	messages = markUntrustedToolResults(messages)

	currentTopicMsgs, topicAnchors, topicSummaries := cb.selectTopicContext(messages, st)

	historyMessages := cb.selectHistory(session, currentTopicMsgs, st)
	if session != nil {
		depth := 0
		for _, m := range historyMessages {
			if m.Role == "user" || m.Role == "assistant" {
				depth++
			}
		}
		session.SetAssembledContext(AssembledContext{
			Budget: st.budget, SystemTokens: st.sysTokCount + st.overlayTokCount, MemoryTokens: st.memTokCount,
			ToolTokens: st.toolTokCount, HistoryTokens: cb.sumMessageTokens(historyMessages), HistoryDepth: depth,
		})
	}

	fresh := cb.assembleRequest(session, st, topicAnchors, topicSummaries, historyMessages)
	req, kept = cb.applyPromptLedger(session, history, st, fresh, digestDeferred)
	return req, digestDeferred, kept
}

// injectPreamble builds the system-message preamble (system prompt, memory,
// memory index, ambient notes, tool defs, tool catalog) and resolves the
// trailing overlay, returning the seeded build state with budget accounting.
func (cb *ContextBuilder) injectPreamble(session *Session, trailingSystemOverlay []string) *buildState {
	// The input budget, whole. Tool schemas are NOT pre-deducted here: they are charged once, from
	// st.toolTokCount, which is measured after hydration AND after eviction and therefore describes
	// what actually ships. Pre-deducting as well charged them twice - see toolSchemaTokens.
	st := &buildState{budget: cb.config.effectiveBudget()}
	cb.applySessionBudgetCaps(session, st)
	cb.injectSystemPrompt(st)

	volatileBands := cb.collectVolatileMemoryBands(st)

	// Prefer the session's current selected tools so mid-turn request_tools
	// hydration is reflected on the next iteration. Falls back to the statically
	// set toolDefs when the session has no per-turn selection.
	if sel := session.SelectedToolDefs(); len(sel) > 0 {
		cb.toolDefs = sel
	}
	for _, td := range cb.toolDefs {
		st.toolTokCount += cb.estimateTokens(td.Function.Name + td.Function.Description + string(td.Function.Parameters))
	}

	if strings.TrimSpace(cb.dynamicGroundingTail) != "" {
		st.sysTokCount += cb.estimateTokens(cb.dynamicGroundingTail)
	}
	if strings.TrimSpace(cb.lessons) != "" {
		st.sysTokCount += cb.estimateTokens(cb.lessons)
	}
	st.overlayTokCount = cb.resolveTrailingOverlay(session, trailingSystemOverlay, st)

	// Backstop: cap the hydrated tool-schema preamble against the budget so the
	// assembled prompt can never overflow the model's real n_ctx. Floor inviolable;
	// evicted tools stay in the catalog for re-hydration (see context_tool_budget.go).
	cb.boundToolPreamble(st)

	if strings.TrimSpace(cb.toolCatalog) != "" && (session == nil || surfaceWidenAllowed(session)) {
		st.toolTokCount += cb.estimateTokens(cb.toolCatalog)
		st.result = append(st.result, llm.Message{Role: "system", Content: cb.toolCatalog, ContextKind: llm.ContextKindToolCatalog})
	}
	// Lessons follow the catalog in the fixed head (SetLessons). Counted above, with the grounding tail.
	if strings.TrimSpace(cb.lessons) != "" {
		st.result = append(st.result, llm.Message{Role: "system", Content: cb.lessons, ContextKind: llm.ContextKindLessons})
	}

	// The frozen tool surface and the catalog are now charged, so this is the first point at which
	// the whole fixed preamble is known. If it leaves less than the conversation floor, the
	// retrieval bands give way here (see yieldMemoryToConversationFloor).
	volatileBands = cb.yieldMemoryToConversationFloor(st, volatileBands)

	// The volatile retrieval bands go here, AFTER the two near-stable blocks, so a change in
	// what retrieval returned this turn no longer moves the catalog's bytes.
	st.result = append(st.result, volatileBands...)

	// Per-turn dynamic grounding tail: token-accounted HERE (so the budget is unchanged) but
	// the MESSAGE is injected LAST, after the conversation history, in assembleRequest, NOT in
	// this leading preamble. Subtract any provider-measured unestimated prompt overhead so
	// history selection enforces the budget against the real prompt size (KOP-498).
	st.remaining = st.budget - st.sysTokCount - st.memTokCount - st.toolTokCount - st.overlayTokCount - cb.measuredOverhead()
	cb.operativeBudget.Store(int64(st.budget))
	logPromptCacheFingerprints(st.result)
	return st
}

func (cb *ContextBuilder) applySessionBudgetCaps(session *Session, st *buildState) {
	if session == nil {
		return
	}
	if session.SlowLocalRoute() && cb.config.BudgetConfig != nil {
		if ceiling := cb.config.BudgetConfig.EffectiveSlowRouteBudget(); ceiling > 0 && ceiling < st.budget {
			st.budget = ceiling
		}
	}
	if capVal := session.ContextBudgetCap(); capVal > 0 {
		head := cb.fixedHeadTokens()
		if limit := head + capVal; limit < st.budget {
			st.budget = limit
		}
		log.Debug().Int("ceiling", capVal).Int("fixed_head", head).Int("budget", st.budget).
			Msg("context: declared ceiling applied to what the turn adds beyond its fixed head")
	}
}

func (cb *ContextBuilder) injectSystemPrompt(st *buildState) {
	if cb.systemPrompt == "" {
		return
	}
	st.sysTokCount = cb.estimateTokens(cb.systemPrompt)

	// Personality cap: if system prompt exceeds soul_max_pct of budget,
	// expand budget up to L3 max so history/memory aren't starved.
	if cb.config.SoulMaxContextPct > 0 && cb.config.BudgetConfig != nil {
		soulCap := int(float64(st.budget) * cb.config.SoulMaxContextPct)
		if st.sysTokCount > soulCap {
			needed := int(float64(st.sysTokCount) / cb.config.SoulMaxContextPct)
			if l3Max := cb.config.BudgetConfig.L3; needed > l3Max {
				needed = l3Max
			}
			if window := cb.config.windowBudget(); window > 0 && needed > window {
				needed = window
			}
			if needed > st.budget {
				st.budget = needed
			}
		}
	}

	st.result = append(st.result, llm.Message{Role: "system", Content: cb.systemPrompt, ContextKind: llm.ContextKindSystem})
}

func (cb *ContextBuilder) collectVolatileMemoryBands(st *buildState) []llm.Message {
	var volatileBands []llm.Message
	memCap := residentMemoryCap(st.budget)
	if cb.memory != "" {
		memTokens := cb.estimateTokens(cb.memory)
		if memTokens > memCap {
			cb.memory = memory.CompactText(cb.memory, memCap)
			memTokens = cb.estimateTokens(cb.memory)
		}
		if cb.memory != "" {
			st.memTokCount = memTokens
			volatileBands = append(volatileBands, llm.Message{Role: "system", Content: cb.memory, ContextKind: llm.ContextKindMemory})
		}
	}
	if cb.memoryIndex != "" {
		st.memTokCount += cb.estimateTokens(cb.memoryIndex)
		volatileBands = append(volatileBands, llm.Message{Role: "system", Content: cb.memoryIndex, ContextKind: llm.ContextKindMemoryIndex})
	}
	for _, note := range cb.systemNotes {
		st.memTokCount += cb.estimateTokens(note)
		volatileBands = append(volatileBands, llm.Message{Role: "system", Content: note, ContextKind: llm.ContextKindAmbient})
	}
	return volatileBands
}

func logPromptCacheFingerprints(msgs []llm.Message) {
	if !log.Debug().Enabled() {
		return
	}
	for i, m := range msgs {
		if m.Role != "system" {
			continue
		}
		sum := sha256.Sum256([]byte(m.Content))
		log.Debug().
			Int("idx", i).
			Str("kind", string(m.ContextKind)).
			Int("chars", len(m.Content)).
			Str("sha8", hex.EncodeToString(sum[:4])).
			Msg("prompt cache fingerprint")
	}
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
// dropped silently: upstream callers occasionally pass an empty instruction
// string when the artifact has no finalization text.
func (cb *ContextBuilder) resolveTrailingOverlay(session *Session, trailingSystemOverlay []string, st *buildState) int {
	const maxOverlayInitCap = 1024
	initCap := len(trailingSystemOverlay)
	if initCap < 0 {
		initCap = 0
	} else if initCap > maxOverlayInitCap {
		initCap = maxOverlayInitCap
	}
	overlayInputs := make([]string, 0, initCap+1)
	if note := session.TurnExecutionNote(); strings.TrimSpace(note) != "" {
		overlayInputs = append(overlayInputs, note)
	}
	// The user's names for things, after the question (pipeline sessionNamesNote says why).
	if note := session.SessionNamesNote(); strings.TrimSpace(note) != "" {
		overlayInputs = append(overlayInputs, note)
	}
	// What earlier file searches and listings found, after the names (pipeline findingsNote).
	if note := session.SessionFindingsNote(); strings.TrimSpace(note) != "" {
		overlayInputs = append(overlayInputs, note)
	}
	// The notes above are set by the pipeline once per turn and are anchored; everything from here
	// on changes within the turn and goes at the tail (placeOverlayNotes says why).
	sessionNotes := len(overlayInputs)
	overlayInputs = append(overlayInputs, trailingSystemOverlay...)
	// The turn's output contracts, LAST: the position the replay measured (pipeline
	// outputContractNote says why).
	if note := session.OutputContractNote(); strings.TrimSpace(note) != "" {
		overlayInputs = append(overlayInputs, note)
	}

	st.resolvedOverlay = make([]string, 0, len(overlayInputs))
	overlayTokCount := 0
	// TOTAL allowance, not per-note. The cap was budget/2 applied to each note independently -
	// twice the whole reserve the tool budget sets aside for catalog plus conversation, and
	// unbounded across notes, so two briefs could claim the entire budget between them. The
	// allowance is now what remains once the system prompt, memory and the conversation floor
	// have been honoured, which is the most an overlay can take without starving the turn of
	// its own evidence.
	overlayCap := st.budget - st.sysTokCount - st.memTokCount - conversationFloor(st.budget)
	for i, note := range overlayInputs {
		if strings.TrimSpace(note) == "" {
			continue
		}
		remainingCap := overlayCap - overlayTokCount
		if remainingCap < 0 {
			remainingCap = 0
		}
		noteTokens := cb.estimateTokens(note)
		if noteTokens > remainingCap {
			compacted := memory.CompactText(note, remainingCap)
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
		if i < sessionNotes {
			st.anchoredOverlay++
		}
		overlayTokCount += noteTokens
	}
	return overlayTokCount
}
