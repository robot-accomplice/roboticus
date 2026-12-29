package db

import (
	"context"
	"database/sql"
	"fmt"
)

// Durability values of semantic_memory.durability (migration 210, docs/design/dreaming-durable-facts.md).
const (
	DurabilityDurable  = "durable"
	DurabilityDecaying = "decaying"
	// DurableSupersededReason is the state_reason of a durable fact that a newer durable fact
	// superseded. The trigger semantic_durable_retire_guard accepts no other retirement of an active
	// durable row, so this value and the trigger's literal must stay the same.
	DurableSupersededReason = "superseded by a newer durable fact"
)

// FactDurabilityRepository is the persistence of the fact_durability curation step.
type FactDurabilityRepository struct {
	store *Store
}

// NewFactDurabilityRepository returns the durability repository of store.
func NewFactDurabilityRepository(store *Store) *FactDurabilityRepository {
	return &FactDurabilityRepository{store: store}
}

// FactSource says who stated a fact, as far as the store records it.
type FactSource int

const (
	// FactSourceOther: at least one source of the fact was not the principal, or is not a message.
	FactSourceOther FactSource = iota
	// FactSourcePrincipal: every source message carries operator authority.
	FactSourcePrincipal
	// FactSourceUnrecorded: the sources are messages, some stored before message authority was
	// recorded. ScopeKeys holds the session scope keys of those messages.
	FactSourceUnrecorded
)

// PendingDurableFact is one active fact row that waits for its durability decision.
type PendingDurableFact struct {
	ID, Sentence, At string
	Attempts         int
	Source           FactSource
	// ScopeKeys are the scope keys of the sessions of the source messages with no recorded authority.
	ScopeKeys []string
}

// PendingDurability returns up to limit active rows of category with no durability decision and fewer
// than maxAttempts failed decisions, oldest first, with what the store records about their source.
func (r *FactDurabilityRepository) PendingDurability(ctx context.Context, category string, limit, maxAttempts int) ([]PendingDurableFact, error) {
	rows, err := r.store.QueryContext(ctx,
		`SELECT s.id, s.value, COALESCE(s.effective_date, s.created_at), COALESCE(l.attempts, 0)
		   FROM semantic_memory s
		   LEFT JOIN fact_durability_log l ON l.semantic_id = s.id
		  WHERE s.category = ? AND s.memory_state = 'active' AND s.durability IS NULL
		    AND (l.semantic_id IS NULL OR l.attempts < ?)
		  ORDER BY COALESCE(s.effective_date, s.created_at), s.id
		  LIMIT ?`, category, maxAttempts, limit)
	if err != nil {
		return nil, err
	}
	var out []PendingDurableFact
	for rows.Next() {
		var f PendingDurableFact
		if err := rows.Scan(&f.ID, &f.Sentence, &f.At, &f.Attempts); err != nil {
			_ = rows.Close()
			return nil, err
		}
		out = append(out, f)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := r.readSource(ctx, &out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// readSource reads who stated fact f: the authority recorded for each source message.
func (r *FactDurabilityRepository) readSource(ctx context.Context, f *PendingDurableFact) error {
	rows, err := r.store.QueryContext(ctx,
		`SELECT k.source_table, COALESCE(a.authority, ''), COALESCE(s.scope_key, '')
		   FROM knowledge_facts k
		   LEFT JOIN message_authority a ON a.message_id = k.source_id
		   LEFT JOIN session_messages m ON m.id = k.source_id
		   LEFT JOIN sessions s ON s.id = m.session_id
		  WHERE k.semantic_id = ?`, f.ID)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	f.Source = FactSourcePrincipal
	n := 0
	for rows.Next() {
		var table, authority, scope string
		if err := rows.Scan(&table, &authority, &scope); err != nil {
			return err
		}
		n++
		switch {
		case table != tableSessionMessages || (authority != MessageAuthorityOperator && authority != MessageAuthorityUnrecorded):
			f.Source, f.ScopeKeys = FactSourceOther, nil
			return rows.Err()
		case authority == MessageAuthorityUnrecorded:
			f.Source = FactSourceUnrecorded
			f.ScopeKeys = append(f.ScopeKeys, scope)
		}
	}
	if n == 0 {
		f.Source = FactSourceOther
	}
	return rows.Err()
}

// DurabilityRecord is one fact_durability_log row. Durability is "" when no decision was made.
type DurabilityRecord struct {
	SemanticID, Status, Durability, Reason string
	Attempts                               int
	Model, Request, Response, Error        string
	Millis                                 int64
}

// CommitDurability writes the decisions and records of recs in one transaction. A decision applies
// only to a row that is still active and undecided.
func (r *FactDurabilityRepository) CommitDurability(ctx context.Context, recs []DurabilityRecord) error {
	return r.store.InTx(ctx, func(tx *sql.Tx) error {
		for _, rec := range recs {
			if rec.Durability != "" {
				if _, err := tx.ExecContext(ctx,
					`UPDATE semantic_memory SET durability = ?
					  WHERE id = ? AND memory_state = 'active' AND durability IS NULL`, rec.Durability, rec.SemanticID); err != nil {
					return fmt.Errorf("set durability: %w", err)
				}
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO fact_durability_log (semantic_id, status, durability, attempts, reason, model, request, response, error, duration_ms, updated_at)
				 VALUES (?, ?, NULLIF(?, ''), ?, NULLIF(?, ''), ?, ?, ?, NULLIF(?, ''), ?, datetime('now'))
				 ON CONFLICT(semantic_id) DO UPDATE SET
				   status = excluded.status, durability = excluded.durability, attempts = excluded.attempts,
				   reason = excluded.reason, model = excluded.model, request = excluded.request,
				   response = excluded.response, error = excluded.error, duration_ms = excluded.duration_ms,
				   updated_at = excluded.updated_at`,
				rec.SemanticID, rec.Status, rec.Durability, rec.Attempts, rec.Reason, rec.Model, rec.Request,
				rec.Response, rec.Error, rec.Millis); err != nil {
				return fmt.Errorf("record durability: %w", err)
			}
		}
		return nil
	})
}

// DurableFact is an active durable fact that a newer durable fact may supersede.
type DurableFact struct {
	ID, Sentence, At string
}

// SupersessionCandidates returns up to limit active durable rows of category other than id, dated no
// later than at, that share a relation with fact id (knowledge_facts.relation, case and spaces
// ignored): first those that also share an entity, then the newest.
//
// WHY the relation. A false durable fact made supersession retire a true one: a hotel stay ("is
// staying at") was superseded by the home ("lives in") on the first measurement
// (docs/design/dreaming-durable-facts.md). The same relation is a precondition the store can check;
// the model then judges only facts about the same attribute. A change worded with another relation
// ("moved to" after "lives in") keeps both facts active, and recall ranks the newer one first.
func (r *FactDurabilityRepository) SupersessionCandidates(ctx context.Context, category, id, at string, limit int) ([]DurableFact, error) {
	rows, err := r.store.QueryContext(ctx,
		`SELECT s.id, s.value, COALESCE(s.effective_date, s.created_at) AS at,
		        EXISTS (SELECT 1 FROM knowledge_facts k1
		                  JOIN entity_mentions m1 ON m1.fact_id = k1.id
		                  JOIN entity_mentions m2 ON m2.entity_table = m1.entity_table AND m2.entity_key = m1.entity_key
		                  JOIN knowledge_facts k2 ON k2.id = m2.fact_id
		                 WHERE k1.semantic_id = s.id AND k2.semantic_id = ?) AS shared
		   FROM semantic_memory s
		  WHERE s.category = ? AND s.durability = '`+DurabilityDurable+`' AND s.memory_state = 'active'
		    AND s.id <> ? AND COALESCE(s.effective_date, s.created_at) <= ?
		    AND EXISTS (SELECT 1 FROM knowledge_facts ko JOIN knowledge_facts kn
		                  ON lower(trim(kn.relation)) = lower(trim(ko.relation))
		                 WHERE ko.semantic_id = s.id AND kn.semantic_id = ?)
		  ORDER BY shared DESC, at DESC, s.id
		  LIMIT ?`, id, category, id, at, id, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []DurableFact
	for rows.Next() {
		var f DurableFact
		var shared bool
		if err := rows.Scan(&f.ID, &f.Sentence, &f.At, &shared); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// SupersessionRecord is one fact_supersession_log row. Candidates and Superseded are JSON arrays of ids.
type SupersessionRecord struct {
	SemanticID, Status, Candidates, Superseded string
	Model, Request, Response, Error            string
	Millis                                     int64
}

// CommitSupersession marks each id in superseded as superseded by rec.SemanticID, and writes the
// record, in one transaction. It returns how many rows it retired.
func (r *FactDurabilityRepository) CommitSupersession(ctx context.Context, rec SupersessionRecord, superseded []string) (int, error) {
	n := 0
	err := r.store.InTx(ctx, func(tx *sql.Tx) error {
		n = 0
		for _, old := range superseded {
			res, err := tx.ExecContext(ctx,
				`UPDATE semantic_memory
				    SET memory_state = 'stale', state_reason = ?, superseded_by = ?, updated_at = datetime('now')
				  WHERE id = ? AND memory_state = 'active' AND durability = '`+DurabilityDurable+`'`,
				DurableSupersededReason, rec.SemanticID, old)
			if err != nil {
				return fmt.Errorf("supersede fact: %w", err)
			}
			k, _ := res.RowsAffected()
			n += int(k)
		}
		_, err := tx.ExecContext(ctx,
			`INSERT INTO fact_supersession_log (id, semantic_id, status, candidates, superseded, model, request, response, error, duration_ms)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?)`,
			NewID(), rec.SemanticID, rec.Status, rec.Candidates, rec.Superseded, rec.Model, rec.Request,
			rec.Response, rec.Error, rec.Millis)
		return err
	})
	return n, err
}

// MessageAuthorityOperator is the message_authority value of a message sent with operator authority.
// It is core.AuthorityOperator.String().
const MessageAuthorityOperator = "operator"

// MessageAuthorityUnrecorded marks a user message stored before message authority was recorded
// (migration 210). Its facts are decided by the scope of its session.
const MessageAuthorityUnrecorded = "unrecorded"

// RecordMessageAuthority records the resolved authority of a stored user message.
func (r *SessionRepository) RecordMessageAuthority(ctx context.Context, messageID, authority string) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT OR REPLACE INTO message_authority (message_id, authority) VALUES (?, ?)`, messageID, authority)
	return err
}

// durabilityCascade undoes and deletes what the durability step wrote for the facts that go with
// session ?1 (sessionOnlyFactSQL). A supersession whose newer fact goes is undone, so the older fact
// is active again. It runs before the fact sentences are deleted.
var durabilityCascade = []struct{ label, sql string }{
	{"durable supersessions", `UPDATE semantic_memory SET memory_state = 'active', state_reason = NULL, superseded_by = NULL
	   WHERE state_reason = '` + DurableSupersededReason + `' AND superseded_by IN (` + sessionOnlyFactSQL + `)`},
	{"fact_supersession_log", `DELETE FROM fact_supersession_log WHERE semantic_id IN (` + sessionOnlyFactSQL + `)`},
	{"fact_durability_log", `DELETE FROM fact_durability_log WHERE semantic_id IN (` + sessionOnlyFactSQL + `)`},
	{"message_authority", `DELETE FROM message_authority
	   WHERE message_id IN (SELECT id FROM session_messages WHERE session_id = ?1)`},
}

// SemanticNotDurable is the SQL condition, on a semantic_memory row, of a row that a retirement path
// may touch: decay, prune, dedup and the embedding-based contradiction phase add it to their WHERE.
const SemanticNotDurable = `durability IS NOT '` + DurabilityDurable + `'`
