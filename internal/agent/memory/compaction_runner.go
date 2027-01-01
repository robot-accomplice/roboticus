package memory

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/rs/zerolog/log"

	"roboticus/internal/compaction"
	"roboticus/internal/db"
	"roboticus/internal/errbus"
	"roboticus/internal/llm"
)

// Compaction runner — the RUNTIME digest route.
//
// This is the off-critical-path producer that runs the pure compaction.Engine
// over the OLDER turns of a session and stores a per-session digest for later
// (soak-gated) live consumption. It is launched from the same post-turn
// background path as IngestTurn (pipeline bgWorker.Submit), so it never touches
// the turn's request/response path.
//
// DUAL-ROUTE: persistence to durable memory already happens via the existing
// consolidation/distillation pipeline (the PERSISTENCE route). This runner owns
// the RUNTIME digest route only and deliberately does NOT duplicate durable
// persistence. The system-level dual route is therefore:
//
//	compaction (runtime digest)  +  consolidation (durable persistence)
//
// Unifying the two extractions into a single pass is a future optimization
// (deferred now: the two routes have different lifetimes — runtime digests are
// per-session and short-lived; consolidation feeds the long-term stores — and
// collapsing them prematurely would couple the soak-gated cutover to the proven
// consolidation path, raising risk without a measured win). Not done here.

const (
	// compactionKeepRecentTurns is how many of the most recent messages are kept
	// out of the compaction window (the live turn keeps those verbatim; only the
	// OLDER tail is compacted into the digest). Shared with the consumption seam
	// via compaction.KeepRecentMessages so producer and consumer never drift.
	compactionKeepRecentTurns = compaction.KeepRecentMessages
	// compactionMinWindow is the smallest older-window worth compacting. Below
	// this the digest would not earn its storage write.
	compactionMinWindow = 2
	// compactionBudgetTokens is the advisory chaff-compression budget. The
	// load-bearing guarantee is never traded for it (see compaction.Engine).
	compactionBudgetTokens = 1024
)

// chaffSummarizer choice: nil (structured-only). The fact-preservation guarantee
// is model-INDEPENDENT — the deterministic spine + proof + self-repair hold
// whether or not a cheap model rewrites chaff. nil keeps the runner deterministic
// and free of a provider round-trip on the background path. Wiring a cheap-model
// ChaffSummarizer is an optional future enhancement, not required for the
// guarantee.
var compactionEngine = compaction.NewEngine(nil)

// RunCompactionDigest runs the compaction engine over the older turns of a
// session and stores the resulting digest. It is bounded (only the older tail of
// the window), idempotent (re-running over the same window stores an equivalent
// digest; the proof guarantee is invariant), and performs a single short DB
// write. It is safe to call from a background worker and never affects the turn.
func (mm *Manager) RunCompactionDigest(ctx context.Context, sessionID string) {
	if mm.store == nil || sessionID == "" {
		return
	}

	// Build the window from the SAME persisted projection the consumer reloads
	// (db.LoadRecentContextMessages), NOT the live session. The live session carries
	// tool results + intermediate ReAct/empty-content assistant turns that are never
	// persisted, so a live window would index a different message at the coverage
	// boundary than the consumer sees -> the boundary fingerprint would never match and
	// the digest would be discarded unused (Finding 1). Sharing one authoritative base
	// is the fix, and it means the producer never touches the live session (no race).
	rows, err := mm.store.LoadRecentContextMessages(ctx, sessionID)
	if err != nil {
		if mm.errBus != nil {
			mm.errBus.ReportIfErr(err, "memory", "compaction_digest_load", errbus.SevWarning)
		}
		return
	}
	messages := make([]llm.Message, 0, len(rows))
	for _, r := range rows {
		messages = append(messages, llm.Message{Role: r.Role, Content: r.Content})
	}

	keepRecent := mm.compactionKeepRecent
	if keepRecent <= 0 {
		keepRecent = compactionKeepRecentTurns
	}
	window := compactionOlderWindowWithKeep(messages, keepRecent)
	if len(window) < compactionMinWindow {
		return
	}

	engine := compactionEngine
	modelName := "none"
	if mm.compactionSummaryEnabled && mm.compactionCompleter != nil {
		engine = compaction.NewEngine(&llmChaffSummarizer{
			completer: mm.compactionCompleter,
			model:     mm.compactionModel,
		})
		modelName = mm.compactionModel
		if modelName == "" {
			modelName = "primary"
		}
	}

	budgetTokens := mm.compactionBudgetTokens
	if budgetTokens <= 0 {
		budgetTokens = compactionBudgetTokens
	}
	opts := compaction.CompactOptions{
		Structured:                 mm.buildCompactionStructuredContext(ctx, sessionID),
		ModelName:                  modelName,
		MaxPreviousDigestRunes:     mm.compactionMaxPrevDigestRunes,
		UserVerbatimMaxRunes:       mm.compactionUserVerbatimMax,
		DeduplicateAssistantEchoes: mm.compactionDedupAssistant,
	}
	digest, err := engine.Compact(ctx, window, budgetTokens, opts)
	if err != nil {
		if mm.errBus != nil {
			mm.errBus.ReportIfErr(err, "memory", "compaction_digest", errbus.SevWarning)
		}
		return
	}

	msgsJSON, err := json.Marshal(digest.Messages)
	if err != nil {
		if mm.errBus != nil {
			mm.errBus.ReportIfErr(err, "memory", "compaction_digest_marshal", errbus.SevWarning)
		}
		return
	}

	// Rule 14: record the fact-preservation proof outcome alongside the digest so
	// a failed live consumption can be root-caused from stored state.
	proofSummary := fmt.Sprintf("model=%s load_bearing=%d preserved=%d missing=%d repairs=%d all_preserved=%t",
		digest.Model,
		len(digest.Proof.LoadBearing),
		len(digest.Proof.Preserved),
		len(digest.Proof.Missing),
		len(digest.Proof.Repairs),
		digest.Proof.AllPreserved,
	)

	rec := db.SessionDigestRecord{
		SessionID:          sessionID,
		DigestMessagesJSON: string(msgsJSON),
		ProofSummary:       proofSummary,
		AllPreserved:       digest.Proof.AllPreserved,
		SourceTokens:       digest.SourceTokens,
		DigestTokens:       digest.DigestTokens,
		SourceMessages:     len(window),
		// Anchor the coverage boundary to the identity of the last covered message so
		// the consumer can detect a slid window and fall back instead of dropping live
		// messages at a stale count.
		BoundaryFingerprint: compaction.MessageFingerprint(window[len(window)-1]),
	}
	if err := db.NewSessionDigestRepository(mm.store).Save(ctx, rec); err != nil {
		if mm.errBus != nil {
			mm.errBus.ReportIfErr(err, "memory", "compaction_digest_save", errbus.SevWarning)
		}
		return
	}

	log.Info().
		Str("event", "compaction_digest").
		Str("session", sessionID).
		Str("model", digest.Model).
		Int("source_tokens", digest.SourceTokens).
		Int("digest_tokens", digest.DigestTokens).
		Int("repairs", len(digest.Proof.Repairs)).
		Bool("all_preserved", digest.Proof.AllPreserved).
		Msg("stored runtime compaction digest")
}

// compactionOlderWindow returns the older tail of a message window — everything
// except the most recent compactionKeepRecentTurns messages — which is the
// portion eligible for compaction into a digest. The recent tail is kept verbatim
// by the live turn and never compacted here.
func compactionOlderWindow(messages []llm.Message) []llm.Message {
	return compactionOlderWindowWithKeep(messages, compactionKeepRecentTurns)
}

func compactionOlderWindowWithKeep(messages []llm.Message, keepRecent int) []llm.Message {
	if keepRecent <= 0 {
		keepRecent = compactionKeepRecentTurns
	}
	if len(messages) <= keepRecent {
		return nil
	}
	return messages[:len(messages)-keepRecent]
}
