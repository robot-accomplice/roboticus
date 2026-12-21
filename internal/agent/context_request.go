// Code organization: part of package agent, split from context.go (~500-line cap).
package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/internal/agent/memory"
	"kopos/internal/llm"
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

	// Latency-aware trim (#29): on a slow local route, cap the total budget to a generous
	// ceiling so deep history is trimmed (uncached prefill dominates local latency). Only
	// bites when the resolved budget is above the ceiling (high-tier turns with long
	// history); the system prompt (soul cap below) and memory are protected, history,
	// selected last, absorbs the cut. Off on cloud routes and when nothing exceeds it.
	if session != nil && session.SlowLocalRoute() && cb.config.BudgetConfig != nil {
		if ceiling := cb.config.BudgetConfig.EffectiveSlowRouteBudget(); ceiling > 0 && ceiling < st.budget {
			st.budget = ceiling
		}
	}

	// The turn's own declared ceiling, stamped by the pipeline from its preset
	// (Config.BudgetTierIsCeiling). It sits with the slow-route ceiling because it is the same kind
	// of fact (a per-turn limit on a budget that otherwise follows the model) and separating the
	// two would give "how big may this turn be" two owners again.
	//
	// A tier could not say this. The budget tracks the serving model's window precisely so a large
	// model is not starved by a fixed tier, so a turn that must stay small had no way to say so:
	// cron declared L0 and was handed the whole window anyway. This is the smaller-wins direction
	// only; it can never raise a budget.
	//
	// The ceiling bounds what the turn ADDS, on top of its fixed head (system prompt and tool
	// schemas). The head is the same on every call and cannot shrink, so a ceiling that counted it
	// could leave the turn no room: recorded 2026-12-08, an 8,000-token cron ceiling against a
	// 10,436-token head left -2,454, every call truncated its newest tool result and rewrote the
	// request (context_cron_head_test.go).
	if session != nil {
		if capVal := session.ContextBudgetCap(); capVal > 0 {
			head := cb.fixedHeadTokens()
			if limit := head + capVal; limit < st.budget {
				st.budget = limit
			}
			log.Debug().Int("ceiling", capVal).Int("fixed_head", head).Int("budget", st.budget).
				Msg("context: declared ceiling applied to what the turn adds beyond its fixed head")
		}
	}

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
				// ...and never above what the serving model can actually hold. L3 is a policy
				// tier, not a capacity: clamping only to it lets a big soul raise the budget to
				// 32000 on a 16384-token host, which does not buy history: it buys a rejected
				// request. windowBudget is the single owner of the physical ceiling.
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

	// Inject memory (capped at 25% of budget, matching Rust: l0 / 4).
	// Memory is always present: buildAgentContext guarantees at least an
	// orientation block even when retrieval returns empty.
	//
	// v1.0.6 SYS-01-003 remediation: over-budget memory is now compacted
	// through memory.CompactText (Rust-parity port of compact_text in
	// the Rust implementation), which drops lowest-priority
	// bullets first and preserves section headers. Pre-v1.0.6 this path
	// did `cb.memory[:maxChars] + "...[truncated]"`, a char-count cut
	// that silently discarded whatever happened to sit at the tail and
	// could split multi-byte characters mid-rune.
	//
	// If CompactText returns an empty string for a non-empty input (the
	// budget was too small for even one bullet + header), we skip
	// injection entirely rather than emit an empty memory message. An
	// empty system message is worse than no message: it tells the
	// model "memory is intentionally blank."
	// The three retrieval-driven bands below are COLLECTED here and INJECTED after the tool
	// catalog, not appended in place. Their bytes are chosen per turn by retrieval, so they are
	// the most volatile part of the preamble, while the system prompt and the catalog are
	// near-stable (tools.StableToolCatalog). llama.cpp caches a longest common prefix, so the
	// first block whose bytes move costs every token after it: putting the volatile bands ahead
	// of a stable block throws away that block's cache for no gain. Accounting stays HERE,
	// because boundToolPreamble's reserve must see these tokens before it bounds the schemas.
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

	// Inject memory index (lightweight recall list for recall_memory tool).
	if cb.memoryIndex != "" {
		indexTokens := cb.estimateTokens(cb.memoryIndex)
		st.memTokCount += indexTokens
		volatileBands = append(volatileBands, llm.Message{Role: "system", Content: cb.memoryIndex, ContextKind: llm.ContextKindMemoryIndex})
	}

	// Inject ambient system notes queued by pipeline stages
	// (hippocampus summary, checkpoint restore, diagnostics). Each note
	// goes in as its own system message rather than being concatenated onto the
	// main system prompt, so a note can be attributed and dropped independently. Empty notes were rejected at AppendSystemNote
	// time, so every surviving entry reaches the model.
	for _, note := range cb.systemNotes {
		st.memTokCount += cb.estimateTokens(note)
		volatileBands = append(volatileBands, llm.Message{Role: "system", Content: note, ContextKind: llm.ContextKindAmbient})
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
	//
	// THIS IS THE ONLY PLACE TOOL COST IS CHARGED, and the lesson behind it outlives the mechanism
	// that used to enforce it: the budget once counted MESSAGES only, while tool schemas ride on the
	// request's separate Tools field and are serialized into the prompt by the provider, so they
	// were invisible to the budget by construction. A MEMORY_RECALL turn against a 16,384-token
	// sidecar budgeted 12,288 for messages, added the schema JSON on top, and the provider rejected
	// the assembled 16,700-token request outright - no amount of trimming HISTORY could have
	// prevented it, because history was never the part that overflowed. Everything that reaches the
	// model must be counted by whatever decides how much fits, or the decision is about a different
	// request than the one that is sent.
	//
	// A second mechanism (budgetAfterToolSchemas) used to pre-deduct the same cost from the budget.
	// It is gone: two charges for one component is how remaining went negative. See
	// TestToolSchemaCost_IsChargedExactlyOnce.
	for _, td := range cb.toolDefs {
		st.toolTokCount += cb.estimateTokens(td.Function.Name + td.Function.Description + string(td.Function.Parameters))
	}

	// Account the remaining non-history components BEFORE bounding tools, because the tool
	// backstop's reserve is what protects the conversation and it cannot protect what it cannot
	// see. Both used to be accounted AFTER boundToolPreamble: the grounding tail was added to
	// sysTokCount further down, and the overlay was resolved after that. The tool budget
	// therefore reserved budget/toolPreambleReserveDivisor for "the catalog plus a minimum
	// conversation/overlay floor" while blind to two components that then spent it. Recorded
	// consequence (turn 3c28a7a0, 2026-08-10): 10,704 tokens of preamble against a 12,288
	// budget left 1,584 for a turn needing 7,990.
	//
	// The grounding tail is COUNTED here and still INJECTED last (see the note at its injection
	// site); moving the accounting does not move the message, so the KV-prefix property holds.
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

	// Inject tool catalog (thin name+description list for request_tools hydration).
	// Counted in toolTokCount so budget accounting includes the catalog overhead before
	// remaining is computed. Injected into result here (adjacent to memoryIndex above) so
	// it appears in the system-message preamble before conversation history.
	//
	// NOT capped against the budget. The block is bounded by construction, at a fixed
	// per-row width over a fixed tool set (tools.StableToolCatalog), because its value to
	// latency is that llama.cpp can keep its KV prefix across turns. The budget/8 cap that
	// used to stand here destroyed exactly that: measured on loyd (2026-11-21) the rendered
	// catalog sat ON the cap at both a 6144 and a 12288 input budget, so the block's bytes
	// moved whenever the window, the history or the memory band moved, and every token
	// after it re-prefilled. A window correction DOUBLED the catalog instead of ending the
	// truncation. Rows were also cut mid-sentence, hiding what a tool does from the model.
	//
	// Omitted when the surface cannot widen (a frozen surface without request_tools, see
	// surfaceWidenAllowed). Then no reader exists for the band: the model has no request_tools and
	// auto-hydrate is refused, so the band only names a tool the model lacks. On the 16k EA route
	// it cost about 2,700 tokens of the conversation floor. The omission is a property of the
	// frozen surface, which is constant for the session, so the KV prefix stays stable.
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
	// this leading preamble. Its per-inference change (the local-time tick) must land after the
	// cacheable, growing history, or it caps the llama.cpp KV prefix at the static preamble and
	// forces the ENTIRE history to re-prefill on every ReAct inference (~200 tok/s on the local
	// host = the dominant local latency). Moving it past the history lets [static prefix +
	// history] reuse the KV cache; only the trailing grounding + current user re-prefill.
	// (Recorded-state RCA: cache_n reuse stopped exactly at the static prefix with grounding here.)
	st.remaining = st.budget - st.sysTokCount - st.memTokCount - st.toolTokCount - st.overlayTokCount

	// Publish the budget this assembly actually used, now that every adjustment to it has been
	// made. The turn's context_budget_resolved event reads it here rather than recomputing the
	// nominal value, so recorded state shows the number that governed the request.
	cb.operativeBudget.Store(int64(st.budget))

	// Rule-14 prompt-cache fingerprint: at debug level, emit a (kind, chars, hash) line per
	// system message so a "why did the KV prefix not cache" RCA can diff two consecutive
	// turns and see exactly which system block's bytes changed cross-turn (the block whose
	// hash moves is the prefix-cache defeater). Gated on Debug().Enabled() so the hashing is
	// never paid on a normal turn.
	if log.Debug().Enabled() {
		for i, m := range st.result {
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
// dropped silently: upstream callers occasionally pass an empty instruction
// string when the artifact has no finalization text.
func (cb *ContextBuilder) resolveTrailingOverlay(session *Session, trailingSystemOverlay []string, st *buildState) int {
	overlayInputs := make([]string, 0, len(trailingSystemOverlay)+1)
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
