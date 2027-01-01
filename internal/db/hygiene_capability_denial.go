package db

import (
	"context"

	"roboticus/internal/core"
)

// Capability-denial hygiene constants — moved from cmd/admin so the maintenance
// hygiene can run on the daemon's own connection (routed) as well as locally.
const (
	falseCapabilityDenialReason    = "false capability denial"
	falseCapabilityDenialDiagnosis = "capability_denial"
	falseCapabilityStateReason     = "false capability denial; non-reinforcing"
)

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

	episodicIDs, err := s.collectRowIDs(ctx,
		`SELECT id FROM episodic_memory
		  WHERE memory_state = 'active'
		    AND (lower(content) LIKE ? OR lower(content) LIKE ? OR lower(content) LIKE ? OR lower(content) LIKE ?)
		    AND (lower(content) LIKE '%don''t have%' OR lower(content) LIKE '%do not have%' OR lower(content) LIKE '%cannot%' OR lower(content) LIKE '%can''t%' OR lower(content) LIKE '%not available%')`,
		pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return 0, 0, 0, err
	}
	semanticIDs, err := s.collectRowIDs(ctx,
		`SELECT id FROM semantic_memory
		  WHERE memory_state = 'active'
		    AND (lower(value) LIKE ? OR lower(key) LIKE ? OR lower(value) LIKE ? OR lower(value) LIKE ? OR lower(value) LIKE ?)
		    AND (lower(value) LIKE '%don''t have%' OR lower(value) LIKE '%do not have%' OR lower(value) LIKE '%cannot%' OR lower(value) LIKE '%can''t%' OR lower(value) LIKE '%not available%')`,
		pattern, pattern, toolPattern, browsePattern, playwrightPattern)
	if err != nil {
		return 0, 0, 0, err
	}
	factIDs, err := s.collectRowIDs(ctx,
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

func (s *Store) quarantineFalseCapabilityRows(ctx context.Context, retentionDays int, episodicIDs, semanticIDs, factIDs []string) (int64, error) {
	total := int64(0)
	for _, spec := range []struct {
		table string
		ids   []string
	}{
		{table: tableEpisodicMemory, ids: episodicIDs},
		{table: tableSemanticMemory, ids: semanticIDs},
		{table: tableKnowledgeFacts, ids: factIDs},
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
