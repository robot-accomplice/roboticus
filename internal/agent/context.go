package agent

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/memory"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// CompactionStage controls how aggressively context is compressed.
type CompactionStage int

const (
	StageVerbatim         CompactionStage = iota // Full messages
	StageSelectiveTrim                           // Drop social filler
	StageSemanticCompress                        // Compress long messages
	StageTopicExtract                            // First sentence only
	StageSkeleton                                // Conversation outline
)

// stageFromExcess selects compaction based on how far over budget we are.
func stageFromExcess(ratio float64) CompactionStage {
	switch {
	case ratio <= 1.0:
		return StageVerbatim
	case ratio <= 1.5:
		return StageSelectiveTrim
	case ratio <= 2.5:
		return StageSemanticCompress
	case ratio <= 4.0:
		return StageTopicExtract
	default:
		return StageSkeleton
	}
}

// ContextConfig controls context window management.
type ContextConfig struct {
	MaxTokens    int                       // Token budget for context (used if BudgetTier not set)
	BudgetTier   int                       // 0=L0, 1=L1, 2=L2, 3=L3 — overrides MaxTokens when BudgetConfig is set
	BudgetConfig *core.ContextBudgetConfig // Tier-aware budget config (nil = use MaxTokens)

	// ModelContextWindow is the resolved model's input context window in tokens
	// (0 = unknown). When known, the budget tracks the model's real capacity
	// instead of the fixed tier, which otherwise budgets 8k even on a 128k model
	// and starves history/memory/evidence every turn. Set per turn from
	// llm.ContextWindowForModel(primary model).
	ModelContextWindow int
	// InputBudgetFraction is the share of ModelContextWindow used for input
	// context, reserving the remainder for output (default 0.75 when unset).
	InputBudgetFraction float64
	SoulMaxContextPct   float64 // Personality cap as fraction of budget (default 0.4)
	SoftTrimRatio       float64 // Start trimming at this fraction (default 0.8)
	HardClearRatio      float64 // Emergency clear at this fraction (default 0.95)
	CharsPerToken       int     // Rough estimation factor (default 4)
	AntiFadeAfter       int     // Inject reminder after this many non-system turns

	// PromptCompression controls the Rust-parity ratio-based prompt
	// compression pass (SYS-01-005). When true, BuildRequest runs
	// CompressContextMessages on the assembled []llm.Message before
	// returning the request — preserves the last user message and
	// compresses every other message over ~200 chars through
	// llm.SmartCompress at CompressionTargetRatio.
	//
	// False (the default) is the intended live-path setting. v1.0.7
	// keeps this feature only for controlled benchmark/comparison work
	// because the history-bearing soak stayed decisively negative on the
	// current runtime. It is not recommended as a live operator-facing
	// optimization.
	//
	// Rust gate anchor: context_builder.rs:436-445.
	PromptCompression bool

	// CompressionTargetRatio is the fraction of tokens to retain when
	// PromptCompression is true. Clamped to [0.1, 1.0] by
	// llm.SmartCompress. Rust default is 0.6; zero or unset values
	// here are treated as 0.6 by BuildRequest to give operators a
	// sensible behavior when they explicitly enable the experimental
	// benchmark-only gate but have not tuned the ratio yet.
	CompressionTargetRatio float64
}

// DefaultContextConfig returns sensible defaults.
func DefaultContextConfig() ContextConfig {
	return ContextConfig{
		MaxTokens:         8192,
		BudgetTier:        1, // L1 default
		SoulMaxContextPct: 0.4,
		SoftTrimRatio:     0.8,
		HardClearRatio:    0.95,
		CharsPerToken:     4,
		AntiFadeAfter:     10,
	}
}

// defaultInputBudgetFraction reserves ~25% of the model window for output when
// the budget is derived from ModelContextWindow.
const defaultInputBudgetFraction = 0.75

// residentMemoryCeiling bounds the always-resident memory block in tokens. A
// large model window must be spent on conversation/evidence, not bulk memory:
// without this cap, the budget/4 share scales with the window (e.g. ~12k on a
// 49k budget), re-creating the bulk-injection the index/recall pattern exists to
// avoid.
const residentMemoryCeiling = 4096

// residentMemoryCap returns the smaller of the legacy budget/4 share and the
// fixed ceiling, so resident memory cannot scale up with a large window.
func residentMemoryCap(budget int) int {
	if c := budget / 4; c < residentMemoryCeiling {
		return c
	}
	return residentMemoryCeiling
}

// effectiveBudget resolves the token budget. When the resolved model's context
// window is known it tracks the model's real capacity (reserving output
// headroom via InputBudgetFraction); otherwise it falls back to the configured
// tier or flat MaxTokens. The model window is NOT floored up to a tier value: a
// genuinely small model must get a small budget so input cannot crowd out its
// output headroom.
func (cc ContextConfig) effectiveBudget() int {
	if cc.ModelContextWindow > 0 {
		frac := cc.InputBudgetFraction
		if frac <= 0 || frac > 1 {
			frac = defaultInputBudgetFraction
		}
		if budget := int(float64(cc.ModelContextWindow) * frac); budget > 0 {
			return budget
		}
	}
	if cc.BudgetConfig != nil {
		return cc.BudgetConfig.BudgetForTier(cc.BudgetTier)
	}
	return cc.MaxTokens
}

func topicSummaryTokenBudget(remaining, totalBudget int) int {
	if remaining <= 0 || totalBudget <= 0 {
		return 0
	}
	return int(float64(totalBudget) * 0.08)
}

type topicSummaryCandidate struct {
	message llm.Message
	tokens  int
	score   int
	order   int
}

var currentSessionAnchorRe = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9]+(?:-[A-Za-z0-9]+)+\b`)

func (cb *ContextBuilder) selectCurrentSessionTopicAnchors(messages []llm.Message, latestUserContent string, tokenBudget int) []llm.Message {
	if len(messages) == 0 || tokenBudget <= 0 || !wantsCurrentSessionTopicAnchor(latestUserContent) {
		return nil
	}
	latestUserContent = strings.TrimSpace(latestUserContent)
	if latestUserContent == "" {
		return nil
	}

	type anchorCandidate struct {
		anchor  string
		context string
		named   bool
		score   int
		order   int
		tokens  int
	}
	latestLower := strings.ToLower(latestUserContent)
	latestTerms := relevanceTerms(latestUserContent)
	byAnchor := make(map[string]anchorCandidate)
	for i, msg := range messages {
		if msg.Role != "user" && msg.Role != "assistant" {
			continue
		}
		if strings.TrimSpace(msg.Content) == "" || msg.Content == latestUserContent {
			continue
		}
		for _, anchor := range currentSessionAnchorRe.FindAllString(msg.Content, -1) {
			normalized := strings.ToLower(strings.Trim(anchor, "`\"'.,;:()[]{}"))
			if len(normalized) < 8 || strings.Count(normalized, "-") == 0 {
				continue
			}
			context := topicSnippet(msg.Content)
			summary := fmt.Sprintf("[Current-session topic anchor] %s: %s", normalized, context)
			tokens := cb.estimateTokens(summary)
			if tokens <= 0 || tokens > tokenBudget {
				continue
			}
			score := relevanceScore(context, latestTerms) + 50 + i
			if strings.Contains(latestLower, normalized) {
				score += 200
			}
			contextLower := strings.ToLower(context)
			named := isExplicitNamedConcernContext(contextLower)
			if named {
				score += 300
			}
			if prev, ok := byAnchor[normalized]; !ok || score > prev.score {
				byAnchor[normalized] = anchorCandidate{
					anchor:  normalized,
					context: context,
					named:   named,
					score:   score,
					order:   i,
					tokens:  tokens,
				}
			}
		}
	}
	if len(byAnchor) == 0 {
		return nil
	}

	candidates := make([]anchorCandidate, 0, len(byAnchor))
	for _, candidate := range byAnchor {
		candidates = append(candidates, candidate)
	}
	if wantsReturnToPriorTopic(latestLower) {
		var namedCandidates []anchorCandidate
		for _, candidate := range candidates {
			if candidate.named {
				namedCandidates = append(namedCandidates, candidate)
			}
		}
		if len(namedCandidates) > 0 {
			candidates = namedCandidates
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score == candidates[j].score {
			return candidates[i].order > candidates[j].order
		}
		return candidates[i].score > candidates[j].score
	})

	used := 0
	var selected []llm.Message
	for _, candidate := range candidates {
		if used+candidate.tokens > tokenBudget {
			continue
		}
		label := "Current-session topic anchor"
		content := fmt.Sprintf("[%s] %s: %s", label, candidate.anchor, candidate.context)
		if candidate.named {
			label = "Current-session named narrowed topic"
			content = fmt.Sprintf("[%s] %s: This is the named answer to what the discussion narrowed to. Prefer this named concern when the user asks to return to the original or narrowed topic; treat earlier broad brainstorm summaries as background, not the narrowed answer. Evidence: %s", label, candidate.anchor, candidate.context)
		}
		selected = append(selected, llm.Message{
			Role:        "system",
			Content:     content,
			ContextKind: llm.ContextKindTopicSummary,
		})
		used += candidate.tokens
		if len(selected) >= 3 {
			break
		}
	}
	return selected
}

func isExplicitNamedConcernContext(contextLower string) bool {
	return strings.Contains(contextLower, "narrowed concern") ||
		strings.Contains(contextLower, "call that") ||
		strings.Contains(contextLower, "call this") ||
		strings.Contains(contextLower, "named concern") ||
		strings.Contains(contextLower, "name for")
}

func wantsReturnToPriorTopic(textLower string) bool {
	return strings.Contains(textLower, "return to") ||
		strings.Contains(textLower, "back to") ||
		strings.Contains(textLower, "original topic") ||
		strings.Contains(textLower, "narrow")
}

func wantsCurrentSessionTopicAnchor(text string) bool {
	terms := relevanceTerms(text)
	for _, term := range []string{
		"original", "topic", "narrow", "narrowed", "concern", "hypothesis",
		"return", "resume", "interruption", "continuity", "preserve", "replaced",
	} {
		if _, ok := terms[term]; ok {
			return true
		}
	}
	return false
}

func (cb *ContextBuilder) selectTopicSummaries(blocks []TopicBlock, latestUserContent string, tokenBudget int) []llm.Message {
	if len(blocks) == 0 || tokenBudget <= 0 {
		return nil
	}

	latestTerms := relevanceTerms(latestUserContent)
	candidates := make([]topicSummaryCandidate, 0, len(blocks))
	for i, block := range blocks {
		summary := SummarizeTopicBlock(block)
		tokens := cb.estimateTokens(summary)
		if tokens <= 0 {
			continue
		}
		score := relevanceScore(summary, latestTerms)
		// Recency is a tiebreaker, not the primary selection criterion.
		score += i
		candidates = append(candidates, topicSummaryCandidate{
			message: llm.Message{
				Role:        "system",
				Content:     summary,
				ContextKind: llm.ContextKindTopicSummary,
			},
			tokens: tokens,
			score:  score,
			order:  i,
		})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score == candidates[j].score {
			return candidates[i].order > candidates[j].order
		}
		return candidates[i].score > candidates[j].score
	})

	var selected []topicSummaryCandidate
	used := 0
	for _, candidate := range candidates {
		if used+candidate.tokens > tokenBudget {
			continue
		}
		selected = append(selected, candidate)
		used += candidate.tokens
	}
	sort.SliceStable(selected, func(i, j int) bool {
		return selected[i].order < selected[j].order
	})

	messages := make([]llm.Message, 0, len(selected))
	for _, candidate := range selected {
		messages = append(messages, candidate.message)
	}
	return messages
}

func relevanceTerms(text string) map[string]struct{} {
	terms := make(map[string]struct{})
	for _, raw := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len(raw) < 4 || isTopicStopword(raw) {
			continue
		}
		terms[raw] = struct{}{}
	}
	if _, ok := terms["interrupted"]; ok {
		addImpliedContinuityTerms(terms)
	}
	if _, ok := terms["interruption"]; ok {
		addImpliedContinuityTerms(terms)
	}
	if _, ok := terms["continuity"]; ok {
		addImpliedContinuityTerms(terms)
	}
	return terms
}

func addImpliedContinuityTerms(terms map[string]struct{}) {
	for _, term := range []string{"context", "pressure", "reflection", "window", "resume", "preserve"} {
		terms[term] = struct{}{}
	}
}

func relevanceScore(text string, terms map[string]struct{}) int {
	if len(terms) == 0 {
		return 0
	}
	score := 0
	for term := range terms {
		if strings.Contains(strings.ToLower(text), term) {
			score += 100
		}
	}
	return score
}

func isTopicStopword(term string) bool {
	switch term {
	case "about", "again", "also", "because", "could", "from", "have", "into", "just", "please", "return", "should", "that", "there", "this", "what", "when", "where", "with", "would":
		return true
	default:
		return false
	}
}

// ContextBuilder constructs LLM requests from session state with progressive
// context loading and token budget management.
type ContextBuilder struct {
	config       ContextConfig
	systemPrompt string
	toolDefs     []llm.ToolDef
	memory       string // current memory block
	memoryIndex  string // lightweight memory index for recall_memory
	toolCatalog  string // thin tool catalog injected so the model can call request_tools

	// systemNotes are additional ambient system messages produced by
	// pipeline stages (e.g. hippocampus summary, checkpoint restore note)
	// and injected after the memory index. Order matches insertion
	// order; each note becomes its own system message so the model
	// sees them as distinct ambient context rather than one
	// concatenated blob. See AppendSystemNote for the contract.
	systemNotes []string
}

// NewContextBuilder creates a builder with the given config.
func NewContextBuilder(cfg ContextConfig) *ContextBuilder {
	return &ContextBuilder{config: cfg}
}

// SetSystemPrompt sets the base system prompt.
func (cb *ContextBuilder) SetSystemPrompt(prompt string) {
	cb.systemPrompt = prompt
}

// SetTools sets the available tool definitions.
func (cb *ContextBuilder) SetTools(defs []llm.ToolDef) {
	cb.toolDefs = defs
}

// SetMemory sets the memory block to inject after the system prompt.
func (cb *ContextBuilder) SetMemory(mem string) {
	cb.memory = mem
}

// SetMemoryIndex sets the lightweight memory index for recall_memory tool usage.
func (cb *ContextBuilder) SetMemoryIndex(index string) {
	cb.memoryIndex = index
}

// SetToolCatalog sets the thin tool catalog block (names + one-line
// descriptions) injected as a system message so the model can see what it may
// hydrate via request_tools.
func (cb *ContextBuilder) SetToolCatalog(catalog string) { cb.toolCatalog = catalog }

// SetModelContextWindow sets the resolved model's input context window so the
// budget tracks the model's real capacity instead of the fixed tier. A value of
// 0 (unknown model) leaves the tier fallback in effect.
func (cb *ContextBuilder) SetModelContextWindow(w int) { cb.config.ModelContextWindow = w }

// AppendSystemNote queues an additional ambient system message to be
// injected after the memory index and before conversation history.
// Intended for pipeline-owned ambient context (hippocampus summary,
// checkpoint restore note, runtime diagnostics) that does not belong inside
// the main system prompt but should reach the model on every turn.
//
// Empty notes are silently ignored — upstream stages emit "" when the
// source is empty, and threading those through to the request would
// produce dead system messages the model reads as "intentionally
// blank."
func (cb *ContextBuilder) AppendSystemNote(note string) {
	if strings.TrimSpace(note) == "" {
		return
	}
	cb.systemNotes = append(cb.systemNotes, note)
}

// BuildRequest constructs an LLM request from session state, applying
// context budgeting and compaction as needed.
func (cb *ContextBuilder) BuildRequest(session *Session) *llm.Request {
	return cb.buildRequestFromMessages(session, session.Messages(), nil)
}

// BuildRequestWithTrailingSystemOverlay constructs an LLM request from full
// session state (`session.Messages()`) and appends each overlay string as a
// trailing system note at the END of `req.Messages`, AFTER the full
// conversation history.
//
// This is the canonical seam for layering reflect/continuation briefs (TOTOF,
// ContinuationArtifact) on top of conversation memory:
//
//   - the full chat history remains visible verbatim above the brief
//   - the brief is the LAST message in the request so it stays prominent as
//     the model's most recent contextual instruction (the "given everything
//     above, here is the canonical reflection brief" verdict)
//   - overlay tokens participate in the same budget accounting path as
//     memory and ambient system notes, so an oversized brief naturally
//     shrinks history rather than overflowing the request budget
//
// As a defensive guard, any single overlay note whose token count would
// exceed half the resolved budget is compacted through memory.CompactText
// (preserves bullets and section headers) before injection, so an extreme
// brief cannot crowd out the entire conversation.
//
// Empty / whitespace-only overlay entries are silently skipped — upstream
// callers occasionally pass an empty instruction string when the artifact
// has no finalization text, and threading those through would produce
// "intentionally blank" system messages.
func (cb *ContextBuilder) BuildRequestWithTrailingSystemOverlay(session *Session, overlay []string) *llm.Request {
	return cb.buildRequestFromMessages(session, session.Messages(), overlay)
}

func (cb *ContextBuilder) buildRequestFromMessages(session *Session, messages []llm.Message, trailingSystemOverlay []string) *llm.Request {
	budget := cb.config.effectiveBudget()

	// Always include system prompt.
	var result []llm.Message
	sysTokCount := 0

	if cb.systemPrompt != "" {
		sysTokCount = cb.estimateTokens(cb.systemPrompt)

		// Personality cap: if system prompt exceeds soul_max_pct of budget,
		// expand budget up to L3 max so history/memory aren't starved.
		// Matches Rust: soul_max_context_pct enforcement.
		if cb.config.SoulMaxContextPct > 0 {
			soulCap := int(float64(budget) * cb.config.SoulMaxContextPct)
			if sysTokCount > soulCap && cb.config.BudgetConfig != nil {
				needed := int(float64(sysTokCount) / cb.config.SoulMaxContextPct)
				l3Max := cb.config.BudgetConfig.L3
				if needed > l3Max {
					needed = l3Max
				}
				if needed > budget {
					budget = needed
				}
			}
		}

		result = append(result, llm.Message{Role: "system", Content: cb.systemPrompt, ContextKind: llm.ContextKindSystem})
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
	memTokCount := 0
	memCap := residentMemoryCap(budget)
	if cb.memory != "" {
		memTokens := cb.estimateTokens(cb.memory)
		if memTokens > memCap {
			cb.memory = memory.CompactText(cb.memory, memCap)
			memTokens = cb.estimateTokens(cb.memory)
		}
		if cb.memory != "" {
			memTokCount = memTokens
			result = append(result, llm.Message{Role: "system", Content: cb.memory, ContextKind: llm.ContextKindMemory})
		}
	}

	// Inject memory index (lightweight recall list for recall_memory tool).
	if cb.memoryIndex != "" {
		indexTokens := cb.estimateTokens(cb.memoryIndex)
		memTokCount += indexTokens
		result = append(result, llm.Message{Role: "system", Content: cb.memoryIndex, ContextKind: llm.ContextKindMemoryIndex})
	}

	// Inject ambient system notes queued by pipeline stages
	// (hippocampus summary, checkpoint restore, diagnostics). Each note
	// goes in as its own system message — matches Rust's
	// context_builder.rs:356-369 which emits the hippocampus summary
	// as a separate UnifiedMessage rather than concatenating it to the
	// main system prompt. Empty notes were rejected at AppendSystemNote
	// time, so every surviving entry reaches the model.
	for _, note := range cb.systemNotes {
		memTokCount += cb.estimateTokens(note)
		result = append(result, llm.Message{Role: "system", Content: note, ContextKind: llm.ContextKindAmbient})
	}

	// Prefer the session's current selected tools so mid-turn request_tools
	// hydration is reflected on the next iteration. Falls back to the statically
	// set toolDefs when the session has no per-turn selection.
	if sel := session.SelectedToolDefs(); len(sel) > 0 {
		cb.toolDefs = sel
	}

	// Account for tool definitions in the token budget. Each tool adds ~100-200
	// tokens (name, description, parameter schema). Without this, the context
	// builder overfills the budget and the model gets too much history, drowning
	// the system prompt's tool instructions.
	toolTokCount := 0
	for _, td := range cb.toolDefs {
		// Rough estimate: function name + description + JSON schema overhead.
		toolTokCount += cb.estimateTokens(td.Function.Name + td.Function.Description + string(td.Function.Parameters))
	}

	// Inject tool catalog (thin name+description list for request_tools hydration).
	// Token-capped at budget/8; compacted if oversized. Counted in toolTokCount so
	// budget accounting includes the catalog overhead before remaining is computed.
	// Injected into result here (adjacent to memoryIndex above) so it appears in
	// the system-message preamble before conversation history.
	if cb.toolCatalog != "" {
		catalog := cb.toolCatalog
		if catTokens := cb.estimateTokens(catalog); catTokens > budget/8 {
			catalog = memory.CompactText(catalog, budget/8)
		}
		if strings.TrimSpace(catalog) != "" {
			toolTokCount += cb.estimateTokens(catalog)
			result = append(result, llm.Message{Role: "system", Content: catalog, ContextKind: llm.ContextKindToolCatalog})
		}
	}

	// Trailing system overlay accounting (reflect/continuation brief).
	//
	// We resolve overlay text up-front so its token cost participates in
	// the same budget accounting path as memory and ambient system notes,
	// which means an oversized brief naturally shrinks history during the
	// chunk-selection loop below rather than overflowing the request.
	//
	// Defensive guard (plan §"As a defensive guard"): any single overlay
	// note whose token count exceeds half the resolved budget is compacted
	// through memory.CompactText (preserves bullets and section headers)
	// so an extreme brief cannot crowd out the entire conversation. Empty
	// / whitespace-only entries are dropped silently — upstream callers
	// occasionally pass an empty instruction string when the artifact
	// has no finalization text.
	overlayInputs := make([]string, 0, len(trailingSystemOverlay)+1)
	if note := session.TurnExecutionNote(); strings.TrimSpace(note) != "" {
		overlayInputs = append(overlayInputs, note)
	}
	overlayInputs = append(overlayInputs, trailingSystemOverlay...)

	resolvedOverlay := make([]string, 0, len(overlayInputs))
	overlayTokCount := 0
	overlayCap := budget / 2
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
		resolvedOverlay = append(resolvedOverlay, note)
		overlayTokCount += noteTokens
	}

	remaining := budget - sysTokCount - memTokCount - toolTokCount - overlayTokCount

	// Topic-aware compression (Rust parity): partition messages by topic.
	// Off-topic blocks get summarized; current-topic messages kept in full.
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
	topicContinuityBudget := topicSummaryTokenBudget(remaining, budget)
	topicAnchors := cb.selectCurrentSessionTopicAnchors(messages, latestUserContent, topicContinuityBudget/2)
	anchorTokens := 0
	for _, a := range topicAnchors {
		anchorTokens += cb.estimateTokens(a.Content)
	}
	topicSummaries := cb.selectTopicSummaries(offTopicBlocks, latestUserContent, topicContinuityBudget-anchorTokens)

	// Use current-topic messages for the main history budget.
	// Off-topic summaries are prepended (small, fixed cost).
	summaryTokens := 0
	for _, a := range topicAnchors {
		summaryTokens += cb.estimateTokens(a.Content)
	}
	for _, s := range topicSummaries {
		summaryTokens += cb.estimateTokens(s.Content)
	}
	remaining -= summaryTokens

	// Calculate total message token cost (current-topic only).
	totalMsgTokens := 0
	for _, m := range currentTopicMsgs {
		totalMsgTokens += cb.estimateTokens(m.Content)
	}

	// Select compaction stage based on how much over budget we are.
	ratio := float64(totalMsgTokens) / float64(max(remaining, 1))
	stage := stageFromExcess(ratio)

	// Load current-topic messages newest-first within budget.
	//
	// CRITICAL INVARIANT (v1.0.6 fix): the LATEST USER MESSAGE must
	// ALWAYS be included, even when the budget is tight. Pre-v1.0.6
	// this loop blindly broke at the first over-budget message, which
	// meant when the system prompt + memory + tool defs ate the entire
	// budget (system prompt ~2200 tok + memory cap ~2048 tok + 45
	// tool defs ~4500 tok = ~8750 tok against an 8192 budget →
	// `remaining = -556`), historyMessages stayed empty AND THE LLM
	// NEVER SAW THE USER'S PROMPT. The agent's response was then
	// "the user has not provided instructions" — exactly the
	// behavioral pattern that surfaced in the v1.0.6 cache-cleared
	// soak run for 6 of 10 scenarios.
	//
	// The fix has two parts:
	//   (a) Identify the index of the latest user message in
	//       currentTopicMsgs so we never break before including it.
	//   (b) When budget runs out partway through history, drop OLDER
	//       messages first while keeping the latest user message —
	//       that's the message the user is actively waiting for a
	//       response to; older history is context that helps but is
	//       not the request.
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
			if usedTokens+chunkTokens > remaining {
				log.Warn().
					Int("budget", remaining).
					Int("used", usedTokens).
					Int("current_turn_tokens", chunkTokens).
					Int("system_prompt_tokens", sysTokCount).
					Int("memory_tokens", memTokCount).
					Int("tool_def_tokens", toolTokCount).
					Msg("context budget exhausted by system prompt + memory + tool defs; including latest user message and newer current-turn evidence anyway (dropping either produces false no-capability/no-evidence replies). Consider reducing system prompt, memory cap, or tool count.")
			}
			selectedChunks = append(selectedChunks, chunkMessages)
			usedTokens += chunkTokens
			continue
		}

		if usedTokens+chunkTokens > remaining {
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
		if usedTokens+reminderTokens <= remaining {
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
				Int("remaining_tokens", remaining-usedTokens).
				Int("reminder_tokens", reminderTokens).
				Msg("skipping anti-fade reminder because it does not fit within remaining request budget")
		}
	}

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
	for _, note := range resolvedOverlay {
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
	if cb.config.PromptCompression {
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
		ContextBudget:  budget,
		IntentClass:    llmIntentClassForSession(session),
		AgentRole:      session.AgentRole(),
		TurnWeight:     session.TurnWeight(),
		TaskIntent:     session.TaskIntent(),
		TaskComplexity: session.TaskComplexity(),
	}
}

func requiredToolChoice(session *Session, tools []llm.ToolDef) llm.ToolChoice {
	if session == nil {
		return ""
	}
	// One-shot escalation: a guard retry detected the model narrating an action
	// instead of calling a tool, OR the turn classifier marked the turn tool-grounded
	// up front. Force tool_choice=required so weaker/non-thinking models actually call
	// a tool this inference instead of describing one. Consume unconditionally (even
	// with no tools) so a proactively-armed flag can never leak to a later turn; only
	// return required when a tool surface actually exists.
	forced := session.ConsumeForceToolCall()
	if len(tools) == 0 {
		return ""
	}
	if forced {
		return llm.ToolChoiceRequired
	}
	required := session.RequiredActionEvidence()
	if len(required) == 0 {
		return ""
	}
	requiredClasses := make(map[agenttools.OperationClass]struct{}, len(required))
	for _, item := range required {
		class := agenttools.OperationClass(strings.TrimSpace(item))
		if class == "" || class == agenttools.OperationUnknown {
			continue
		}
		requiredClasses[class] = struct{}{}
	}
	if len(requiredClasses) == 0 {
		return ""
	}
	for _, def := range tools {
		if _, ok := requiredClasses[agenttools.OperationClassForName(def.Function.Name)]; ok {
			return llm.ToolChoiceRequired
		}
	}
	return ""
}

func llmIntentClassForSession(session *Session) string {
	if session == nil {
		return ""
	}
	switch strings.TrimSpace(strings.ToLower(session.TaskIntent())) {
	case "conversational", "creative":
		return llm.IntentConversation.String()
	case "code":
		return llm.IntentCoding.String()
	case "task":
		return llm.IntentToolUse.String()
	case "question":
		return llm.IntentExecution.String()
	default:
		return ""
	}
}

// compact applies the compaction stage to a message.
func (cb *ContextBuilder) compact(m llm.Message, stage CompactionStage) string {
	switch stage {
	case StageVerbatim:
		return m.Content

	case StageSelectiveTrim:
		// Drop pure social filler (short, no substance).
		if isSocialFiller(m.Content) && m.Role != "system" {
			return ""
		}
		return m.Content

	case StageSemanticCompress:
		if m.Role == "system" || len(m.Content) < 100 {
			return m.Content
		}
		return semanticCompress(m.Content)

	case StageTopicExtract:
		if m.Role == "system" {
			return m.Content
		}
		return extractTopic(m.Content)

	case StageSkeleton:
		if m.Role == "system" {
			return m.Content
		}
		return fmt.Sprintf("[%s message]", m.Role)
	}
	return m.Content
}

// estimateTokens gives a rough token count based on character length.
func (cb *ContextBuilder) estimateTokens(text string) int {
	cpt := cb.config.CharsPerToken
	if cpt <= 0 {
		cpt = 4
	}
	return (len(text) + cpt - 1) / cpt
}

// isSocialFiller returns true for short, non-substantive messages.
func isSocialFiller(content string) bool {
	if len(content) >= 40 {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(content))
	fillers := []string{"hello", "hi", "hey", "thanks", "thank you", "ok", "okay", "got it", "sure", "yes", "no", "ack", "np"}
	for _, f := range fillers {
		if lower == f {
			return true
		}
	}
	return false
}

// extractTopic returns the first sentence, capped at 120 chars.
func extractTopic(content string) string {
	// Find first sentence end.
	for i, r := range content {
		if i > 120 {
			return content[:120] + "..."
		}
		if r == '.' || r == '!' || r == '?' {
			if i+1 < len(content) && content[i+1] == ' ' {
				return content[:i+1]
			}
		}
	}
	if len(content) > 120 {
		return content[:120] + "..."
	}
	return content
}

// countNonSystem counts messages that aren't system messages.
func countNonSystem(msgs []llm.Message) int {
	count := 0
	for _, m := range msgs {
		if m.Role != "system" {
			count++
		}
	}
	return count
}

func chunkContainsLatestUser(chunk conversationChunk) bool {
	for _, msg := range chunk.Messages {
		if msg.Role == "user" {
			return true
		}
	}
	return false
}

// semanticCompress preserves the most informative sentences while reducing content length.
// Uses an entropy-inspired scoring approach: sentences with more unique/rare words score higher.
func semanticCompress(content string) string {
	sentences := splitSentences(content)
	if len(sentences) <= 2 {
		return content
	}

	// Target 50% of original length.
	targetLen := len(content) / 2

	// Score each sentence by information density.
	type scored struct {
		text  string
		score float64
		index int
	}

	// Build word frequency map across all sentences.
	wordFreq := make(map[string]int)
	for _, s := range sentences {
		words := strings.Fields(strings.ToLower(s))
		for _, w := range words {
			wordFreq[w]++
		}
	}
	totalWords := 0
	for _, c := range wordFreq {
		totalWords += c
	}

	var scored_ []scored
	for i, s := range sentences {
		words := strings.Fields(strings.ToLower(s))
		if len(words) == 0 {
			continue
		}

		// Score = sum of inverse document frequency for each word.
		var idfSum float64
		for _, w := range words {
			freq := float64(wordFreq[w]) / float64(totalWords)
			if freq > 0 {
				idfSum += 1.0 / freq
			}
		}
		avgIDF := idfSum / float64(len(words))

		// Bonus for first and last sentences (context framing).
		positionalBonus := 1.0
		if i == 0 {
			positionalBonus = 1.5
		} else if i == len(sentences)-1 {
			positionalBonus = 1.3
		}

		// Bonus for sentences with code, numbers, or structured content.
		if strings.ContainsAny(s, "(){}[]`=<>") || containsNumber(s) {
			positionalBonus *= 1.2
		}

		scored_ = append(scored_, scored{
			text:  s,
			score: avgIDF * positionalBonus,
			index: i,
		})
	}

	// Sort by score descending.
	for i := 0; i < len(scored_); i++ {
		for j := i + 1; j < len(scored_); j++ {
			if scored_[j].score > scored_[i].score {
				scored_[i], scored_[j] = scored_[j], scored_[i]
			}
		}
	}

	// Select top-scoring sentences until we hit the target length.
	var selected []scored
	currentLen := 0
	for _, s := range scored_ {
		if currentLen+len(s.text) > targetLen && len(selected) > 0 {
			break
		}
		selected = append(selected, s)
		currentLen += len(s.text)
	}

	// Restore original order.
	for i := 0; i < len(selected); i++ {
		for j := i + 1; j < len(selected); j++ {
			if selected[j].index < selected[i].index {
				selected[i], selected[j] = selected[j], selected[i]
			}
		}
	}

	var b strings.Builder
	for i, s := range selected {
		b.WriteString(s.text)
		if i < len(selected)-1 {
			b.WriteString(" ")
		}
	}
	return b.String()
}

// splitSentences splits text into sentences at period/question/exclamation boundaries.
func splitSentences(text string) []string {
	var sentences []string
	start := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '.' || text[i] == '!' || text[i] == '?' {
			// Check for sentence boundary (followed by space or end).
			if i+1 >= len(text) || text[i+1] == ' ' || text[i+1] == '\n' {
				sentence := strings.TrimSpace(text[start : i+1])
				if sentence != "" {
					sentences = append(sentences, sentence)
				}
				start = i + 1
			}
		}
	}
	// Remaining text.
	if start < len(text) {
		remaining := strings.TrimSpace(text[start:])
		if remaining != "" {
			sentences = append(sentences, remaining)
		}
	}
	return sentences
}

// containsNumber checks if a string contains any digit.
func containsNumber(s string) bool {
	for _, r := range s {
		if r >= '0' && r <= '9' {
			return true
		}
	}
	return false
}
