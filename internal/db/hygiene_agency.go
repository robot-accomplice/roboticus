package db

import (
	"context"
	"time"

	"roboticus/internal/core"
)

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

	// Mirror the park gate's attempt accounting (ExecutedAttemptCount): a
	// candidate now exhausts its budget via completed runs OR deterministic
	// failures, so the hygiene cleanup must count both — otherwise a question
	// parked by repeated 'execution_failed' (not 'executed') would leave its
	// derivative accretion behind, re-arming the junk this repair removes.
	const exhaustedQuestions = `
		SELECT q.id FROM working_memory q
		 WHERE q.entry_type = 'unresolved_question'
		   AND (
		     SELECT COUNT(*) FROM agency_decisions d
		      WHERE d.candidate_id = 'memory-diagnose-' || q.id
		        AND d.outcome IN ('executed', 'execution_failed')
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

	// Prune junk unresolved_question entries captured from metadata timestamps or system/deploy notices.
	res, err = s.ExecContext(ctx, `
		DELETE FROM working_memory
		 WHERE entry_type = 'unresolved_question'
		   AND (
		     LOWER(content) LIKE 'unresolved: created_at:%'
		     OR LOWER(content) LIKE 'unresolved: updated_at:%'
		     OR LOWER(content) LIKE 'unresolved: system notice:%'
		     OR LOWER(content) LIKE 'unresolved: [deploy notice]%'
		     OR LOWER(content) LIKE 'unresolved: deploy notice:%'
		     OR LOWER(content) LIKE 'unresolved: [delegated to agency]%'
		   )`)
	if err != nil {
		return accretionPruned, questionsRemoved, 0, err
	}
	junkQuestions, _ := res.RowsAffected()
	questionsRemoved += junkQuestions

	// Prune stale working_memory open loops (unresolved_question, goal, assumption) older than
	// the proactive-memory recency window so past reminders and dead threads stop accumulating.
	openLoopCutoff := now.AddDate(0, 0, -core.AgencyProactiveMemoryRecencyDays).UTC().Format("2006-01-02 15:04:05")
	res, err = s.ExecContext(ctx, `
		DELETE FROM working_memory
		 WHERE entry_type IN ('unresolved_question', 'goal', 'assumption')
		   AND created_at < ?`, openLoopCutoff)
	if err != nil {
		return accretionPruned, questionsRemoved, 0, err
	}
	staleLoops, _ := res.RowsAffected()
	questionsRemoved += staleLoops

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
