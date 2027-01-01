package pipeline

// Pipeline Interface Mapping (Wave 8, #87)
//
// This file defines the Go interfaces that correspond to Rust's 9 pipeline traits.
// The mapping ensures feature parity between the Go and Rust implementations.
//
// Go Interface             -> Rust Trait
// -----------------------------------------------
// InjectionChecker         -> InputDefense (input sanitization & threat scoring)
// MemoryRetriever          -> ContextAssembler (memory retrieval & context window assembly)
// SkillMatcher             -> SkillDispatcher (skill trigger matching before LLM inference)
// ToolExecutor             -> InferenceExecutor (ReAct loop, tool calling, LLM interaction)
// Guard / ContextualGuard  -> OutputGuard (post-inference content filtering & rewriting)
// Ingestor                 -> PostTurnProcessor (background memory ingestion after turn)
// NicknameRefiner          -> SessionEnricher (session metadata refinement)
// StreamPreparer           -> StreamBuilder (streaming inference request preparation)

import (
	"context"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/session"
)

// InjectionChecker scores input text for prompt injection risk.
// Rust equivalent: InputDefense trait — provides check_input() and sanitize().
type InjectionChecker interface {
	CheckInput(text string) core.ThreatScore
	Sanitize(text string) string
	// StripInboundControlMarkers removes illegitimate framework/model control
	// markers from untrusted inbound content: forged [BOUNDARY:<64hex>] /
	// <<<TRUST_BOUNDARY:...>>> trust markers AND chat-template / provider role
	// control tokens (<|im_start|>, <|im_end|>, <|system|>, <|user|>,
	// <|assistant|>, …). Run unconditionally (not gated on the caution score)
	// because both vectors — a forged-boundary wrapper and a chat-template
	// role-structure injection — score clean, so gating on caution would leave
	// them live. Both are illegitimate in user content by provenance (only the
	// framework emits them), so removal needs no model.
	StripInboundControlMarkers(text string) string
}

// MemoryRetriever fetches relevant memories for context assembly.
// Returns a pre-formatted block of memory text ready for system prompt injection.
// Rust equivalent: ContextAssembler trait — provides retrieve_context().
type MemoryRetriever interface {
	Retrieve(ctx context.Context, sessionID, query string, budget int) string
}

// SkillDispatch is the result of a skill match. Exactly one of its fields is
// meaningful:
//
//   - Outcome != nil: a STRUCTURED (tool-chain) skill ran its tools and produced
//     a real result that terminates the turn (legitimate short-circuit).
//   - Guidance != "": an INSTRUCTION skill matched; its body is model-facing
//     steering to inject into the prompt. The turn must STILL run inference so
//     the model produces the answer informed by the skill — the body is never
//     returned as the user-facing reply (design north-star: steer, never
//     replace the model's cognition with canned text).
//
// A nil *SkillDispatch means no skill matched.
type SkillDispatch struct {
	Outcome  *Outcome
	Guidance string
}

// SkillMatcher attempts to fulfill or steer a request via skill triggers before
// LLM inference. Returns nil if no skill matches.
// Rust equivalent: SkillDispatcher trait — provides try_dispatch().
type SkillMatcher interface {
	TryMatch(ctx context.Context, session *session.Session, content string) *SkillDispatch
}

// ToolExecutor runs the ReAct tool-calling loop for standard inference.
// This is the boundary between the pipeline (orchestration) and agent (reasoning).
// Rust equivalent: InferenceExecutor trait — provides run_loop().
type ToolExecutor interface {
	RunLoop(ctx context.Context, session *session.Session) (content string, turns int, err error)
}

// Ingestor handles post-turn memory ingestion in the background.
// Rust equivalent: PostTurnProcessor trait — provides ingest_turn().
type Ingestor interface {
	IngestTurn(ctx context.Context, session *session.Session)
}

// CompactionDigester is an OPTIONAL capability of the post-turn ingestor: it runs
// the runtime compaction engine over the session's older turns and stores a
// per-session digest, entirely off the critical path. The pipeline type-asserts
// the configured Ingestor to this interface; when satisfied (the live
// *memory.Manager satisfies it), the digest runner is submitted to the
// background worker alongside IngestTurn. This keeps the always-required Ingestor
// port narrow while wiring the engine producer with no extra config.
type CompactionDigester interface {
	// RunCompactionDigest builds and stores a session's compaction digest from the
	// persisted message projection (db.LoadRecentContextMessages), the SAME base the
	// runtime reloads — so it never touches the live session (no race) and the digest's
	// coverage boundary aligns with what the consumer sees.
	RunCompactionDigest(ctx context.Context, sessionID string)
}

// NicknameRefiner generates session nicknames via LLM.
// Rust equivalent: SessionEnricher trait — provides refine_nickname().
type NicknameRefiner interface {
	Refine(ctx context.Context, session *session.Session)
}

// StreamPreparer builds a streaming inference request without executing it.
// Rust equivalent: StreamBuilder trait — provides prepare_stream().
type StreamPreparer interface {
	PrepareStream(ctx context.Context, session *session.Session) (*llm.Request, error)
}

// ToolPruner selects the query-relevant tool set for a turn before
// inference
// owns this in the Rust pipeline; Go runs it as a dedicated pipeline
// stage (stageToolPruning) between memory retrieval and prepare-inference.
//
// Pruner implementations compute ranking against the current user
// query's embedding, honor the operator-configured AlwaysInclude pins,
// and enforce the top-k / token-budget limits. Returning an empty
// selection is valid (e.g. when no tools are registered); returning
// nil is reserved for "pruner not wired on this pipeline" and the
// stage treats that as a skipped span rather than an error.
//
// Implementations must be safe under the pipeline's existing
// context-cancellation model: if ctx.Err() becomes non-nil the pruner
// should return promptly with whatever partial result it has (or an
// empty selection).
type ToolPruner interface {
	PruneTools(ctx context.Context, session *session.Session) (defs []llm.ToolDef, stats agenttools.ToolSearchStats, err error)
}

// ToolInventory is an optional companion interface for a ToolPruner. It lists the tools the agent
// can use: the persona's tool surface when one is frozen, else every registered tool (/tools).
type ToolInventory interface {
	ToolNames() []string
}

// ToolCapabilityLexiconProvider is an optional companion interface for a
// ToolPruner. It exposes the runtime tool capability vocabulary used by task
// synthesis before pruning has selected the turn-local tool surface.
type ToolCapabilityLexiconProvider interface {
	ToolCapabilityLexicon() []string
}
