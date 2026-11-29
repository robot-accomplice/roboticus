// Code organization: part of package db, split from efficiency_repo.go (~500-line cap).
//
// BuildUserProfile aggregates session/cost/quality stats into a recommendation profile.
package db

import (
	"context"
	"database/sql"
)

// queryUserModelStats loads per-model turn/cost/cache/density stats for the
// user profile, returning the ordered model list and a per-model stats map.
func (r *EfficiencyRepository) queryUserModelStats(
	ctx context.Context,
	cutoff string,
) ([]string, map[string]RecommendationModelStats, error) {
	modelRows, err := r.q.QueryContext(ctx,
		`SELECT
		   CASE WHEN model NOT LIKE '%/%' AND provider != '' THEN provider || '/' || model ELSE model END AS model,
		   COUNT(*) AS turns,
		   AVG(cost) AS avg_cost,
		   CASE WHEN COUNT(*) > 0
		     THEN CAST(SUM(CASE WHEN cached = 1 THEN 1 ELSE 0 END) AS REAL) / COUNT(*)
		     ELSE 0.0 END AS cache_rate,
		   AVG(CAST(tokens_out AS REAL) / NULLIF(tokens_in, 0)) AS avg_density
		 FROM inference_costs
		 WHERE created_at >= `+cutoff+`
		 GROUP BY 1
		 ORDER BY turns DESC`)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = modelRows.Close() }()

	var modelsUsed []string
	modelStats := make(map[string]RecommendationModelStats)
	for modelRows.Next() {
		var model string
		var turns int64
		var avgCost, cacheRate float64
		var avgDensity sql.NullFloat64
		if err := modelRows.Scan(&model, &turns, &avgCost, &cacheRate, &avgDensity); err != nil {
			continue
		}
		modelsUsed = append(modelsUsed, model)
		modelStats[model] = RecommendationModelStats{
			Turns:            turns,
			AvgCost:          avgCost,
			CacheHitRate:     cacheRate,
			AvgOutputDensity: avgDensity.Float64,
		}
	}
	return modelsUsed, modelStats, nil
}

// BuildUserProfile aggregates user behavior for recommendation engine.
func (r *EfficiencyRepository) BuildUserProfile(
	ctx context.Context,
	period string,
) (*RecommendationUserProfile, error) {
	cutoff := cutoffExpr(period)
	// sessions.created_at is INTEGER epoch ms since migration 199; see cutoffEpochMsExpr.
	sessionCutoff := cutoffEpochMsExpr(period)

	// Session stats.
	var totalSessions int64
	var avgSessionLength float64
	_ = r.q.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(AVG(msg_count), 0) FROM (
		   SELECT s.id, COUNT(m.id) AS msg_count
		   FROM sessions s
		   LEFT JOIN session_messages m ON m.session_id = s.id
		   WHERE s.created_at >= `+sessionCutoff+`
		   GROUP BY s.id
		 )`).Scan(&totalSessions, &avgSessionLength)

	// Inference cost stats.
	var totalTurns int64
	var totalCost, avgTokensPerTurn, cacheHitRate float64
	_ = r.q.QueryRowContext(ctx,
		`SELECT
		   COUNT(*),
		   COALESCE(SUM(cost), 0),
		   COALESCE(AVG(tokens_in + tokens_out), 0),
		   CASE WHEN COUNT(*) > 0
		     THEN CAST(SUM(CASE WHEN cached = 1 THEN 1 ELSE 0 END) AS REAL) / COUNT(*)
		     ELSE 0.0 END
		 FROM inference_costs
		 WHERE created_at >= `+cutoff).Scan(&totalTurns, &totalCost, &avgTokensPerTurn, &cacheHitRate)

	// Per-model stats.
	modelsUsed, modelStats, err := r.queryUserModelStats(ctx, cutoff)
	if err != nil {
		return nil, err
	}

	// Tool success rate.
	var toolSuccessRate float64
	_ = r.q.QueryRowContext(ctx,
		`SELECT CASE WHEN COUNT(*) > 0
		   THEN CAST(SUM(CASE WHEN status = 'success' THEN 1 ELSE 0 END) AS REAL) / COUNT(*)
		   ELSE 1.0 END
		 FROM tool_calls WHERE created_at >= `+cutoff).Scan(&toolSuccessRate)

	// Quality from turn_feedback.
	var gradedTurns int64
	var avgQuality sql.NullFloat64
	_ = r.q.QueryRowContext(ctx,
		`SELECT COUNT(*), AVG(CAST(tf.grade AS REAL))
		 FROM turn_feedback tf
		 JOIN turns t ON t.id = tf.turn_id
		 JOIN sessions s ON s.id = t.session_id
		 WHERE s.created_at >= `+sessionCutoff).Scan(&gradedTurns, &avgQuality)

	gradeCoverage := 0.0
	if totalTurns > 0 {
		gradeCoverage = float64(gradedTurns) / float64(totalTurns)
	}

	// Memory retrieval rate.
	memoryRetrievalRate := 0.5
	_ = r.q.QueryRowContext(ctx,
		`SELECT CASE WHEN COUNT(*) > 0
		   THEN CAST(SUM(CASE WHEN memory_tokens > 0 THEN 1 ELSE 0 END) AS REAL) / COUNT(*)
		   ELSE 0.5 END
		 FROM context_snapshots WHERE created_at >= `+cutoff).Scan(&memoryRetrievalRate)

	var qualityPtr *float64
	if avgQuality.Valid {
		qualityPtr = &avgQuality.Float64
	}

	return &RecommendationUserProfile{
		TotalSessions:       totalSessions,
		TotalTurns:          totalTurns,
		TotalCost:           totalCost,
		AvgQuality:          qualityPtr,
		GradeCoverage:       gradeCoverage,
		ModelsUsed:          modelsUsed,
		ModelStats:          modelStats,
		AvgSessionLength:    avgSessionLength,
		AvgTokensPerTurn:    avgTokensPerTurn,
		ToolSuccessRate:     toolSuccessRate,
		CacheHitRate:        cacheHitRate,
		MemoryRetrievalRate: memoryRetrievalRate,
	}, nil
}
