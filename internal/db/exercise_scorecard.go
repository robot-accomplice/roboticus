// Code organization: scorecard aggregation read path, split from exercise_repo.go
// by responsibility (~500-line cap).

package db

import (
	"context"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"
)

// ExerciseScorecardEntry holds per-model per-intent average quality.
type ExerciseScorecardEntry struct {
	Model        string  `json:"model"`
	IntentClass  string  `json:"intent_class"`
	AvgQuality   float64 `json:"avg_quality"`
	AvgLatencyMs int64   `json:"avg_latency_ms"`
	Count        int     `json:"count"`
}

// ExerciseInfraFailureClasses are result_class values marking a row as an infrastructure/
// transport/guard failure (or a withheld, non-evaluable response) rather than scorable model
// output. Rows in this set are excluded from the scorecard so provider outages and rejected
// responses never count as model quality evidence.
//
// THIS IS THE SINGLE SOURCE OF TRUTH for that set, and it lives here because internal/llm
// imports internal/db (so db cannot import llm): llm's efficacy predicate derives from this
// list rather than keeping its own copy. It previously WAS a separate hand-maintained copy,
// and it silently fell four classes behind -- model_not_found, forced_tool_choice_unsupported,
// parse_empty_choices and max_turns_exceeded were excluded in memory but AVERAGED IN by the SQL
// scorecard, so a provider-contract bug scored a good model 0.00 on a whole intent, hard-failed
// it in `models recommend`, and got baked into the router priors by reseed-baselines -- while
// the display surface showed nothing wrong. Add new excluded classes HERE and nowhere else.
var ExerciseInfraFailureClasses = []string{
	"transport_error", "provider_timeout", "provider_unreachable",
	"model_unavailable", "invalid_request", "provider_server_error",
	"provider_selection_failure", "runner_failure", "validity_ambiguous",
	"provider_authentication_failure", "provider_credit_exhausted",
	"provider_circuit_open", "response_rejected",
	"model_not_found", "forced_tool_choice_unsupported",
	"parse_empty_choices", "max_turns_exceeded",
	// The grading host lacked the coding toolchain. Excluded for exactly the reason named above:
	// otherwise a missing `go` binary scores every CODING row 0.00 and is baked into the priors.
	"coding_toolchain_unavailable",
}

// scorecardExclusionPredicate returns the SQL `NOT (...)` clause that drops
// infrastructure failures, error-only rows, and empty unscored rows for the
// given column alias (e.g. "e" or "er"). Built once from
// ExerciseInfraFailureClasses so the two scorecard scan sites can never drift.
func scorecardExclusionPredicate(alias string) string {
	quoted := make([]string, len(ExerciseInfraFailureClasses))
	for i, class := range ExerciseInfraFailureClasses {
		quoted[i] = "'" + class + "'"
	}
	return fmt.Sprintf(`NOT (
	   COALESCE(%[1]s.result_class, '') IN (%[2]s)
	   OR (COALESCE(%[1]s.result_class, '') = '' AND TRIM(COALESCE(%[1]s.error_msg, '')) <> '')
	   OR (
	     COALESCE(%[1]s.result_class, '') = ''
	     AND TRIM(COALESCE(%[1]s.error_msg, '')) = ''
	     AND TRIM(COALESCE(%[1]s.content, '')) = ''
	     AND COALESCE(%[1]s.passed, 0) = 0
	     AND COALESCE(%[1]s.quality, 0) = 0
	   )
	 )`, alias, strings.Join(quoted, ", "))
}

// ExerciseScorecard returns per-model per-intent average quality from the
// latest run that exercised each specific model+intent slice. A partial
// intent rerun updates that intent without erasing historical evidence for
// the model's other intents.
//
// Single-revision soundness (F2): a recommendation must never compose a model's
// CODING row from an OLD binary with its TOOL_USE row from a NEW one — a profile
// that never existed on one code version. So the scorecard is pinned to a single
// git_revision: the one recorded on the most-recently-started baseline_run that
// carries a non-empty git_revision. Only exercise_results whose run belongs to
// that revision are eligible; rows from other revisions are excluded. When NO
// run has a recorded git_revision (legacy data predating capture), the pin is a
// no-op and all rows remain eligible, preserving historical evidence.
func ExerciseScorecard(ctx context.Context, store *Store) []ExerciseScorecardEntry {
	query := fmt.Sprintf(`WITH model_pinned_rev AS (
	   -- F2 single-revision soundness enforced PER MODEL (not globally): each
	   -- model's score is pinned to the git_revision of THAT model's most-recently
	   -- started run (a revisioned run wins over an unknown-revision one; '' only
	   -- when the model has no revisioned run, preserving legacy evidence). Doing
	   -- this per-model means exercising ONE model never excludes every OTHER model
	   -- (whose last run was at an older revision) from the scorecard/comparison.
	   SELECT model, rev FROM (
	     SELECT e.model AS model,
	            COALESCE(TRIM(br.git_revision), '') AS rev,
	            ROW_NUMBER() OVER (
	              PARTITION BY e.model
	              ORDER BY (CASE WHEN COALESCE(TRIM(br.git_revision), '') <> '' THEN 0 ELSE 1 END) ASC,
	                       COALESCE(br.started_at, e.created_at) DESC, e.rowid DESC
	            ) AS rn
	     FROM exercise_results e
	     LEFT JOIN baseline_runs br ON br.run_id = e.run_id
	   ) WHERE rn = 1
	 ),
	 revision_runs AS (
	   -- (model, run) pairs eligible under each model's own pinned revision.
	   SELECT DISTINCT e.model AS model, e.run_id AS run_id
	   FROM exercise_results e
	   LEFT JOIN baseline_runs br ON br.run_id = e.run_id
	   JOIN model_pinned_rev mpr ON mpr.model = e.model
	   WHERE COALESCE(TRIM(br.git_revision), '') = mpr.rev
	 ),
	 latest_intent_runs AS (
	   SELECT model, intent_class, run_id FROM (
	     SELECT er.model, er.intent_class, er.run_id,
	            ROW_NUMBER() OVER (
	              PARTITION BY er.model, er.intent_class
	              ORDER BY er.created_at DESC, er.rowid DESC
	            ) AS rn
	     FROM exercise_results er
	     JOIN revision_runs rr ON rr.run_id = er.run_id AND rr.model = er.model
	     WHERE %[1]s
	   ) WHERE rn = 1
	 )
	 SELECT e.model, e.intent_class, AVG(e.quality),
	        CAST(AVG(CASE
	          WHEN json_valid(COALESCE(e.phase_timings_json, ''))
	            THEN COALESCE(NULLIF(json_extract(e.phase_timings_json, '$.model_inference_ms'), 0), e.latency_ms)
	          ELSE e.latency_ms
	        END) AS INTEGER),
	        COUNT(*)
	 FROM exercise_results e
	 INNER JOIN latest_intent_runs lr
	         ON e.model = lr.model
	        AND e.intent_class = lr.intent_class
	        AND e.run_id = lr.run_id
	 WHERE %[2]s
	 GROUP BY e.model, e.intent_class
	 ORDER BY e.model, e.intent_class`,
		scorecardExclusionPredicate("er"), scorecardExclusionPredicate("e"))
	rows, err := store.QueryContext(ctx, query)
	if err != nil {
		log.Warn().Err(err).Msg("exercise: scorecard query failed")
		return nil
	}
	defer func() { _ = rows.Close() }()

	var entries []ExerciseScorecardEntry
	for rows.Next() {
		var e ExerciseScorecardEntry
		if err := rows.Scan(&e.Model, &e.IntentClass, &e.AvgQuality, &e.AvgLatencyMs, &e.Count); err == nil {
			entries = append(entries, e)
		}
	}
	return entries
}
