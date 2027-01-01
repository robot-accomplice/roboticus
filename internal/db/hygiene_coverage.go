// hygiene_coverage.go — Mechanic DB-hygiene coverage passes (v1.3.0).
//
// These passes extend RunHygiene to cover four production drift/residue classes
// found 2026-06-18:
//   - GAP 5: schema-registry reconcile (the trust anchor) — the hippocampus
//     registry drifted because BootstrapHippocampus was never run on the
//     maintenance heartbeat (~21 real tables unregistered, row_counts stale).
//   - GAP 2: prior-Postgres "pg:" identity residue (26 dead keys describing
//     tables/data/personas that do not exist here — an active hallucination
//     source).
//   - GAP 3: 'financial_event' episodic rows whose content is non-financial
//     (45 misclassified coding answers / capability blurbs / guard rejections).
//   - GAP 4: garbage knowledge_facts — sentence-fragment triples chopped out of
//     coding-exercise prose, not real graph facts.
//
// Every destructive op is quarantine-first (reversible), signature-matched (never
// names/identities), idempotent, and uses short set-based writes.

package db

import (
	"context"

	"roboticus/internal/core"
)

const (
	foreignIdentityResidueReason    = "prior-Postgres identity residue (pg: key prefix; describes tables/data absent here)"
	foreignIdentityResidueDiagnosis = "foreign_identity_residue"

	misclassifiedFinancialReason      = "classification=financial_event but content carries no financial marker"
	misclassifiedFinancialDiagnosis   = "misclassified_financial_event"
	misclassifiedFinancialReclass     = "misclassified_financial"
	misclassifiedFinancialStateReason = "re-tagged off financial_event; content carries no financial marker"

	garbageKnowledgeFactReason    = "fragment-shaped knowledge_fact (non-entity subject, generic relation, default confidence)"
	garbageKnowledgeFactDiagnosis = "garbage_knowledge_fact"
)

// reconcileSchemaRegistry (GAP 5) runs the authoritative hippocampus bootstrap on
// the Store's own connection so the schema registry reflects reality on every
// maintenance heartbeat. It reuses BootstrapHippocampus verbatim (auto-discovery,
// agent-owned preservation, row_count refresh, stale-entry pruning) and derives
// typed counts by diffing the registry snapshot before and after. It must run
// before any pass that reasons about which tables exist (the trust anchor).
func (s *Store) reconcileSchemaRegistry(ctx context.Context) (registered, rowCountsFixed, staleEntries int64, err error) {
	before, err := s.snapshotHippocampusRowCounts(ctx)
	if err != nil {
		return 0, 0, 0, err
	}

	if err := NewHippocampusRegistry(s).BootstrapHippocampus(ctx); err != nil {
		return 0, 0, 0, err
	}

	after, err := s.snapshotHippocampusRowCounts(ctx)
	if err != nil {
		return 0, 0, 0, err
	}

	for table, newCount := range after {
		oldCount, existed := before[table]
		switch {
		case !existed:
			registered++
		case oldCount != newCount:
			rowCountsFixed++
		}
	}
	for table := range before {
		if _, stillThere := after[table]; !stillThere {
			staleEntries++
		}
	}
	return registered, rowCountsFixed, staleEntries, nil
}

// snapshotHippocampusRowCounts reads the current (table_name -> row_count) map
// from the hippocampus registry. A short single-statement read.
func (s *Store) snapshotHippocampusRowCounts(ctx context.Context) (map[string]int64, error) {
	rows, err := s.QueryContext(ctx, `SELECT table_name, row_count FROM hippocampus`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]int64)
	for rows.Next() {
		var name string
		var count int64
		if err := rows.Scan(&name, &count); err != nil {
			return nil, err
		}
		out[name] = count
	}
	return out, rows.Err()
}

// purgeForeignIdentityResidue (GAP 2) quarantines then deletes identity rows whose
// key carries the dead "pg:" prefix migrated from a prior Postgres "mentat"
// system. No live code path reads pg: keys (verified: the only identity readers
// are device_id, device_public_key, active_theme, wallet_address). Matches the
// key-prefix SIGNATURE only — never names or values (2026-06-18 lesson: a prior
// cleanup over-matched a persona NAME and corrupted an operator persona).
func (s *Store) purgeForeignIdentityResidue(ctx context.Context, retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		retentionDays = core.DefaultMechanicQuarantineRetentionDays
	}
	keys, err := s.collectRowIDs(ctx, `SELECT key FROM identity WHERE key LIKE 'pg:%'`)
	if err != nil {
		return 0, err
	}
	if len(keys) == 0 {
		return 0, nil
	}
	if _, err := s.QuarantineRows(ctx, MechanicQuarantineOptions{
		SourceTable:   "identity",
		SourceIDs:     keys,
		Reason:        foreignIdentityResidueReason,
		Diagnosis:     foreignIdentityResidueDiagnosis,
		RetentionDays: retentionDays,
	}); err != nil {
		return 0, err
	}
	res, err := s.ExecContext(ctx, `DELETE FROM identity WHERE key LIKE 'pg:%'`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// repairMisclassifiedFinancialEvents (GAP 3) quarantines then re-tags active
// episodic_memory rows classified 'financial_event' whose content carries NO
// financial marker. Conservative: it acts only when the content has no financial
// signal at all, so genuinely-financial rows survive untouched. The marker list
// is core.FinancialContentMarkers — the same source of truth the memory
// classifier now gates the label on (GAP 3B), so cleanup and formation stay in
// lockstep. Re-tag (not delete): the row is real conversation, only its label was
// wrong.
func (s *Store) repairMisclassifiedFinancialEvents(ctx context.Context, retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		retentionDays = core.DefaultMechanicQuarantineRetentionDays
	}
	noMarker, markerArgs := notLikeAllClause("content", core.FinancialContentMarkers)

	ids, err := s.collectRowIDs(ctx,
		`SELECT id FROM episodic_memory
		  WHERE memory_state = 'active'
		    AND classification = 'financial_event'
		    AND `+noMarker, markerArgs...)
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if _, err := s.QuarantineRows(ctx, MechanicQuarantineOptions{
		SourceTable:   tableEpisodicMemory,
		SourceIDs:     ids,
		Reason:        misclassifiedFinancialReason,
		Diagnosis:     misclassifiedFinancialDiagnosis,
		RetentionDays: retentionDays,
	}); err != nil {
		return 0, err
	}
	res, err := s.ExecContext(ctx,
		`UPDATE episodic_memory
		    SET classification = ?, state_reason = ?
		  WHERE memory_state = 'active'
		    AND classification = 'financial_event'
		    AND `+noMarker,
		append([]any{misclassifiedFinancialReclass, misclassifiedFinancialStateReason}, markerArgs...)...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// repairGarbageKnowledgeFacts (GAP 4) quarantines then deletes fragment-shaped
// knowledge_facts: triples whose subject is not entity-shaped (the debris
// signature — a pronoun/contraction/clause opener like "I'll" or "To design ...")
// AND whose confidence is the extractor's default (0.75). Both conditions
// together avoid touching a real fact that merely happens to start oddly. Mirrors
// the write-side fix (GAP 4B) that now rejects non-entity subjects at extraction.
func (s *Store) repairGarbageKnowledgeFacts(ctx context.Context, retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		retentionDays = core.DefaultMechanicQuarantineRetentionDays
	}
	ids, err := s.collectGarbageKnowledgeFactIDs(ctx)
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if _, err := s.QuarantineRows(ctx, MechanicQuarantineOptions{
		SourceTable:   tableKnowledgeFacts,
		SourceIDs:     ids,
		Reason:        garbageKnowledgeFactReason,
		Diagnosis:     garbageKnowledgeFactDiagnosis,
		RetentionDays: retentionDays,
	}); err != nil {
		return 0, err
	}
	res, err := s.ExecContext(ctx,
		`DELETE FROM knowledge_facts WHERE id IN (`+placeholders(len(ids))+`)`, toAnySlice(ids)...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// collectGarbageKnowledgeFactIDs selects knowledge_facts at the extractor's
// default confidence (0.75) whose subject is NOT entity-shaped — either it starts
// with an ASCII-lowercase letter (prose chopped mid-sentence, e.g. "two data
// structures") or it opens with a fragment word (pronoun/contraction/clause word,
// e.g. "I'll", "To design ..."). Both conditions together (default confidence AND
// non-entity subject) avoid touching a real fact that merely reads oddly. Mirrors
// subjectIsEntityShaped on the write side; doing it in SQL keeps the pass
// set-based and short-write.
func (s *Store) collectGarbageKnowledgeFactIDs(ctx context.Context) ([]string, error) {
	prefixClause, args := subjectPrefixClause(fragmentSubjectPrefixes)
	// GLOB is case-sensitive: '[a-z]*' matches only an ASCII-lowercase first char.
	clause := `(subject GLOB '[a-z]*' OR ` + prefixClause + `)`
	return s.collectRowIDs(ctx,
		`SELECT id FROM knowledge_facts
		  WHERE confidence = 0.75
		    AND `+clause, args...)
}

// fragmentSubjectPrefixes are the fragment-opener words (lowercase) that mark a
// knowledge_fact subject as response prose rather than a graph entity. Kept
// aligned with the write-side fragmentSubjectStarters set in the memory package;
// the SQL side matches on a leading-word prefix.
var fragmentSubjectPrefixes = []string{
	"i ", "i'll", "i'd", "i'm", "i've",
	"we ", "we'll", "we'd", "we're", "we've",
	"you ", "you'll", "you'd", "you're", "you've",
	"they ", "it ", "he ", "she ",
	"to ", "and ", "but ", "so ", "then ", "if ", "because ",
	"let's", "here's", "there's", "that's",
}

// subjectPrefixClause builds an OR-joined "(lower(subject) LIKE 'prefix%' OR ...)"
// predicate plus its arguments. Prefix (anchored) match, not substring.
func subjectPrefixClause(prefixes []string) (string, []any) {
	parts := make([]string, 0, len(prefixes))
	args := make([]any, 0, len(prefixes))
	for _, p := range prefixes {
		parts = append(parts, "lower(subject) LIKE ?")
		args = append(args, p+"%")
	}
	clause := "("
	for i, part := range parts {
		if i > 0 {
			clause += " OR "
		}
		clause += part
	}
	return clause + ")", args
}

// notLikeAllClause builds an AND-joined "(lower(col) NOT LIKE ? AND ...)"
// predicate over every marker (substring), returning the SQL fragment and the
// %marker% arguments. A row matches only when it contains NONE of the markers.
func notLikeAllClause(column string, markers []string) (string, []any) {
	parts := make([]string, 0, len(markers))
	args := make([]any, 0, len(markers))
	for _, m := range markers {
		parts = append(parts, "lower("+column+") NOT LIKE ?")
		args = append(args, "%"+m+"%")
	}
	clause := "("
	for i, part := range parts {
		if i > 0 {
			clause += " AND "
		}
		clause += part
	}
	return clause + ")", args
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	out := "?"
	for i := 1; i < n; i++ {
		out += ",?"
	}
	return out
}

func toAnySlice(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}
