package memory

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"kopos/internal/db"
	"kopos/internal/errbus"
	"kopos/internal/llm"
	"kopos/internal/session"
	"kopos/internal/textutil"
)

// TierBudget defines token allocation percentages per tier.
type TierBudget struct {
	Working      float64
	Episodic     float64
	Semantic     float64
	Procedural   float64
	Relationship float64
}

// DefaultTierBudget returns the standard allocation.
func DefaultTierBudget() TierBudget {
	return TierBudget{
		Working:      0.30,
		Episodic:     0.25,
		Semantic:     0.20,
		Procedural:   0.15,
		Relationship: 0.10,
	}
}

// Config controls the memory manager.
type Config struct {
	Budgets             TierBudget
	ToolSummaryMaxChars int
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		Budgets: DefaultTierBudget(),
	}
}

// TurnType classifies what kind of conversation turn occurred.
type TurnType int

const (
	TurnReasoning TurnType = iota
	TurnToolUse
	TurnFinancial
	TurnSocial
	TurnCreative
)

// Manager handles memory ingestion and retrieval across the layered stores.
type Manager struct {
	config                   Config
	store                    *db.Store
	errBus                   *errbus.ErrorBus
	embedClient              *llm.EmbeddingClient // shared client, set once at boot; it self-rebinds on reprovision (see llm.EmbeddingClient.Rebind)
	compactionCompleter      llm.Completer
	compactionModel          string
	compactionSummaryEnabled bool
}

// NewManager creates a memory manager with the given config.
func NewManager(cfg Config, store *db.Store) *Manager {
	return &Manager{config: cfg, store: store}
}

// SetErrBus wires the centralized error bus (called after construction in daemon).
func (mm *Manager) SetErrBus(eb *errbus.ErrorBus) { mm.errBus = eb }

// SetEmbeddingClient attaches the shared embedding client for ingestion-time
// embedding. Called once during boot wiring. When set, newly stored episodic and
// semantic memories are embedded and persisted to the embeddings table, enabling
// hybrid retrieval via cosine similarity. The client self-rebinds on reprovision,
// so the semantic tier activates here without re-calling this setter.
func (mm *Manager) SetEmbeddingClient(ec *llm.EmbeddingClient) { mm.embedClient = ec }

// SetCompactionSummarizer configures the optional KOP-298 compaction summary model
// pass. When enabled is false or completer is nil, compaction runs deterministically.
func (mm *Manager) SetCompactionSummarizer(completer llm.Completer, model string, enabled bool) {
	mm.compactionCompleter = completer
	mm.compactionModel = strings.TrimSpace(model)
	mm.compactionSummaryEnabled = enabled
}

// embedAndStore generates an embedding for content and persists it to the
// embeddings table.
//
// This is a best-effort operation: embedding failures are logged and swallowed
// so they never block memory ingestion. The consolidation pipeline backfills
// any entries that were missed (e.g., due to transient provider errors).
func (mm *Manager) embedAndStore(ctx context.Context, sourceTable, sourceID, content string) {
	ec := mm.embedClient
	if ec == nil || mm.store == nil {
		return
	}
	vec, err := ec.EmbedSingle(ctx, content, llm.TaskSearchDocument)
	if err != nil {
		log.Debug().Err(err).Str("source", sourceTable).Msg("embedAndStore: embedding failed, will backfill later")
		return
	}
	if len(vec) == 0 {
		return
	}
	version, ok := ec.StorableVersion(vec)
	if !ok {
		log.Warn().Str("source", sourceTable).Str("id", sourceID).Str("provider_version", ec.CurrentEmbeddingVersion()).
			Msg("embedAndStore: provider fell back to n-gram, vector not stored; backfill will retry")
		return
	}

	preview := safeUTF8Truncate(content, 200)
	blob := db.EmbeddingToBlob(vec)

	// Tag with the current embedding scheme fingerprint so this primary write
	// path matches what the version-gated consolidation backfill expects.
	// Omitting it would leave every freshly-ingested vector NULL-versioned, so
	// the backfill would treat it as stale and re-embed (+ clobber) it every run.
	_, err = mm.store.ExecContext(ctx,
		`INSERT OR IGNORE INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions, embedding_version)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		db.NewID(), sourceTable, sourceID, preview, blob, len(vec), version)
	if err != nil {
		log.Debug().Err(err).Str("source", sourceTable).Msg("embedAndStore: insert failed")
		return
	}
}

// PromoteSessionSummary extracts the top working memory entries for a session
// and stores them as a semantic memory summary. Called on session archival so
// new sessions can start with context from the previous session.
func (mm *Manager) PromoteSessionSummary(ctx context.Context, sessionID string) {
	if mm.store == nil {
		return
	}

	rows, err := mm.store.QueryContext(ctx,
		`SELECT content, COALESCE(tags, '') FROM working_memory WHERE session_id = ?
		 ORDER BY importance DESC, created_at DESC LIMIT 5`, sessionID)
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()

	var parts []string
	untrustedSource := ""
	totalLen := 0
	for rows.Next() {
		var content, rawTags string
		if rows.Scan(&content, &rawTags) != nil {
			continue
		}
		if totalLen+len(content) > 500 {
			break
		}
		parts = append(parts, content)
		totalLen += len(content)
		if src := UntrustedSourceFromTags(unmarshalTags(rawTags)); src != "" && untrustedSource == "" {
			untrustedSource = src
		}
	}
	if len(parts) == 0 {
		return
	}

	summary := strings.Join(parts, "; ")
	// Observed, not asserted: a session summary is the agent's record of a turn it conducted, and
	// that turn may have handled untrusted material.
	if untrustedSource != "" {
		// A summarized entry came from a turn that read outside-author text (KOP-311).
		mm.holdForReview(ctx, ReviewCandidate{Layer: ReviewLayerSemantic, Origin: ReviewOriginSessionSummary,
			Category: "session_summary", Key: sessionID, Value: summary, Provenance: ProvenanceObserved,
			UntrustedSource: untrustedSource})
		return
	}
	mm.storeSemanticMemory(ctx, "session_summary", sessionID, summary, ProvenanceObserved)
}

// ToolEventClassification marks an episodic row that holds the start of a tool output. A recall
// shows it to the model, but it is not an answer to the user The model writes the reply.
const ToolEventClassification = "tool_event"

// derivableTools are tools whose output is ephemeral and should NOT be stored
// as episodic memory (Rust: is_derivable). Storing these leads to stale-fact
// hallucinations (e.g., "5 files found" persisted forever).
var derivableTools = map[string]bool{
	"list_directory":     true,
	"list-subagents":     true,
	"get_wallet_balance": true,
	"read_file":          true,
	"list_skills":        true,
	"get_session":        true,
	"get_config":         true,
	"list_sessions":      true,
	"list_tools":         true,
	"search_web":         true,
	// Ephemeral filesystem scan ({root, project_count, projects}): persisting it
	// let its "project" tokens match fact queries like "project codename" and the
	// agent grounded on the scan instead of the real fact (memory-grounding RCA).
	"inventory_projects": true,
	// Meta-recall output (a recall_memory result's ranked value list):
	// persisting a recall result as a memory creates recursive recall noise that
	// matches later fact queries (observed polluting product-launch-date recall).
	"recall_memory": true,
}

// DerivableToolNames returns the canonical list of tools whose output is
// ephemeral. It is the single source for both ingestion-time skipping and the
// consolidation stale-marking phase, so the two never drift apart.
func DerivableToolNames() []string {
	names := make([]string, 0, len(derivableTools))
	for name := range derivableTools {
		names = append(names, name)
	}
	return names
}

// IngestTurn processes a completed turn and stores relevant memories.
// Each tier write is independent; failures in one tier don't cascade.
// Matches Rust's ingest_turn with all tier-specific logic.
func (mm *Manager) IngestTurn(ctx context.Context, session *session.Session) {
	if mm.store == nil {
		return
	}

	messages := session.Messages()
	if len(messages) == 0 {
		return
	}

	last := messages[len(messages)-1]
	turnType := classifyTurn(messages)
	// The outside-author source of this turn, or "" (KOP-311). The agent loop marked each result.
	taintSource := session.TurnOutsideAuthorSource()
	var turnTags []string
	if taintSource != "" {
		turnTags = []string{UntrustedTag(taintSource)}
	}

	// Embedding-based classification upgrade: if keyword-based classification
	// returned a non-ToolUse type and an embed client is available, try
	// embedding-based classification for better accuracy.
	if ec := mm.embedClient; turnType != TurnToolUse && ec != nil {
		for i := len(messages) - 1; i >= 0; i-- {
			if messages[i].Role == "user" && messages[i].Content != "" {
				if embType, ok := classifyTurnWithEmbeddings(ctx, ec, messages[i].Content); ok {
					turnType = embType
				}
				break
			}
		}
	}

	// Working memory: store turn summary with correct importance (Rust: importance=3).
	// Recall-hygiene: a pure greeting / bare acknowledgement / bot self-status carries no
	// recallable fact — storing it makes it retrievable, so it gets recalled and re-emitted
	// (the self-reinforcing greeting loop on a small local model). Skip those; keep all
	// substantive replies (the predicate is high-precision by design — see #18).
	if last.Role == "assistant" && last.Content != "" {
		if shouldSkipLowValueTurnSummary(last.Content) {
			log.Debug().Msg("skipping low-value turn summary (greeting/ack/self-status) in memory ingestion")
		} else {
			summary := safeUTF8Truncate(last.Content, 200)
			mm.storeWorkingMemoryTagged(ctx, session.ID, "turn_summary", summary, 3, turnTags)
		}
	}

	// Episodic: tool use events (skip derivable tools to avoid stale facts).
	if turnType == TurnToolUse {
		for _, m := range messages {
			if m.Role == "tool" {
				if derivableTools[m.Name] {
					log.Debug().Str("tool", m.Name).Msg("skipping derivable tool in memory ingestion")
					continue
				}
				var event string
				if mm.config.ToolSummaryMaxChars > 0 {
					event = summarizeToolOutputWithLimit(m.Name, m.Content, mm.config.ToolSummaryMaxChars)
				} else {
					event = summarizeToolOutput(m.Name, m.Content)
				}
				// Volatile/noise tool events (failures, empty results, transport
				// plumbing, and one-time mutable-state mutations) must not become
				// durable recallable memory — that is the cron-confabulation root
				// cause, where a stale "created cron job X" record resurfaced as a
				// current fact. The owning table is the source of truth, not memory.
				if shouldSkipVolatileToolEventMemory(event) {
					log.Debug().Str("tool", m.Name).Msg("skipping volatile/noise tool event in memory ingestion")
					continue
				}
				// Dedup check: don't store if identical episodic content exists.
				if !mm.episodicContentExists(ctx, event) {
					source := ""
					if m.OutsideAuthor {
						source = m.Name
					}
					mm.storeEpisodicMemoryMarked(ctx, ToolEventClassification, event, 7, source)
				}
			}
		}
	}

	// Episodic: financial interactions (importance=8).
	//
	// The turn is tagged TurnFinancial from the USER message's wording, but the
	// row we persist is the ASSISTANT reply. A user can mention a wallet/balance
	// in a turn whose answer is a coding explanation or capability blurb, which
	// would then be mislabeled 'financial_event' (45 such active rows found in
	// production: string-reversal answers, "I'm an autonomous AI agent...", guard
	// rejections). Gate the label on the stored content itself carrying a
	// financial signal, so non-financial replies fall through to the
	// reasoning/creative path instead of being miscategorized.
	if turnType == TurnFinancial && contentIsFinancial(last.Content) {
		content := safeUTF8Truncate(last.Content, 300)
		if !mm.episodicContentExists(ctx, content) {
			mm.storeEpisodicMemoryMarked(ctx, "financial_event", content, 8, taintSource)
		}
	}

	// A reply is not stored as semantic knowledge (dreaming plan F1, issue #32): it is the
	// assistant's prose, not a fact. The facts the principal states reach memory through fact
	// extraction in idle curation, and curation retires the reply rows stored before.

	// Procedural: tool success/failure tracking.
	for _, m := range messages {
		if m.Role == "tool" {
			success := !isToolFailure(m.Content)
			mm.recordToolStat(ctx, m.Name, success)
		}
	}

	// Relationship: track interactions with entities mentioned in user messages.
	// Trust scores differentiated by turn type (Rust parity).
	trustScore := 0.65
	switch turnType {
	case TurnSocial:
		trustScore = 0.8
	case TurnFinancial:
		trustScore = 0.75
	}
	mm.ingestRelationshipsWithTrust(ctx, messages, trustScore)
}

// episodicContentExists checks if identical episodic content already exists.
// Matches Rust's dedup check before episodic insert.
func (mm *Manager) episodicContentExists(ctx context.Context, content string) bool {
	var count int
	row := mm.store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM episodic_memory WHERE content = ? AND memory_state = 'active'`,
		content,
	)
	if err := row.Scan(&count); err != nil {
		// Fail loud: a scan error here is treated as "not a duplicate", so the caller
		// inserts (a duplicate self-heals via consolidation dedup — losing the memory
		// by returning true would not). Surface it rather than swallowing silently.
		log.Warn().Err(err).Msg("episodic dedup check failed; treating as not-duplicate (may insert a duplicate)")
		return false
	}
	return count > 0
}

// safeUTF8Truncate truncates a string to maxBytes while respecting UTF-8
// character boundaries. Matches Rust's floor_char_boundary approach.
func safeUTF8Truncate(s string, maxBytes int) string {
	// Delegates: this used to be one of THREE private implementations of one rule, in three
	// packages, using three techniques. That drift is what left 24 other sites unfixed -- a
	// helper the next author cannot find is a helper they will write again. See KOP-142 (#378).
	return textutil.TruncateBytes(s, maxBytes)
}

// storeWorkingMemoryTagged writes to working_memory with explicit importance and tags. Tags are the
// marking primitive working memory shares with the scratchpad (KOP-311).
func (mm *Manager) storeWorkingMemoryTagged(ctx context.Context, sessionID, entryType, content string, importance int, tags []string) {
	_, err := mm.store.ExecContext(ctx,
		`INSERT INTO working_memory (id, session_id, entry_type, content, importance, tags)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		db.NewID(), sessionID, entryType, content, importance, marshalTags(tags),
	)
	if err != nil {
		log.Warn().Err(err).Msg("failed to store working memory")
	}
}

// storeEpisodicMemory writes to the episodic_memory table with default importance.
