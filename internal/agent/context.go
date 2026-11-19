package agent

import (
	"strings"
	"sync/atomic"

	agenttools "kopos/internal/agent/tools"
	"kopos/internal/core"
	"kopos/internal/llm"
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
	MaxTokens    int                       // Flat token budget, used when neither the model window nor BudgetConfig resolves one
	BudgetConfig *core.ContextBudgetConfig // Tier budgets (nil = use MaxTokens); see fallbackContextBudgetTier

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
	// returning the request, preserves the last user message and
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
	if budget := cc.windowBudget(); budget > 0 {
		return budget
	}
	if cc.BudgetConfig != nil {
		return cc.BudgetConfig.BudgetForTier(fallbackContextBudgetTier)
	}
	return cc.MaxTokens
}

// fallbackContextBudgetTier is the tier used when the serving model's window is unknown (an
// unrecognized model with no bundled ctx-size, where clampContextWindow returns 0).
//
// It is a constant rather than a ContextConfig field because the field it replaces was inert:
// ContextConfig.BudgetTier was assigned the L1 default at construction in buildAgentContext and
// never assigned anywhere else in the tree, so the pipeline's per-preset tier, cron's declared L0
// included, never reached the budget. A settable knob that silently held one value is worse than
// a named constant: it reads as the mechanism by which a turn chooses its size, so nobody looks
// for the reason their choice had no effect.
//
// Per-turn sizing has two real owners now, and neither is a tier: ModelContextWindow, which the
// executor sets from the model that will actually serve the turn, and Session.ContextBudgetCap,
// which a preset sets when the turn must stay small. A caller wanting a smaller budget wants the
// ceiling.
const fallbackContextBudgetTier = 1 // L1 (standard), the value the dead field always held

// windowBudget is how many input tokens the SERVING MODEL can physically hold, reserving output
// headroom via InputBudgetFraction. It returns 0 when the window is unknown.
//
// It is the one owner of that fact. Every path that sizes or RESIZES the budget must clamp to it,
// because a budget above it is not a generous budget: it is a request the provider rejects. The
// soul-cap expansion used to clamp to the L3 tier instead, a policy number with no relationship to
// the host: on a 16384-token model that permits a 32000-token budget, i.e. roughly double what the
// model can accept.
func (cc ContextConfig) windowBudget() int {
	if cc.ModelContextWindow <= 0 {
		return 0
	}
	frac := cc.InputBudgetFraction
	if frac <= 0 || frac > 1 {
		frac = defaultInputBudgetFraction
	}
	return int(float64(cc.ModelContextWindow) * frac)
}

// ContextBuilder constructs LLM requests from session state with progressive
// context loading and token budget management.
type ContextBuilder struct {
	config       ContextConfig
	systemPrompt string
	toolDefs     []llm.ToolDef

	// operativeBudget is the budget the most recent injectPreamble actually assembled against,
	// after the slow-route ceiling and the soul-cap raise. Atomic because it is written during a
	// build and read by the turn's diagnostics; see InputBudget for why the nominal budget was
	// not good enough to record.
	operativeBudget atomic.Int64
	memory          string // current memory block
	memoryIndex     string // lightweight memory index for recall_memory
	toolCatalog     string // thin tool catalog injected so the model can call request_tools

	// dynamicGroundingTail is the per-turn-varying grounding block (selected-tool count,
	// proof obligations, capability snapshot, Local time / runtime metadata) that
	// BuildSystemPromptParts splits off from the stable system prefix. It is injected as its
	// OWN system message positioned AFTER the tool catalog, past the byte-stable static
	// framework, so a per-turn change (esp. Local time ticking) can never perturb msg[0] and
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

// InputBudget is the token budget the LAST assembled request was actually built against, exposed
// so the turn can RECORD it. See the context_budget_resolved event: the budget was previously
// observable only when it was exceeded, which made a correct budget indistinguishable from an
// absent one.
//
// It reports the OPERATIVE budget, not the nominal one. It used to return effectiveBudget(), which
// is only the starting value: injectPreamble then lowers it on a slow local route and raises it for
// an oversized soul, so the event faithfully recorded a number no assembly had used. A turn that
// shipped 20268 tokens into a 16384-token window recorded "input_budget: 12288" four times, and the
// instrument's agreement with itself read as evidence that the budget was not the problem. Falls
// back to the nominal budget before the first build, so a caller never reads a bare zero.
func (cb *ContextBuilder) InputBudget() int {
	if cb == nil {
		return 0
	}
	if operative := cb.operativeBudget.Load(); operative > 0 {
		return int(operative)
	}
	return cb.config.effectiveBudget()
}

// Tools returns the tool set this builder will put on the request.
//
// It exists so a caller that must reason about the turn's tools (the context-window sizer: routing
// eligibility is tool-gated, so the serving model depends on them) reads the SAME set that ships
// rather than re-deriving it from the session. Re-deriving is how the sizer ended up asking the
// router about a tool-free request and getting a different model than the one that served the turn.
func (cb *ContextBuilder) Tools() []llm.ToolDef {
	if cb == nil {
		return nil
	}
	return cb.toolDefs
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
// message after the tool catalog (see the field doc). Empty leaves it off: a turn whose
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
// Empty notes are silently ignored: upstream stages emit "" when the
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
// Empty / whitespace-only overlay entries are silently skipped: upstream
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
		// A met obligation stops forcing. Forcing again after the tool returned proof leaves the
		// model no legal final answer: a provider that honours "required" then fails the turn
		// ("ignored tool_choice=required"). Recorded on vince bench turn c24fc38c (recall_memory
		// succeeded, follow-up still forced).
		if requiredActionProofPresent(session, string(class)) {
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
