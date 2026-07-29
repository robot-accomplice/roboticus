package agent

import (
	"encoding/json"
	"strings"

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
	// Rust gate anchor: the Rust implementation.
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

// completionSafetyMargin / minCompletionBudget alias the canonical constants in the llm
// package so the pre-routing budget here and the per-attempt executing-model recompute in
// the service share ONE definition instead of two drifting copies.
const completionSafetyMargin = llm.CompletionSafetyMargin
const minCompletionBudget = llm.MinCompletionBudget

// completionBudget returns the response-space headroom (window - input - margin, floored) used
// to SHAPE generation length, not to cap it: the request defaults to no-limit and length is
// controlled by an in-prompt size directive (responseSpaceShaping) rather than a hard max_tokens
// guillotine that severed in-flight output. Returns 0 (no reliable budget → no hint) when the
// window is unknown. Thinking-model answer room is reserved server-side by the sidecar
// --reasoning-budget (ctxSize-derived), independent of this value.
func (cb *ContextBuilder) completionBudget(messages []llm.Message) int {
	return llm.CompletionBudgetForWindow(cb.config.ModelContextWindow, cb.sumMessageTokens(messages))
}

// residentMemoryCeiling bounds the always-resident memory block in tokens. A
// large model window must be spent on conversation/evidence, not bulk memory:
// without this cap, the budget/4 share scales with the window (e.g. ~12k on a
// 49k budget), re-creating the bulk-injection the index/recall pattern exists to
// avoid.
const residentMemoryCeiling = 4096

// residentMemoryDivisor is the share of the budget resident memory may take before
// the ceiling binds: one quarter. It is the historical split kept for continuity, so
// the ceiling above (not this divisor) is what actually bounds large windows.
const residentMemoryDivisor = 4

// residentMemoryCap returns the smaller of the legacy budget/4 share and the
// fixed ceiling, so resident memory cannot scale up with a large window.
func residentMemoryCap(budget int) int {
	if c := budget / residentMemoryDivisor; c < residentMemoryCeiling {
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

// ContextBuilder constructs LLM requests from session state with progressive
// context loading and token budget management.
type ContextBuilder struct {
	config       ContextConfig
	systemPrompt string
	toolDefs     []llm.ToolDef
	memory       string // current memory block
	memoryIndex  string // lightweight memory index for recall_memory
	toolCatalog  string // thin tool catalog injected so the model can call request_tools

	// dynamicGroundingTail is the per-turn-varying grounding block (selected-tool count,
	// proof obligations, capability snapshot, Local time / runtime metadata) that
	// BuildSystemPromptParts splits off from the stable system prefix. It is injected as its
	// OWN system message positioned AFTER the tool catalog — past the byte-stable static
	// framework — so a per-turn change (esp. Local time ticking) can never perturb msg[0] and
	// bust the llama.cpp prefix cache. Concatenating it into the system prompt (the pre-fix
	// behavior) kept the cache capped at the Local-time offset inside msg[0]; splitting it into
	// a distinct message is what lets the whole static prefix cache cross-turn (Duncan+Neufreund
	// recorded-state RCA). HMAC-wrapped independently by the daemon; security is unchanged.
	dynamicGroundingTail string

	// systemNotes are additional ambient system messages produced by
	// pipeline stages (e.g. hippocampus summary, checkpoint restore note)
	// and injected after the memory index. Order matches insertion
	// order; each note becomes its own system message so the model
	// sees them as distinct ambient context rather than one
	// concatenated blob. See AppendSystemNote for the contract.
	systemNotes []string

	// digestProvider supplies the runtime compaction digest for a session: the
	// compact (proof-backed) messages, the count of leading source messages the
	// digest covers, the boundary fingerprint (identity of the last covered message,
	// used to detect a slid window before splicing), and ok. nil (or ok==false) leaves
	// digest consumption off and the SmartCompress fallback in effect. Injected by the
	// daemon when the Compaction.UseDigest config is enabled.
	digestProvider func(sessionID string) (messages []llm.Message, sourceMessages int, boundaryFingerprint string, ok bool)
}

// NewContextBuilder creates a builder with the given config.
func NewContextBuilder(cfg ContextConfig) *ContextBuilder {
	return &ContextBuilder{config: cfg}
}

// SetSystemPrompt sets the base system prompt.
func (cb *ContextBuilder) SetSystemPrompt(prompt string) {
	cb.systemPrompt = prompt
}

// SetDigestProvider injects the runtime compaction digest source (see digestProvider).
func (cb *ContextBuilder) SetDigestProvider(p func(sessionID string) ([]llm.Message, int, string, bool)) {
	cb.digestProvider = p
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

// SetDynamicGroundingTail sets the per-turn grounding tail injected as its own system
// message after the tool catalog (see the field doc). Empty leaves it off — a turn whose
// prompt has no dynamic tail keeps the same message shape as before.
func (cb *ContextBuilder) SetDynamicGroundingTail(tail string) { cb.dynamicGroundingTail = tail }

// SetModelContextWindow sets the resolved model's input context window so the
// budget tracks the model's real capacity instead of the fixed tier. A value of
// 0 (unknown model) leaves the tier fallback in effect.
func (cb *ContextBuilder) SetModelContextWindow(w int) { cb.config.ModelContextWindow = w }

// ModelContextWindow returns the resolved model's input context window in tokens (0 = unknown).
func (cb *ContextBuilder) ModelContextWindow() int { return cb.config.ModelContextWindow }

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

// toolSchemaFloorTokens is the smallest input budget left after reserving for tool schemas. A
// pathological tool set must not drive the budget to zero: that would strip the system prompt and
// memory and send the model a request made entirely of tool definitions, which is a worse failure
// than the overflow this reserve exists to prevent. Hitting the floor means the turn is carrying
// more tool schema than it can afford, which is the tool-search path's problem to solve, not the
// budgeter's to hide.
const toolSchemaFloorTokens = 1024

// budgetAfterToolSchemas is the input budget with the tool schemas' cost taken out.
//
// THE DEFECT THIS CLOSES: the budget counted MESSAGES only (sumMessageTokens), while tool schemas
// ride on the request's separate Tools field and are serialized into the prompt by the provider.
// They were therefore invisible to the budget by construction. A MEMORY_RECALL turn against a
// 16384-token sidecar budgeted 12288 for messages, added the schema JSON on top, and the provider
// rejected the assembled 16700-token request outright: "exceeds the available context size". The
// turn produced nothing, and no amount of trimming HISTORY could have prevented it, because
// history was never the part that overflowed.
//
// Reserving is the honest fix. Everything that reaches the model has to be counted by whatever
// decides how much fits, or the decision is about a different request than the one that is sent.
func (cb *ContextBuilder) budgetAfterToolSchemas() int {
	budget := cb.config.effectiveBudget()
	reserve := cb.toolSchemaTokens()
	if reserve <= 0 {
		return budget
	}
	if remaining := budget - reserve; remaining >= toolSchemaFloorTokens {
		return remaining
	}
	// The floor is a floor, never a raise: a caller that deliberately budgeted less than the
	// floor (a tight tier, a test) must not have its budget INCREASED by a reserve whose whole
	// purpose is to take space away.
	return min(budget, toolSchemaFloorTokens)
}

// toolSchemaTokens estimates what the attached tool definitions cost once serialized. It measures
// the JSON actually sent rather than the name and description alone, because a tool's parameter
// schema is usually the larger half and is exactly what a name-only estimate would miss.
func (cb *ContextBuilder) toolSchemaTokens() int {
	if len(cb.toolDefs) == 0 {
		return 0
	}
	raw, err := json.Marshal(cb.toolDefs)
	if err != nil {
		// Unmarshalable defs are not a reason to under-reserve: fall back to a per-tool
		// estimate rather than reserving nothing and re-opening the overflow.
		return len(cb.toolDefs) * fallbackTokensPerToolSchema
	}
	return llm.EstimateTokens(string(raw))
}

// fallbackTokensPerToolSchema is the per-tool reserve used only when the definitions cannot be
// marshaled. It is deliberately generous: under-reserving reproduces the overflow, over-reserving
// costs some history.
const fallbackTokensPerToolSchema = 200
