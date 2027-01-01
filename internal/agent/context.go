package agent

import (
	"strings"
	"sync"
	"sync/atomic"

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
	// ModelContextWindowSource names WHERE ModelContextWindow came from, so recorded
	// state distinguishes a measured window from a guessed one. The daemon sets it
	// alongside the window ("sidecar", "table", "unknown"); empty means unrecorded.
	ModelContextWindowSource string
	// ModelContextWindowRoute is the EXACT model spec the window was resolved for: the string
	// handed to llm.Service.RouteServedByLocalChatHost. Recorded because the sidecar-vs-table
	// decision turns entirely on this string, and a window that fell back to the table is
	// otherwise indistinguishable from a route that was never local. Empty means unrecorded.
	ModelContextWindowRoute string
	// SidecarCtxSize is the bundled chat host's resolved --ctx-size at the moment the window was
	// resolved (0 = no bundled host). With the route above it separates "the sidecar size never
	// reached the budgeter" from "the route did not resolve to the sidecar".
	SidecarCtxSize int
	// InputBudgetFraction is the share of ModelContextWindow used for input
	// context, reserving the remainder for output (default 0.75 when unset).
	InputBudgetFraction float64
	SoulMaxContextPct   float64 // Personality cap as fraction of budget (default 0.4)
	SoftTrimRatio       float64 // Start trimming at this fraction (default 0.8)
	HardClearRatio      float64 // Emergency clear at this fraction (default 0.95)
	CharsPerToken       int     // Rough estimation factor (default defaultCharsPerToken)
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

	// LightTurnNoReasoning sets NoReasoning on light conversational turns
	// (TurnWeight="light" && TaskIntent="conversation") for local hybrid-reasoning models.
	LightTurnNoReasoning bool

	// ForceNoReasoning sets NoReasoning unconditionally on local hybrid-reasoning models
	// (used for read-only autonomous agency turns when agency.read_only_no_reasoning is enabled).
	ForceNoReasoning bool
}

// defaultCharsPerToken is the estimator ratio when the config sets none. 4 chars per token
// undercounted the served models: gemma-4-12b-it-q4 tokenized recorded EA requests at 3.43 and
// 3.07 chars per token (loyd turn 9881d39b, 2026-11-25: 46549 chars = 13556 tokens, 56880 chars =
// 18516 tokens), so a request the builder priced inside its 12288-token budget overflowed the
// 16384-token window. 3 prices both recorded requests at or above their real cost.
const defaultCharsPerToken = 3

// DefaultContextConfig returns sensible defaults.
func DefaultContextConfig() ContextConfig {
	return ContextConfig{
		MaxTokens:            8192,
		SoulMaxContextPct:    0.4,
		SoftTrimRatio:        0.8,
		HardClearRatio:       0.95,
		CharsPerToken:        defaultCharsPerToken,
		AntiFadeAfter:        10,
		LightTurnNoReasoning: true,
	}
}

// SetLightTurnNoReasoning configures whether light conversational turns set NoReasoning on local models.
func (cb *ContextBuilder) SetLightTurnNoReasoning(enabled bool) {
	if cb == nil {
		return
	}
	cb.config.LightTurnNoReasoning = enabled
}

// SetForceNoReasoning forces NoReasoning=true on local hybrid-reasoning models for this turn.
func (cb *ContextBuilder) SetForceNoReasoning(enabled bool) {
	if cb == nil {
		return
	}
	cb.config.ForceNoReasoning = enabled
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
// unrecognized model with no bundled ctx-size, where llm.ClampContextWindow returns 0).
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
	budget := int(float64(cc.ModelContextWindow) * frac)
	if maxForOutput := cc.ModelContextWindow - llm.ReservedOutputTokens(cc.ModelContextWindow); maxForOutput > 0 && budget > maxForOutput {
		budget = maxForOutput
	}
	return budget
}

// ContextBuilder constructs LLM requests from session state with progressive
// context loading and token budget management.
type ContextBuilder struct {
	config       ContextConfig
	systemPrompt string
	toolDefs     []llm.ToolDef

	// frozenToolNames are the tool NAMES of the FROZEN persona surface for this turn
	// (KOP-419), carried from the session. boundToolPreamble widens its eviction floor
	// by this set, so the budget evictor can never cut a tool out of the frozen prefix:
	// the freeze exists to keep those bytes identical turn to turn, and evicting one
	// clears the llama.cpp prefix cache the freeze was added to preserve. The memory bands
	// yield instead (yieldMemoryToConversationFloor) and the trailing overlay is capped
	// (resolveTrailingOverlay). What they cannot cover is recorded as a residual, and the
	// assembled prompt may then exceed the model's real n_ctx -- the accepted cost of the
	// decision, and the same trade boundToolDefsToBudget already makes for the mandatory floor.
	//
	// Empty on a ranked turn, which keeps the evictor's normal mandatory floor. It holds
	// NAMES, not a bool: a bool would mean "protect everything in cb.toolDefs", and
	// mid-turn request_tools hydration APPENDS to cb.toolDefs, so a bool would protect
	// hydrated tools too and disable the overflow backstop entirely.
	frozenToolNames []string

	// toolEviction carries the facts of the most recent boundToolPreamble eviction out of
	// the build path to the turn diagnostics. There is no context.Context anywhere on the
	// ContextBuilder build path, so boundToolPreamble cannot reach an InferenceObserver to
	// record the event itself; plumbing a ctx would change three signatures. This follows
	// the operativeBudget shape instead: the build WRITES the facts here, and
	// recordPromptInventory (which already holds the observer) READS them back and emits.
	// Guarded by a mutex rather than split across atomics so the recorded event cannot tear
	// into an incoherent mix of two builds.
	toolEvictionMu sync.Mutex
	toolEviction   *toolEvictionFacts
	// memoryYield parks the facts of yieldMemoryToConversationFloor the same way, under the
	// same mutex.
	memoryYield *memoryYieldFacts
	// yieldFrozen is the memory cut this turn's first build made, reused by later builds with
	// the same band inputs so the prompt prefix stays append-only (KOP-398). Same mutex.
	yieldFrozen *frozenYield

	// operativeBudget is the budget the most recent injectPreamble actually assembled against,
	// after the slow-route ceiling and the soul-cap raise. Atomic because it is written during a
	// build and read by the turn's diagnostics; see InputBudget for why the nominal budget was
	// not good enough to record.
	operativeBudget atomic.Int64

	// promptCalibMu guards measuredPromptOverhead: the gap (actual - estimated) between the
	// provider's reported prompt_tokens on the previous call and estimateRequestTokens for
	// that request (KOP-498). Adding it to subsequent estimates yields measured_base + delta
	// so input_budget and model_context_window - reserved_output bind the real prompt size.
	promptCalibMu          sync.Mutex
	measuredPromptOverhead int
	memory                 string // current memory block
	memoryIndex            string // lightweight memory index for recall_memory
	toolCatalog            string // thin tool catalog injected so the model can call request_tools
	lessons                string // lessons from the principal's corrections (S1); part of the fixed head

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

// SetFrozenToolNames marks which of the turn's tools belong to the FROZEN persona
// surface, so the budget evictor cannot cut one of them (see frozenToolNames). Set
// only on the persona path. A ranked turn leaves it unset, and a mid-turn narrowing
// of the surface (a subagent scope) must NOT inherit the parent turn's set. Stores a
// copy so later mutations don't leak through a shared backing array.
func (cb *ContextBuilder) SetFrozenToolNames(names []string) {
	cb.frozenToolNames = append([]string(nil), names...)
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

// SetLessons sets the lesson block (docs/design/dreaming-corrections.md). It goes after the tool
// catalog, in the fixed head: its bytes change only when curation writes a lesson, so the prompt
// ledger re-reads the prompt then and keeps the cache on every other turn.
func (cb *ContextBuilder) SetLessons(block string) { cb.lessons = block }

// SetDynamicGroundingTail sets the per-turn grounding tail injected as its own system
// message after the tool catalog (see the field doc). Empty leaves it off: a turn whose
// prompt has no dynamic tail keeps the same message shape as before.
func (cb *ContextBuilder) SetDynamicGroundingTail(tail string) { cb.dynamicGroundingTail = tail }

// AppendDynamicGroundingTail appends an optional turn-scoped note (such as spoken
// cadence on voice/listen channels) to the per-turn grounding tail without touching
// the byte-stable system prompt prefix.
func (cb *ContextBuilder) AppendDynamicGroundingTail(note string) {
	note = strings.TrimSpace(note)
	if note == "" {
		return
	}
	if strings.TrimSpace(cb.dynamicGroundingTail) == "" {
		cb.dynamicGroundingTail = note
		return
	}
	cb.dynamicGroundingTail = cb.dynamicGroundingTail + "\n\n" + note
}

// SetModelContextWindow sets the resolved model's input context window so the
// budget tracks the model's real capacity instead of the fixed tier. A value of
// 0 (unknown model) leaves the tier fallback in effect.
//
// The SOURCE is required rather than optional: a window this system got wrong for three days
// on two hosts is a number no reader should have to trust on sight, and a caller that cannot
// say where its number came from is a caller that has not checked.
func (cb *ContextBuilder) SetModelContextWindow(w int, source string) {
	cb.config.ModelContextWindow = w
	cb.config.ModelContextWindowSource = source
}

// ModelContextWindow returns the resolved model's input context window in tokens (0 = unknown).
func (cb *ContextBuilder) ModelContextWindow() int { return cb.config.ModelContextWindow }

// ModelContextWindowSource returns where ModelContextWindow came from ("" = unrecorded).
func (cb *ContextBuilder) ModelContextWindowSource() string {
	return cb.config.ModelContextWindowSource
}

// SetContextWindowProvenance records WHICH model spec the window was resolved for and WHAT
// --ctx-size the bundled chat host had at that moment. The window has now been sized off the
// static name table three times while a local sidecar served a larger window, and each time the
// recorded state could say the window was a guess but not WHY the sidecar lost. These two fields
// separate "the sidecar size never reached the budgeter" from "the route did not resolve to the
// sidecar".
func (cb *ContextBuilder) SetContextWindowProvenance(route string, sidecarCtxSize int) {
	cb.config.ModelContextWindowRoute = route
	cb.config.SidecarCtxSize = sidecarCtxSize
}

// ModelContextWindowRoute returns the model spec the window was resolved for ("" = unrecorded).
func (cb *ContextBuilder) ModelContextWindowRoute() string {
	return cb.config.ModelContextWindowRoute
}

// SidecarCtxSize returns the bundled chat host's --ctx-size at window resolution (0 = none).
func (cb *ContextBuilder) SidecarCtxSize() int { return cb.config.SidecarCtxSize }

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
