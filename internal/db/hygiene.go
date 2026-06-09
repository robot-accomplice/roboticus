package db

import (
	"context"
	"time"

	"roboticus/internal/core"
)

// Hygiene constants — moved from cmd/admin so the maintenance hygiene can run on
// the daemon's own connection (routed) as well as locally.
const (
	falseCapabilityDenialReason    = "false capability denial"
	falseCapabilityDenialDiagnosis = "capability_denial"
	falseCapabilityStateReason     = "false capability denial; non-reinforcing"
)

// HygieneReport summarizes a RunHygiene pass.
type HygieneReport struct {
	OrphanReactTraces int64 `json:"orphan_react_traces"`
	StaledMemories    int64 `json:"staled_memories"`
	QuarantinedRows   int64 `json:"quarantined_rows"`
	DeletedFacts      int64 `json:"deleted_facts"`
	InactiveIndexRows int64 `json:"inactive_index_rows"`
	InactiveFTSRows   int64 `json:"inactive_fts_rows"`
	PurgedQuarantine  int64 `json:"purged_quarantine"`
}

// RunHygiene runs the operator-grade memory/state hygiene repairs as a single
// pipeline: orphan react-trace cleanup, false capability-denial quarantine,
// inactive derived-row pruning, and quarantine retention. It lives in the db
// layer so `mechanic --repair` can route it through the running daemon (its own
// connection) instead of opening the live database from a second process.
func (s *Store) RunHygiene(ctx context.Context, retentionDays int, now time.Time) (HygieneReport, error) {
	var r HygieneReport
	var err error

	if r.OrphanReactTraces, err = s.repairOrphanReactTraces(ctx); err != nil {
		return r, err
	}
	if r.StaledMemories, r.QuarantinedRows, r.DeletedFacts, err = s.repairFalseCapabilityDenialMemories(ctx, retentionDays); err != nil {
		return r, err
	}
	if r.InactiveIndexRows, r.InactiveFTSRows, err = s.repairInactiveMemoryDerivedRows(ctx); err != nil {
		return r, err
	}
	if r.PurgedQuarantine, err = s.PurgeExpiredMechanicQuarantine(ctx, now); err != nil {
		return r, err
	}
	return r, nil
}

func (s *Store) repairOrphanReactTraces(ctx context.Context) (int64, error) {
	result, err := s.ExecContext(ctx,
		`DELETE FROM react_traces
		  WHERE pipeline_trace_id NOT IN (SELECT id FROM pipeline_traces)`)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// repairFalseCapabilityDenialMemories uses the default retention; callers that
// need a specific retention call repairFalseCapabilityDenialMemoriesWithRetention.
func (s *Store) repairFalseCapabilityDenialMemories(ctx context.Context, retentionDays int) (staledRows int64, quarantinedRows int64, deletedFacts int64, err error) {
	if retentionDays <= 0 {
		retentionDays = core.DefaultMechanicQuarantineRetentionDays
	}
	return s.repairFalseCapabilityDenialMemoriesWithRetention(ctx, retentionDays)
}

func (s *Store) repairFalseCapabilityDenialMemoriesWithRetention(ctx context.Context, retentionDays int) (staledRows int64, quarantinedRows int64, deletedFacts int64, err error) {
	pattern := `%capability%`
	toolPattern := `%tool%`
	browsePattern := `%browse%`
	playwrightPattern := `%playwright%`

	episodicIDs, err := s.collectFalseCapabilityDenialIDs(ctx,
		`SELECT id FROM episodic_memory
		  WHERE memory_state = 'active'
		    AND (lower(content) LIKE ? OR lower(content) LIKE ? OR lower(content) LIKE ? OR lower(content) LIKE ?)
		    AND (lower(content) LIKE '%don''t have%' OR lower(content) LIKE '%do not have%' OR lower(content) LIKE '%cannot%' OR lower(content) LIKE '%can''t%' OR lower(content) LIKE '%not available%')`,
		pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return 0, 0, 0, err
	}
	semanticIDs, err := s.collectFalseCapabilityDenialIDs(ctx,
		`SELECT id FROM semantic_memory
		  WHERE memory_state = 'active'
		    AND (lower(value) LIKE ? OR lower(key) LIKE ? OR lower(value) LIKE ? OR lower(value) LIKE ? OR lower(value) LIKE ?)
		    AND (lower(value) LIKE '%don''t have%' OR lower(value) LIKE '%do not have%' OR lower(value) LIKE '%cannot%' OR lower(value) LIKE '%can''t%' OR lower(value) LIKE '%not available%')`,
		pattern, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return 0, 0, 0, err
	}
	factIDs, err := s.collectFalseCapabilityDenialIDs(ctx,
		`SELECT id FROM knowledge_facts
		  WHERE (lower(subject) LIKE ? OR lower(object) LIKE ?)
		    AND (lower(object) LIKE ? OR lower(object) LIKE ? OR lower(object) LIKE ?)
		    AND (lower(subject) LIKE '%don''t have%' OR lower(subject) LIKE '%do not have%' OR lower(subject) LIKE '%cannot%' OR lower(subject) LIKE '%can''t%' OR lower(subject) LIKE '%not available%')`,
		pattern, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return 0, 0, 0, err
	}

	quarantinedRows, err = s.quarantineFalseCapabilityRows(ctx, retentionDays, episodicIDs, semanticIDs, factIDs)
	if err != nil {
		return 0, 0, 0, err
	}

	res, err := s.ExecContext(ctx,
		`UPDATE episodic_memory
		    SET memory_state = 'stale',
		        state_reason = ?
		  WHERE memory_state = 'active'
		    AND (lower(content) LIKE ? OR lower(content) LIKE ? OR lower(content) LIKE ? OR lower(content) LIKE ?)
		    AND (lower(content) LIKE '%don''t have%' OR lower(content) LIKE '%do not have%' OR lower(content) LIKE '%cannot%' OR lower(content) LIKE '%can''t%' OR lower(content) LIKE '%not available%')`,
		falseCapabilityStateReason, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return 0, quarantinedRows, 0, err
	}
	if n, countErr := res.RowsAffected(); countErr == nil {
		staledRows += n
	}

	res, err = s.ExecContext(ctx,
		`UPDATE semantic_memory
		    SET memory_state = 'stale',
		        state_reason = ?
		  WHERE memory_state = 'active'
		    AND (lower(value) LIKE ? OR lower(key) LIKE ? OR lower(value) LIKE ? OR lower(value) LIKE ? OR lower(value) LIKE ?)
		    AND (lower(value) LIKE '%don''t have%' OR lower(value) LIKE '%do not have%' OR lower(value) LIKE '%cannot%' OR lower(value) LIKE '%can''t%' OR lower(value) LIKE '%not available%')`,
		falseCapabilityStateReason, pattern, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return staledRows, quarantinedRows, 0, err
	}
	if n, countErr := res.RowsAffected(); countErr == nil {
		staledRows += n
	}

	res, err = s.ExecContext(ctx,
		`DELETE FROM knowledge_facts
		  WHERE (lower(subject) LIKE ? OR lower(object) LIKE ?)
		    AND (lower(object) LIKE ? OR lower(object) LIKE ? OR lower(object) LIKE ?)
		    AND (lower(subject) LIKE '%don''t have%' OR lower(subject) LIKE '%do not have%' OR lower(subject) LIKE '%cannot%' OR lower(subject) LIKE '%can''t%' OR lower(subject) LIKE '%not available%')`,
		pattern, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return staledRows, quarantinedRows, 0, err
	}
	if n, countErr := res.RowsAffected(); countErr == nil {
		deletedFacts = n
	}
	return staledRows, quarantinedRows, deletedFacts, nil
}

func (s *Store) collectFalseCapabilityDenialIDs(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := s.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) quarantineFalseCapabilityRows(ctx context.Context, retentionDays int, episodicIDs, semanticIDs, factIDs []string) (int64, error) {
	total := int64(0)
	for _, spec := range []struct {
		table string
		ids   []string
	}{
		{table: "episodic_memory", ids: episodicIDs},
		{table: "semantic_memory", ids: semanticIDs},
		{table: "knowledge_facts", ids: factIDs},
	} {
		records, err := s.QuarantineRows(ctx, MechanicQuarantineOptions{
			SourceTable:   spec.table,
			SourceIDs:     spec.ids,
			Reason:        falseCapabilityDenialReason,
			Diagnosis:     falseCapabilityDenialDiagnosis,
			RetentionDays: retentionDays,
		})
		if err != nil {
			return total, err
		}
		total += int64(len(records))
	}
	return total, nil
}

func (s *Store) repairInactiveMemoryDerivedRows(ctx context.Context) (indexRows int64, ftsRows int64, err error) {
	indexResult, err := s.ExecContext(ctx,
		`DELETE FROM memory_index
		  WHERE (
		      source_table IN ('semantic_memory', 'semantic')
		      AND NOT EXISTS (
		        SELECT 1 FROM semantic_memory sm
		         WHERE sm.id = memory_index.source_id
		           AND sm.memory_state = 'active'
		      )
		    )
		    OR (
		      source_table IN ('episodic_memory', 'episodic')
		      AND NOT EXISTS (
		        SELECT 1 FROM episodic_memory em
		         WHERE em.id = memory_index.source_id
		           AND em.memory_state IN ('active', 'promoted')
		      )
		    )`)
	if err != nil {
		return 0, 0, err
	}
	if n, countErr := indexResult.RowsAffected(); countErr == nil {
		indexRows = n
	}

	ftsResult, err := s.ExecContext(ctx,
		`DELETE FROM memory_fts
		  WHERE (
		      source_table IN ('semantic_memory', 'semantic')
		      AND NOT EXISTS (
		        SELECT 1 FROM semantic_memory sm
		         WHERE sm.id = memory_fts.source_id
		           AND sm.memory_state = 'active'
		      )
		    )
		    OR (
		      source_table IN ('episodic_memory', 'episodic')
		      AND NOT EXISTS (
		        SELECT 1 FROM episodic_memory em
		         WHERE em.id = memory_fts.source_id
		           AND em.memory_state IN ('active', 'promoted')
		      )
		    )`)
	if err != nil {
		return indexRows, 0, err
	}
	if n, countErr := ftsResult.RowsAffected(); countErr == nil {
		ftsRows = n
	}
	return indexRows, ftsRows, nil
}
