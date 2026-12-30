package core

import "fmt"

// System-wide size and rate limits.
const (
	// MaxUserMessageBytes is the maximum size of a user message (100 KB).
	MaxUserMessageBytes = 100 * 1024

	// MaxFileReadBytes is the maximum file read size for tools (10 MB).
	MaxFileReadBytes = 10 * 1024 * 1024

	// MaxObsidianNoteBytes is the maximum Obsidian note size (5 MB).
	MaxObsidianNoteBytes = 5 * 1024 * 1024

	// MaxDeliveryItemBytes is the maximum delivery queue item size (100 KB).
	MaxDeliveryItemBytes = 100 * 1024

	// DefaultMCPConnectTimeoutSeconds bounds connect, TLS and response headers of an sse MCP
	// server when its entry sets connect_timeout_seconds = 0.
	DefaultMCPConnectTimeoutSeconds = 10

	// MaxInterviewTurns caps interview sessions to prevent unbounded growth.
	MaxInterviewTurns = 200

	// DefaultMaxReactTurns is the ReAct turn ceiling for one autonomous run when
	// agent.autonomy_max_react_turns is 0 (auto). Headroom matters: a complex web workflow
	// (v1.6.0 find -> apply many fields -> record) takes ~30 turns, and a ceiling below that
	// ends the run mid-workflow. Set well ABOVE the previously hardcoded 40 so the observed
	// worst case keeps real margin rather than sitting just under the cap. This is the SINGLE
	// source for that number -- it must never be re-spelled as a literal in the loop.
	DefaultMaxReactTurns = 100

	// DefaultMaxReadOnlyExploration is the consecutive read-only exploration call ceiling on
	// execute_directly turns when agent.max_read_only_exploration is 0 (auto).
	DefaultMaxReadOnlyExploration = 4

	// DefaultReadOnlyHardCapMultiplier derives the per-turn total read-only call ceiling
	// (3 * effective max_read_only_exploration) when agent.read_only_hard_cap is 0 (auto).
	DefaultReadOnlyHardCapMultiplier = 3

	// DefaultToolWorkLedgerEntries is how many prior tool actions a rebuilt session replays to the
	// model as "already done" when session.tool_work_ledger_entries is 0 (auto). It bounds a real
	// tradeoff: too few and a resumed long workflow redoes steps it already completed; too many and
	// the ledger crowds the turn's context. Sized for one long web workflow, not a whole session.
	DefaultToolWorkLedgerEntries = 40

	// DefaultMemoryRecallBatchMax bounds one batched recall when memory.recall_batch_max is 0
	// (auto). A batch exists to collapse the round trips an agent spends gathering facts; too low
	// and it keeps paying per fact, too high and one call dumps the store into the turn, trading a
	// call-count problem for the worse context problem. Sized for the facts a multi-step task needs
	// up front (brief, profile, artifact locations), not for bulk retrieval.
	DefaultMemoryRecallBatchMax = 8

	// DefaultMemoryRecallMaxOutputBytes caps bytes returned by one recall_memory call when
	// memory.recall_max_output_bytes is 0 (auto), preventing single recalls from bloating
	// every subsequent ReAct iteration in the turn.
	DefaultMemoryRecallMaxOutputBytes = 4096

	// DefaultVoiceStreamMinChars is the minimum character length for a streamed TTS
	// sentence chunk before coalescing short fragments (voice.stream_min_chars = 0).
	DefaultVoiceStreamMinChars = 24
	// DefaultListenMidClauseHangoverMultiplier scales HangoverFrames when adaptive
	// end-of-turn detection sees an incomplete trailing clause.
	DefaultListenMidClauseHangoverMultiplier = 2.0
	// DefaultCameraWatchIntervalSeconds is the default polling interval for visual watches.
	DefaultCameraWatchIntervalSeconds = 5
	// DefaultCameraWatchMaxDurationMinutes caps how long a visual watch may run.
	DefaultCameraWatchMaxDurationMinutes = 60

	// Forget-memory tool blast-radius bounds: operator-only supersession of poisoned or mistaken
	// recall entries requires at least MinForgetMemoryQueryRunes characters for substring queries
	// and refuses to mutate more than max_matches (default DefaultForgetMemoryMaxMatches, ceiling
	// MaxForgetMemoryMatches) in one call.
	DefaultForgetMemoryMaxMatches = 10
	MaxForgetMemoryMatches        = 25
	MinForgetMemoryQueryRunes     = 3

	// Memory retrieval defaults (memory.turn_budget_tokens and the keys after it). These are the values
	// that were literals in the retrieval path before they became settings; an instance that sets
	// nothing gets exactly this behaviour. Each key is 0 = auto (this value).
	//
	// DefaultMemoryTurnBudgetTokens is the memory a turn may retrieve. It is the largest recall lever
	// measured (2026-12-09, 117 recall cases: 67 at 2,048 tokens, 73 at 4,096, 77 at 8,192), traded
	// against prompt size on the serving model.
	DefaultMemoryTurnBudgetTokens = 2048
	// DefaultMemoryComplexBudgetFactor scales the budget for a question the task synthesis rates complex.
	DefaultMemoryComplexBudgetFactor = 2.0
	// DefaultMemoryLongConversationBudgetFactor scales the budget once a session is longer than
	// DefaultMemoryLongConversationTurns, where the history already carries recent context.
	DefaultMemoryLongConversationBudgetFactor = 0.5
	DefaultMemoryLongConversationTurns        = 10
	// DefaultMemoryCandidateLimit is how many rows one search leg or one tier query returns before
	// fusion and ranking.
	DefaultMemoryCandidateLimit = 20
	// DefaultMemoryRRFK is the k of reciprocal rank fusion: higher flattens the weight of rank.
	DefaultMemoryRRFK = 60.0
	// DefaultMemoryOutsideRankWeight scales the rank of a row from outside text against a row of the
	// principal's in the same tier (memory.outside_rank_weight). Set by the 2026-12-16 sweep on a
	// store copy (docs/design/dreaming-f6-sources.md).
	DefaultMemoryOutsideRankWeight = 0.7
	// DefaultMemoryEvidenceTokens is the expected size of one evidence item; the budget divided by it
	// caps how many items the reranker keeps, and never fewer than DefaultMemoryEvidenceMinItems.
	DefaultMemoryEvidenceTokens   = 50
	DefaultMemoryEvidenceMinItems = 5
	// DefaultMemoryWorkingScanRows is how many recent working-memory rows of a session are read.
	DefaultMemoryWorkingScanRows = 60
	// DefaultMemoryGraphScanRows is how many knowledge-graph facts are read before ranking.
	DefaultMemoryGraphScanRows = 200
	// DefaultMemoryAmbientHours and DefaultMemoryAmbientRows bound the recent episodic rows every turn
	// gets as ambient context, whatever it asks.
	DefaultMemoryAmbientHours = 2
	DefaultMemoryAmbientRows  = 5
	// DefaultMemoryProceduralStatRows is how many tool success counters the procedural tier reads;
	// DefaultMemoryProceduralItemRows is how many learned skills and procedural outcomes it reads.
	DefaultMemoryProceduralStatRows = 15
	DefaultMemoryProceduralItemRows = 5
	// DefaultMemorySkillMinSuccesses is how often a learned skill must have worked to be recalled.
	DefaultMemorySkillMinSuccesses = 2
	// DefaultMemoryCharsPerToken converts the memory token budgets to characters.
	DefaultMemoryCharsPerToken = 4
	// DefaultMemoryFilteredSearchRows is how many rows the search returns per leg when a tier then keeps
	// only its own table (procedural, relationship).
	DefaultMemoryFilteredSearchRows = 30
	// DefaultMemoryEntityContextFacts is how many facts recall shows with a contact or a place.
	DefaultMemoryEntityContextFacts = 3
	// DefaultMemoryContactWriteSeconds waits out a busy writer lock; a later recall writes again.
	DefaultMemoryContactWriteSeconds = 5

	// Memory lifecycle defaults (memory.retention). These are the values that were hard-coded
	// before they became configurable; an app that sets nothing gets exactly this behaviour.
	//
	// DefaultMemoryDecayFactor multiplies semantic confidence once per consolidation pass, so
	// unreinforced facts fade slowly rather than vanish; DefaultMemoryDecayFloor stops the fade
	// before a fact becomes unrecallable.
	DefaultMemoryDecayFactor = 0.995
	DefaultMemoryDecayFloor  = 0.1
	// DefaultMemoryColdDays is how long an active memory may go without being recalled or
	// reinforced before it is demoted to stale (demotion is reversible: stale rows still exist).
	DefaultMemoryColdDays = 90
	// DefaultMemoryStaleDays is how long a demoted memory is kept before it is deleted, counted
	// from the demotion so the window starts when the memory went stale, not when it was created.
	DefaultMemoryStaleDays = 45

	// DefaultToolResultContextBytes bounds what ONE tool result may inject into the model's context
	// when agent.tool_result_context_bytes is 0 (auto) -- now only the byte-based legacy helpers; the loop uses DefaultToolResultContextTokens.
	//
	// Sized against the SMALLEST window the framework supports serving (a 32k local model), not the
	// largest: a budget that only holds on a big cloud window is not a budget. At ~4 bytes/token
	// this is ~4k tokens, so one result costs about an eighth of that window and a handful of tool
	// calls still coexist with the prompt and the conversation. For contrast, the http_fetch result
	// that motivated this was 256 KiB -- ~64k tokens, twice the entire window, from a single call.
	DefaultToolResultContextBytes = 16 * 1024

	// ToolResultWindowShareDivisor is the share of the model's window ONE tool result may take: 1/8.
	// A window-derived budget scales with the model, where the fixed byte cap above sized every model
	// to the smallest one. Eight results then fit beside the prompt and the conversation.
	ToolResultWindowShareDivisor = 8

	// DefaultToolResultContextTokens is the per-result budget when the window is unknown and
	// agent.tool_result_context_tokens is 0 (auto): 1/8 of the smallest supported window (32k).
	DefaultToolResultContextTokens = 4096

	// ToolResultBytesPerToken converts the deprecated agent.tool_result_context_bytes to tokens. It is
	// the ratio the old default was sized with (16 KiB ~ 4k tokens).
	ToolResultBytesPerToken = 4

	// DefaultParallelToolWorkers bounds concurrent parallel-safe tool calls in one model response
	// when agent.parallel_tool_workers is 0 (auto). Four covers the usual batch of independent
	// reads without opening more simultaneous connections than a small host should carry.
	DefaultParallelToolWorkers = 4

	// MaxParkedOverflowPerTask bounds how many oversized tool results one task may park. Content
	// addressing already collapses the dominant case -- the SAME payload returned repeatedly, which
	// was 77% of all large tool output in the measured sessions -- so this bounds the remaining one:
	// a long-lived session fetching many DIFFERENT oversized things. working_memory is deliberately
	// age-exempt in retention (its lifecycle is session-owned, not clock-owned), so without a cap
	// there is nothing to stop an active session growing it without limit.
	MaxParkedOverflowPerTask = 32

	// RateLimitPerIPCap is the maximum number of per-IP rate limit entries.
	RateLimitPerIPCap = 10_000

	// RateLimitPerActorCap is the maximum number of per-actor rate limit entries.
	RateLimitPerActorCap = 5_000

	// DefaultServerPort is the default HTTP server port.
	DefaultServerPort = 18789

	// DefaultServerBind is the default HTTP server bind address.
	DefaultServerBind = "localhost"
)

// ResolveParallelToolWorkers maps agent.parallel_tool_workers to a worker count: 0 selects
// DefaultParallelToolWorkers, a negative value returns 0 (feature off), a positive value is kept.
func ResolveParallelToolWorkers(configured int) int {
	switch {
	case configured < 0:
		return 0
	case configured == 0:
		return DefaultParallelToolWorkers
	default:
		return configured
	}
}

// DefaultTurnEnvelopes are the envelope sizes when config sets none. They are the sizes the turn
// policy used as literals before they became settings.
var DefaultTurnEnvelopes = TurnEnvelopesConfig{
	Heavy:             TurnEnvelope{ContextBudget: 8192},
	Standard:          TurnEnvelope{ContextBudget: 8192},
	StandardEarly:     TurnEnvelope{ContextBudget: 4096},
	EarlySessionTurns: DefaultEarlySessionTurns,
	Widened:           TurnEnvelope{ContextBudget: 4096},
	// A light turn gets fewer tools, but the embedder still ranks which ones: the word count of a turn
	// must never decide which capabilities the model sees (2026-11-18: a short "message Zack" turn got
	// no Slack send tool).
	Conversational:    TurnEnvelope{ContextBudget: 1536, MaxTools: 6},
	ContextSetting:    TurnEnvelope{ContextBudget: 1536},
	Inspection:        TurnEnvelope{ContextBudget: 2048, MaxTools: 6},
	Delegation:        TurnEnvelope{ContextBudget: 2048, MaxTools: 8},
	AnalysisAuthoring: TurnEnvelope{ContextBudget: 2048, MaxTools: 8},
	WebRead:           TurnEnvelope{ContextBudget: 2048, MaxTools: 6},
	MemoryAction:      TurnEnvelope{ContextBudget: 2048, MaxTools: 8},
	SourceCode:        TurnEnvelope{ContextBudget: 3072, MaxTools: 8},
	Scheduling:        TurnEnvelope{ContextBudget: 2048, MaxTools: 4},
	ArtifactWrite:     TurnEnvelope{ContextBudget: 2048, MaxTools: 6},
	DirectExecution:   TurnEnvelope{ContextBudget: 2048, MaxTools: 6},
}

// DefaultEarlySessionTurns is how many turns of a session get the early standard envelope.
const DefaultEarlySessionTurns = 3

func (e TurnEnvelope) orDefault(def TurnEnvelope) TurnEnvelope {
	return TurnEnvelope{ContextBudget: orDefault(e.ContextBudget, def.ContextBudget), MaxTools: orDefault(e.MaxTools, def.MaxTools)}
}

// Resolved returns the envelopes with every unset key at its default.
func (c TurnEnvelopesConfig) Resolved() TurnEnvelopesConfig {
	d := DefaultTurnEnvelopes
	return TurnEnvelopesConfig{
		Heavy:             c.Heavy.orDefault(d.Heavy),
		Standard:          c.Standard.orDefault(d.Standard),
		StandardEarly:     c.StandardEarly.orDefault(d.StandardEarly),
		EarlySessionTurns: orDefault(c.EarlySessionTurns, d.EarlySessionTurns),
		Widened:           c.Widened.orDefault(d.Widened),
		Conversational:    c.Conversational.orDefault(d.Conversational),
		ContextSetting:    c.ContextSetting.orDefault(d.ContextSetting),
		Inspection:        c.Inspection.orDefault(d.Inspection),
		Delegation:        c.Delegation.orDefault(d.Delegation),
		AnalysisAuthoring: c.AnalysisAuthoring.orDefault(d.AnalysisAuthoring),
		WebRead:           c.WebRead.orDefault(d.WebRead),
		MemoryAction:      c.MemoryAction.orDefault(d.MemoryAction),
		SourceCode:        c.SourceCode.orDefault(d.SourceCode),
		Scheduling:        c.Scheduling.orDefault(d.Scheduling),
		ArtifactWrite:     c.ArtifactWrite.orDefault(d.ArtifactWrite),
		DirectExecution:   c.DirectExecution.orDefault(d.DirectExecution),
	}
}

func (c *Config) validateTurnEnvelopes() error {
	t := c.TurnEnvelopes
	if t.EarlySessionTurns < 0 {
		return fmt.Errorf("%w: turn_envelopes.early_session_turns must not be negative", ErrConfig)
	}
	for name, e := range map[string]TurnEnvelope{
		"heavy": t.Heavy, "standard": t.Standard, "standard_early": t.StandardEarly, "widened": t.Widened,
		"conversational": t.Conversational, "context_setting": t.ContextSetting, "inspection": t.Inspection,
		"delegation": t.Delegation, "analysis_authoring": t.AnalysisAuthoring, "web_read": t.WebRead,
		"memory_action": t.MemoryAction, "source_code": t.SourceCode, "scheduling": t.Scheduling,
		"artifact_write": t.ArtifactWrite, "direct_execution": t.DirectExecution,
	} {
		if e.ContextBudget < 0 || e.MaxTools < 0 {
			return fmt.Errorf("%w: turn_envelopes.%s must not be negative", ErrConfig, name)
		}
	}
	return nil
}

// MemoryRetrievalSettings is the memory retrieval part of MemoryConfig with every 0 = auto key
// resolved to its default. Read the settings through MemoryConfig.RetrievalSettings so the defaults
// live in one place.
type MemoryRetrievalSettings struct {
	TurnBudgetTokens             int
	ActiveContextBudgetTokens    int
	ComplexBudgetFactor          float64
	LongConversationBudgetFactor float64
	LongConversationTurns        int
	CandidateLimit               int
	RRFK                         float64
	OutsideRankWeight            float64
	EvidenceTokens               int
	EvidenceMinItems             int
	WorkingScanRows              int
	GraphScanRows                int
	AmbientHours                 int
	AmbientRows                  int
	ProceduralStatRows           int
	ProceduralItemRows           int
	SkillMinSuccesses            int
	CharsPerToken                int
	FilteredSearchRows           int
	EntityContextFacts           int
	ContactWriteSeconds          int
}

// RetrievalSettings resolves the memory retrieval keys: a key of 0 takes its default.
func (m MemoryConfig) RetrievalSettings() MemoryRetrievalSettings {
	return MemoryRetrievalSettings{
		TurnBudgetTokens:             orDefault(m.TurnBudgetTokens, DefaultMemoryTurnBudgetTokens),
		ActiveContextBudgetTokens:    m.EffectiveActiveContextBudgetTokens(),
		ComplexBudgetFactor:          orDefault(m.ComplexBudgetFactor, DefaultMemoryComplexBudgetFactor),
		LongConversationBudgetFactor: orDefault(m.LongConversationBudgetFactor, DefaultMemoryLongConversationBudgetFactor),
		LongConversationTurns:        orDefault(m.LongConversationTurns, DefaultMemoryLongConversationTurns),
		CandidateLimit:               orDefault(m.CandidateLimit, DefaultMemoryCandidateLimit),
		RRFK:                         orDefault(m.RRFK, DefaultMemoryRRFK),
		OutsideRankWeight:            orDefault(m.OutsideRankWeight, DefaultMemoryOutsideRankWeight),
		EvidenceTokens:               orDefault(m.EvidenceTokens, DefaultMemoryEvidenceTokens),
		EvidenceMinItems:             orDefault(m.EvidenceMinItems, DefaultMemoryEvidenceMinItems),
		WorkingScanRows:              orDefault(m.WorkingScanRows, DefaultMemoryWorkingScanRows),
		GraphScanRows:                orDefault(m.GraphScanRows, DefaultMemoryGraphScanRows),
		AmbientHours:                 orDefault(m.AmbientHours, DefaultMemoryAmbientHours),
		AmbientRows:                  orDefault(m.AmbientRows, DefaultMemoryAmbientRows),
		ProceduralStatRows:           orDefault(m.ProceduralStatRows, DefaultMemoryProceduralStatRows),
		ProceduralItemRows:           orDefault(m.ProceduralItemRows, DefaultMemoryProceduralItemRows),
		SkillMinSuccesses:            orDefault(m.SkillMinSuccesses, DefaultMemorySkillMinSuccesses),
		CharsPerToken:                orDefault(m.CharsPerToken, DefaultMemoryCharsPerToken),
		FilteredSearchRows:           orDefault(m.FilteredSearchRows, DefaultMemoryFilteredSearchRows),
		EntityContextFacts:           orDefault(m.EntityContextFacts, DefaultMemoryEntityContextFacts),
		ContactWriteSeconds:          orDefault(m.ContactWriteSeconds, DefaultMemoryContactWriteSeconds),
	}
}
