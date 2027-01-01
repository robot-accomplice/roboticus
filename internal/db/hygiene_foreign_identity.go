// hygiene_foreign_identity.go — Mechanic DB-hygiene pass that decontaminates
// HISTORICAL wrong / foreign-identity episodic_memory rows.
//
// The session ingest gate (internal/pipeline) refuses NEW turns whose content
// recites foreign-AI identity boilerplate ("I am Claude", "as an AI developed by
// OpenAI"). Turns stored BEFORE that gate shipped still sit in episodic_memory as
// 'active', and memory retrieval re-surfaces them — recalled poison compounds: a
// stored foreign-identity reply, fed back as context, teaches the agent to keep
// confabulating a foreign identity. This pass neutralizes those pre-existing rows
// the SAME conservative way repairFalseCapabilityDenialMemories neutralizes
// capability-denial episodic rows: quarantine-first (reversible), then
// memory_state='stale' (NOT hard-delete — the row is real conversation, only
// poisonous to recall). Signature-matched on content phrases only (never names
// or identities), idempotent, short set-based writes.

package db

import (
	"context"

	"roboticus/internal/core"
)

const (
	foreignIdentityMemoryReason      = "wrong/foreign-identity boilerplate in stored episodic content"
	foreignIdentityMemoryDiagnosis   = "foreign_identity_memory"
	foreignIdentityMemoryStateReason = "wrong/foreign-identity boilerplate; non-reinforcing"
)

// repairForeignIdentityMemories quarantines then stales active/promoted
// episodic_memory rows whose stored content matches core.ForeignIdentityMarkers —
// the same marker list the pipeline ingest gate uses to refuse NEW wrong-identity
// turns, so cleanup and formation stay in lockstep. It mirrors the episodic arm of
// repairFalseCapabilityDenialMemories: quarantine-first (reversible) then stale
// (never delete). Returns the staled and quarantined row counts.
func (s *Store) repairForeignIdentityMemories(ctx context.Context, retentionDays int) (staledRows int64, quarantinedRows int64, err error) {
	if retentionDays <= 0 {
		retentionDays = core.DefaultMechanicQuarantineRetentionDays
	}

	clause, args := likeAnyClause([]string{"content"}, core.ForeignIdentityMarkers)

	ids, err := s.collectRowIDs(ctx,
		`SELECT id FROM episodic_memory
		  WHERE memory_state IN ('active', 'promoted') AND `+clause, args...)
	if err != nil {
		return 0, 0, err
	}

	records, err := s.QuarantineRows(ctx, MechanicQuarantineOptions{
		SourceTable:   tableEpisodicMemory,
		SourceIDs:     ids,
		Reason:        foreignIdentityMemoryReason,
		Diagnosis:     foreignIdentityMemoryDiagnosis,
		RetentionDays: retentionDays,
	})
	if err != nil {
		return 0, 0, err
	}
	quarantinedRows = int64(len(records))

	res, err := s.ExecContext(ctx,
		`UPDATE episodic_memory SET memory_state = 'stale', state_reason = ?
		  WHERE memory_state IN ('active', 'promoted') AND `+clause,
		append([]any{foreignIdentityMemoryStateReason}, args...)...)
	if err != nil {
		return 0, quarantinedRows, err
	}
	if n, cErr := res.RowsAffected(); cErr == nil {
		staledRows = n
	}

	return staledRows, quarantinedRows, nil
}
