package db

import (
	"context"
	"strings"
	"time"

	"roboticus/internal/core"
)

// Hygiene constants — moved from cmd/admin so the maintenance hygiene can run on
// the daemon's own connection (routed) as well as locally.
const (
	falseCapabilityDenialReason    = "false capability denial"
	falseCapabilityDenialDiagnosis = "capability_denial"
	falseCapabilityStateReason     = "false capability denial; non-reinforcing"

	volatileToolEventReason      = "volatile tool-event (non-durable operational state)"
	volatileToolEventDiagnosis   = "volatile_tool_event"
	volatileToolEventStateReason = "volatile tool-event; not durable knowledge"
)

// volatileToolEventMarkers mirror internal/agent/memory.shouldSkipVolatileToolEventMemory:
// tool outputs recording one-time mutable-state mutations, failures/rejections,
// empty results, or raw HTTP transport are not durable knowledge. The formation
// filter stops new ones; this list lets `mechanic --repair` quarantine pre-existing
// active tool-event rows that predate the filter (the cron-confabulation source,
// where a stale "created cron job X" resurfaced as a current fact). Keep in sync
// with the formation filter. Lowercased; matched against lower()ed columns.
var volatileToolEventMarkers = []string{
	"created cron", "deleted cron", "updated cron job", "scheduled cron job",
	"created task", "deleted task", "cancelled task", "canceled task",
	"rejected]", "error:",
	"no memories found", "no results", "nothing found", "no matching",
	"http/1.", "http/2", "http/3",
}

// HygieneReport summarizes a RunHygiene pass.
type HygieneReport struct {
	OrphanReactTraces     int64 `json:"orphan_react_traces"`
	StaledMemories        int64 `json:"staled_memories"`
	QuarantinedRows       int64 `json:"quarantined_rows"`
	DeletedFacts          int64 `json:"deleted_facts"`
	InactiveIndexRows     int64 `json:"inactive_index_rows"`
	InactiveFTSRows       int64 `json:"inactive_fts_rows"`
	InactiveEmbeddingRows int64 `json:"inactive_embedding_rows"`
	PurgedQuarantine      int64 `json:"purged_quarantine"`

	VolatileToolEventStaled      int64 `json:"volatile_tool_event_staled"`
	VolatileToolEventQuarantined int64 `json:"volatile_tool_event_quarantined"`

	AgencyAccretionPruned       int64 `json:"agency_accretion_pruned"`
	AgencyChurnQuestionsRemoved int64 `json:"agency_churn_questions_removed"`
	AgencyDecisionsPruned       int64 `json:"agency_decisions_pruned"`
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
	if r.VolatileToolEventStaled, r.VolatileToolEventQuarantined, err = s.repairVolatileToolEventMemories(ctx, retentionDays); err != nil {
		return r, err
	}
	if r.InactiveIndexRows, r.InactiveFTSRows, r.InactiveEmbeddingRows, err = s.repairInactiveMemoryDerivedRows(ctx); err != nil {
		return r, err
	}
	if r.PurgedQuarantine, err = s.PurgeExpiredMechanicQuarantine(ctx, now); err != nil {
		return r, err
	}
	if r.AgencyAccretionPruned, r.AgencyChurnQuestionsRemoved, r.AgencyDecisionsPruned, err = s.repairAgencyChurnArtifacts(ctx, retentionDays, now); err != nil {
		return r, err
	}
	return r, nil
}

// dedupToolFactAccretionSQL collapses duplicate 'tool-fact:' working-memory
// accretions to the single newest row per distinct content. It must stay set-
// based: the maintenance heartbeat runs it on the whole working_memory table
// (5599 rows in production, no index on content), and a per-row correlated MAX
// scan held the single SQLite WAL writer past the 30s busy_timeout on the first
// post-upgrade run, starving inbound message intake (RCA 2026-06-11). The window
// form scans the candidate set once; TestDedupToolFactAccretion_PlanHasNoCorrelatedSubquery
// guards against a regression back to a correlated plan.
const dedupToolFactAccretionSQL = `
	DELETE FROM working_memory
	 WHERE id IN (
	   SELECT id FROM (
	     SELECT id,
	            ROW_NUMBER() OVER (PARTITION BY content ORDER BY created_at DESC, id DESC) AS rn
	       FROM working_memory
	      WHERE content LIKE 'tool-fact: %'
	   ) ranked
	   WHERE ranked.rn > 1
	 )`

// repairAgencyChurnArtifacts heals the agency runaway-loop damage class
// (recorded 2026-06-11: one junk unresolved_question drove an investigation
// every cadence tick, accreting duplicate 'tool-fact:' working-memory rows and
// 23k audit decisions). Three repairs, signature-based rather than
// content-specific:
//  1. duplicate 'tool-fact:' working-memory accretions collapse to the newest
//     row per (content);
//  2. unresolved_question rows whose agency candidate has exhausted the
//     executed-attempt budget are removed together with their remaining
//     derivative accretion;
//  3. agency_decisions audit rows past retention are pruned, except 'parked'
//     markers, which the evaluation gate still consults.
func (s *Store) repairAgencyChurnArtifacts(ctx context.Context, retentionDays int, now time.Time) (accretionPruned, questionsRemoved, decisionsPruned int64, err error) {
	if retentionDays <= 0 {
		retentionDays = core.DefaultMechanicQuarantineRetentionDays
	}

	res, err := s.ExecContext(ctx, dedupToolFactAccretionSQL)
	if err != nil {
		return 0, 0, 0, err
	}
	accretionPruned, _ = res.RowsAffected()

	const exhaustedQuestions = `
		SELECT q.id FROM working_memory q
		 WHERE q.entry_type = 'unresolved_question'
		   AND (
		     SELECT COUNT(*) FROM agency_decisions d
		      WHERE d.candidate_id = 'memory-diagnose-' || q.id
		        AND d.outcome = 'executed'
		   ) >= ?`

	res, err = s.ExecContext(ctx, `
		DELETE FROM working_memory
		 WHERE content IN (
		   SELECT 'tool-fact: ' || q.content FROM working_memory q WHERE q.id IN (`+exhaustedQuestions+`)
		 )`, core.DefaultAgencyMaxCandidateAttempts)
	if err != nil {
		return accretionPruned, 0, 0, err
	}
	linked, _ := res.RowsAffected()
	accretionPruned += linked

	res, err = s.ExecContext(ctx,
		`DELETE FROM working_memory WHERE id IN (`+exhaustedQuestions+`)`,
		core.DefaultAgencyMaxCandidateAttempts)
	if err != nil {
		return accretionPruned, 0, 0, err
	}
	questionsRemoved, _ = res.RowsAffected()

	cutoff := now.AddDate(0, 0, -retentionDays).UTC().Format("2006-01-02 15:04:05")
	res, err = s.ExecContext(ctx, `
		DELETE FROM agency_decisions
		 WHERE created_at < ? AND outcome != 'parked'`, cutoff)
	if err != nil {
		return accretionPruned, questionsRemoved, 0, err
	}
	decisionsPruned, _ = res.RowsAffected()
	return accretionPruned, questionsRemoved, decisionsPruned, nil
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

// likeAnyClause builds an OR-joined "(lower(col) LIKE ? OR ...)" predicate over
// every (column, marker) pair, returning the SQL fragment and the matching
// %marker% arguments in the same order.
func likeAnyClause(columns, markers []string) (string, []any) {
	parts := make([]string, 0, len(columns)*len(markers))
	args := make([]any, 0, len(columns)*len(markers))
	for _, m := range markers {
		for _, c := range columns {
			parts = append(parts, "lower("+c+") LIKE ?")
			args = append(args, "%"+m+"%")
		}
	}
	return "(" + strings.Join(parts, " OR ") + ")", args
}

// repairVolatileToolEventMemories quarantines and stales active tool-event memories
// whose content records a non-durable operational event (one-time mutable-state
// mutations, failures/rejections, empty results, transport noise). These were the
// cron-confabulation source: a stale "created cron job X" tool-event resurfaced via
// retrieval as a current fact. The formation filter blocks new ones; this repair
// neutralizes pre-existing rows so production self-heals via `mechanic --repair`
// instead of manual SQL. Non-destructive (memory_state='stale') and idempotent.
func (s *Store) repairVolatileToolEventMemories(ctx context.Context, retentionDays int) (staledRows int64, quarantinedRows int64, err error) {
	if retentionDays <= 0 {
		retentionDays = core.DefaultMechanicQuarantineRetentionDays
	}
	semClause, semArgs := likeAnyClause([]string{"value", "key"}, volatileToolEventMarkers)
	epiClause, epiArgs := likeAnyClause([]string{"content"}, volatileToolEventMarkers)

	semIDs, err := s.collectRowIDs(ctx,
		`SELECT id FROM semantic_memory
		  WHERE memory_state IN ('active', 'promoted') AND category = 'tool_event' AND `+semClause, semArgs...)
	if err != nil {
		return 0, 0, err
	}
	epiIDs, err := s.collectRowIDs(ctx,
		`SELECT id FROM episodic_memory
		  WHERE memory_state IN ('active', 'promoted') AND classification = 'tool_event' AND `+epiClause, epiArgs...)
	if err != nil {
		return 0, 0, err
	}

	for _, spec := range []struct {
		table string
		ids   []string
	}{
		{table: "semantic_memory", ids: semIDs},
		{table: "episodic_memory", ids: epiIDs},
	} {
		records, qErr := s.QuarantineRows(ctx, MechanicQuarantineOptions{
			SourceTable:   spec.table,
			SourceIDs:     spec.ids,
			Reason:        volatileToolEventReason,
			Diagnosis:     volatileToolEventDiagnosis,
			RetentionDays: retentionDays,
		})
		if qErr != nil {
			return 0, quarantinedRows, qErr
		}
		quarantinedRows += int64(len(records))
	}

	res, err := s.ExecContext(ctx,
		`UPDATE semantic_memory SET memory_state = 'stale', state_reason = ?
		  WHERE memory_state IN ('active', 'promoted') AND category = 'tool_event' AND `+semClause,
		append([]any{volatileToolEventStateReason}, semArgs...)...)
	if err != nil {
		return staledRows, quarantinedRows, err
	}
	if n, cErr := res.RowsAffected(); cErr == nil {
		staledRows += n
	}

	res, err = s.ExecContext(ctx,
		`UPDATE episodic_memory SET memory_state = 'stale', state_reason = ?
		  WHERE memory_state IN ('active', 'promoted') AND classification = 'tool_event' AND `+epiClause,
		append([]any{volatileToolEventStateReason}, epiArgs...)...)
	if err != nil {
		return staledRows, quarantinedRows, err
	}
	if n, cErr := res.RowsAffected(); cErr == nil {
		staledRows += n
	}

	return staledRows, quarantinedRows, nil
}

func (s *Store) collectRowIDs(ctx context.Context, query string, args ...any) ([]string, error) {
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

func (s *Store) repairInactiveMemoryDerivedRows(ctx context.Context) (indexRows int64, ftsRows int64, embeddingRows int64, err error) {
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
		return 0, 0, 0, err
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
		return indexRows, 0, 0, err
	}
	if n, countErr := ftsResult.RowsAffected(); countErr == nil {
		ftsRows = n
	}

	// Third derived structure: the vector index. Embeddings whose source memory is
	// no longer active still surface the stale content via semantic/vector retrieval,
	// bypassing the memory_state filter entirely (the cron-phantom resurfaced through
	// embeddings even after memory_index + memory_fts were cleaned). Scoped to memory
	// source tables only — session_messages / knowledge_facts embeddings are not
	// memory_state-tracked and must not be reaped here.
	embeddingResult, err := s.ExecContext(ctx,
		`DELETE FROM embeddings
		  WHERE (
		      source_table IN ('semantic_memory', 'semantic')
		      AND NOT EXISTS (
		        SELECT 1 FROM semantic_memory sm
		         WHERE sm.id = embeddings.source_id
		           AND sm.memory_state = 'active'
		      )
		    )
		    OR (
		      source_table IN ('episodic_memory', 'episodic')
		      AND NOT EXISTS (
		        SELECT 1 FROM episodic_memory em
		         WHERE em.id = embeddings.source_id
		           AND em.memory_state IN ('active', 'promoted')
		      )
		    )`)
	if err != nil {
		return indexRows, ftsRows, 0, err
	}
	if n, countErr := embeddingResult.RowsAffected(); countErr == nil {
		embeddingRows = n
	}

	return indexRows, ftsRows, embeddingRows, nil
}
