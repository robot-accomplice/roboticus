// Efficiency tracking — per-model cost/quality analysis and user profile building.
//

package db

import (
	"context"
	"database/sql"
	"math"
)

// EfficiencyRepository computes efficiency analytics.
type EfficiencyRepository struct {
	q Querier
}

// NewEfficiencyRepository creates an efficiency repository.
func NewEfficiencyRepository(q Querier) *EfficiencyRepository {
	return &EfficiencyRepository{q: q}
}

// ── Helpers ─────────────────────────────────────────────────────────────

func round6(v float64) float64 {
	return math.Round(v*1_000_000) / 1_000_000
}

// periodModifier maps a reporting period to the SQLite date modifier that opens its window.
// It is the one definition both cutoff builders read, so a new period cannot reach one of them
// and miss the other. An unknown period yields "" and both builders then open the window at the
// epoch, which keeps the previous behaviour of counting everything.
var periodModifier = map[string]string{
	"1h":  "-1 hour",
	"24h": "-1 day",
	"7d":  "-7 days",
	"30d": "-30 days",
}

// cutoffExpr builds the window start for the tables that still store TEXT timestamps:
// inference_costs, tool_calls, context_snapshots and turn_feedback.
func cutoffExpr(period string) string {
	mod, ok := periodModifier[period]
	if !ok {
		return "datetime('1970-01-01')"
	}
	return "datetime('now', '" + mod + "')"
}

// cutoffEpochMsExpr builds the same window start as INTEGER epoch milliseconds, for the tables
// migration 199 converted: sessions, turns and session_messages.
//
// The two forms are not interchangeable. SQLite orders values by storage class before value, and
// every INTEGER sorts before every TEXT, so comparing an epoch-ms column against a text datetime
// is false for every row: the query returns nothing and reads as "no activity" rather than failing.
func cutoffEpochMsExpr(period string) string {
	mod, ok := periodModifier[period]
	if !ok {
		return "0"
	}
	return "CAST(unixepoch('now', '" + mod + "') AS INTEGER) * 1000"
}

func trendLabel(firstHalf, secondHalf float64) string {
	if firstHalf == 0 && secondHalf == 0 {
		return "stable"
	}
	base := math.Max(firstHalf, 0.001)
	pct := (secondHalf - firstHalf) / base
	if pct > 0.05 {
		return "increasing"
	}
	if pct < -0.05 {
		return "decreasing"
	}
	return "stable"
}

// ── rawModelRow ─────────────────────────────────────────────────────────

type rawModelRow struct {
	model          string
	totalTurns     int64
	lastInvokedAt  sql.NullString
	avgOutputDens  float64
	totalCost      float64
	totalTokensOut int64
	totalTokensIn  int64
	cachedCount    int64
	avgCostPerTurn float64
}

// ── ComputeEfficiency ───────────────────────────────────────────────────

// ComputeEfficiency computes a full efficiency report for the given period.
func (r *EfficiencyRepository) ComputeEfficiency(
	ctx context.Context,
	period string,
	modelFilter string,
) (*EfficiencyReport, error) {
	cutoff := cutoffExpr(period)

	modelClause := ""
	var modelArgs []any
	if modelFilter != "" {
		modelClause = " AND model = ?"
		modelArgs = append(modelArgs, modelFilter)
	}

	rawRows, err := r.queryModelRows(ctx, cutoff, modelClause, modelArgs)
	if err != nil {
		return nil, err
	}

	timeSeries, err := r.queryTimeSeries(ctx, cutoff, modelClause, modelArgs)
	if err != nil {
		return nil, err
	}

	// Build per-model trend data from time series.
	modelTS := make(map[string][]TimeSeriesPoint)
	for _, pt := range timeSeries {
		modelTS[pt.Model] = append(modelTS[pt.Model], pt)
	}

	// Assemble ModelEfficiency map.
	models := make(map[string]ModelEfficiency)
	var grandTotalCost float64
	var grandTotalTurns int64
	var mostExpensive *struct {
		model string
		cost  float64
	}
	var mostEfficient *struct {
		model   string
		density float64
	}

	for _, rm := range rawRows {
		eff := r.buildModelEfficiency(ctx, rm, modelTS[rm.model], cutoff)

		grandTotalCost += rm.totalCost
		grandTotalTurns += rm.totalTurns

		if mostExpensive == nil || rm.totalCost > mostExpensive.cost {
			mostExpensive = &struct {
				model string
				cost  float64
			}{rm.model, rm.totalCost}
		}
		if mostEfficient == nil || rm.avgOutputDens > mostEfficient.density {
			mostEfficient = &struct {
				model   string
				density float64
			}{rm.model, rm.avgOutputDens}
		}

		models[rm.model] = eff
	}

	totalCacheSavings := 0.0
	for _, m := range models {
		totalCacheSavings += m.Cost.CacheSavings
	}

	biggestCostDriver := "none"
	expModel := ""
	effModel := ""
	if mostExpensive != nil {
		biggestCostDriver = mostExpensive.model
		expModel = mostExpensive.model
	}
	if mostEfficient != nil {
		effModel = mostEfficient.model
	}

	return &EfficiencyReport{
		Period:     period,
		Models:     models,
		TimeSeries: timeSeries,
		Totals: EfficiencyTotals{
			TotalCost:          round6(grandTotalCost),
			TotalCacheSavings:  round6(totalCacheSavings),
			TotalTurns:         grandTotalTurns,
			MostExpensiveModel: expModel,
			MostEfficientModel: effModel,
			BiggestCostDriver:  biggestCostDriver,
		},
	}, nil
}

// buildModelEfficiency assembles the ModelEfficiency record for a single raw
// per-model aggregate row, including trend, attribution, and quality metrics.
func (r *EfficiencyRepository) buildModelEfficiency(
	ctx context.Context,
	rm rawModelRow,
	pts []TimeSeriesPoint,
	cutoff string,
) ModelEfficiency {
	cacheHitRate := 0.0
	if rm.totalTurns > 0 {
		cacheHitRate = float64(rm.cachedCount) / float64(rm.totalTurns)
	}
	perOutputToken := 0.0
	if rm.totalTokensOut > 0 {
		perOutputToken = rm.totalCost / float64(rm.totalTokensOut)
	}

	inputFraction := 0.5
	if rm.totalTokensIn+rm.totalTokensOut > 0 {
		inputFraction = float64(rm.totalTokensIn) / float64(rm.totalTokensIn+rm.totalTokensOut)
	}
	cacheSavings := float64(rm.cachedCount) * rm.avgCostPerTurn * inputFraction

	// Trends from time-series split.
	trend := computeModelTrend(pts)

	// Attribution: without context_snapshots, attribute all input to history.
	attribution := CostAttribution{
		History: AttributionDetail{
			Tokens: rm.totalTokensIn,
			Cost:   rm.totalCost * inputFraction,
			Pct:    100.0,
		},
	}

	// Quality metrics from turn_feedback.
	quality := r.computeQualityForModel(ctx, rm.model, cutoff, rm.totalTurns)

	return ModelEfficiency{
		Model:            rm.model,
		TotalTurns:       rm.totalTurns,
		LastInvokedAt:    rm.lastInvokedAt.String,
		SuccessCount:     rm.totalTurns,
		AvgOutputDensity: rm.avgOutputDens,
		CacheHitRate:     cacheHitRate,
		Cost: CostMetrics{
			Total:            round6(rm.totalCost),
			PerOutputToken:   round6(perOutputToken),
			EffectivePerTurn: round6(rm.avgCostPerTurn),
			CacheSavings:     round6(cacheSavings),
			CumulativeTrend:  trend.CostPerTurn,
			Attribution:      attribution,
		},
		Trend:   trend,
		Quality: quality,
	}
}

// queryModelRows loads the per-model aggregate rows for the efficiency report.
// Normalizes model names: combine "qwen3.5:35b" and "ollama/qwen3.5:35b" into one row.
func (r *EfficiencyRepository) queryModelRows(
	ctx context.Context,
	cutoff, modelClause string,
	modelArgs []any,
) ([]rawModelRow, error) {
	mainSQL := `SELECT
		CASE WHEN model NOT LIKE '%/%' AND provider != '' THEN provider || '/' || model ELSE model END AS norm_model,
		COUNT(*) AS total_turns,
		MAX(created_at) AS last_invoked_at,
		AVG(CAST(tokens_out AS REAL) / NULLIF(tokens_in, 0)) AS avg_output_density,
		SUM(cost) AS total_cost,
		SUM(tokens_out) AS total_tokens_out,
		SUM(tokens_in) AS total_tokens_in,
		SUM(CASE WHEN cached = 1 THEN 1 ELSE 0 END) AS cached_count,
		AVG(cost) AS avg_cost_per_turn
	FROM inference_costs
	WHERE created_at >= ` + cutoff + modelClause + `
	GROUP BY norm_model
	ORDER BY total_cost DESC`

	args := make([]any, len(modelArgs))
	copy(args, modelArgs)

	rows, err := r.q.QueryContext(ctx, mainSQL, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var rawRows []rawModelRow
	for rows.Next() {
		var rm rawModelRow
		var avgOD, totalCost sql.NullFloat64
		var tokOut, tokIn, cached sql.NullInt64
		var avgCPT sql.NullFloat64
		if err := rows.Scan(&rm.model, &rm.totalTurns, &rm.lastInvokedAt,
			&avgOD, &totalCost, &tokOut, &tokIn, &cached, &avgCPT); err != nil {
			return nil, err
		}
		rm.avgOutputDens = avgOD.Float64
		rm.totalCost = totalCost.Float64
		rm.totalTokensOut = tokOut.Int64
		rm.totalTokensIn = tokIn.Int64
		rm.cachedCount = cached.Int64
		rm.avgCostPerTurn = avgCPT.Float64
		rawRows = append(rawRows, rm)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return rawRows, nil
}

// queryTimeSeries loads daily-bucket time-series points for the efficiency report.
func (r *EfficiencyRepository) queryTimeSeries(
	ctx context.Context,
	cutoff, modelClause string,
	modelArgs []any,
) ([]TimeSeriesPoint, error) {
	tsSQL := `SELECT
		strftime('%Y-%m-%d', created_at) AS bucket,
		model,
		AVG(CAST(tokens_out AS REAL) / NULLIF(tokens_in, 0)) AS output_density,
		SUM(cost) AS cost,
		COUNT(*) AS turns,
		SUM(CASE WHEN cached = 1 THEN 1 ELSE 0 END) AS cached_count
	FROM inference_costs
	WHERE created_at >= ` + cutoff + modelClause + `
	GROUP BY bucket, model
	ORDER BY bucket`

	tsArgs := make([]any, len(modelArgs))
	copy(tsArgs, modelArgs)

	tsRows, err := r.q.QueryContext(ctx, tsSQL, tsArgs...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tsRows.Close() }()

	var timeSeries []TimeSeriesPoint
	for tsRows.Next() {
		var pt TimeSeriesPoint
		var od, cost sql.NullFloat64
		var cached sql.NullInt64
		if err := tsRows.Scan(&pt.Bucket, &pt.Model, &od, &cost, &pt.Turns, &cached); err != nil {
			return nil, err
		}
		pt.OutputDensity = od.Float64
		pt.Cost = cost.Float64
		pt.CachedCount = cached.Int64
		timeSeries = append(timeSeries, pt)
	}
	if err := tsRows.Err(); err != nil {
		return nil, err
	}
	return timeSeries, nil
}

// computeModelTrend derives output-density, cost-per-turn, and cache-hit-rate
// trend labels by splitting a model's time-series points into halves.
func computeModelTrend(pts []TimeSeriesPoint) TrendMetrics {
	trend := TrendMetrics{OutputDensity: "stable", CostPerTurn: "stable", CacheHitRate: "stable"}
	if len(pts) < 2 {
		return trend
	}

	mid := len(pts) / 2
	first, second := pts[:mid], pts[mid:]

	avgSlice := func(slice []TimeSeriesPoint, f func(TimeSeriesPoint) float64) float64 {
		if len(slice) == 0 {
			return 0
		}
		sum := 0.0
		for _, p := range slice {
			sum += f(p)
		}
		return sum / float64(len(slice))
	}

	trend.OutputDensity = trendLabel(
		avgSlice(first, func(p TimeSeriesPoint) float64 { return p.OutputDensity }),
		avgSlice(second, func(p TimeSeriesPoint) float64 { return p.OutputDensity }))
	trend.CostPerTurn = trendLabel(
		avgSlice(first, func(p TimeSeriesPoint) float64 {
			if p.Turns > 0 {
				return p.Cost / float64(p.Turns)
			}
			return 0
		}),
		avgSlice(second, func(p TimeSeriesPoint) float64 {
			if p.Turns > 0 {
				return p.Cost / float64(p.Turns)
			}
			return 0
		}))
	trend.CacheHitRate = trendLabel(
		avgSlice(first, func(p TimeSeriesPoint) float64 {
			if p.Turns > 0 {
				return float64(p.CachedCount) / float64(p.Turns)
			}
			return 0
		}),
		avgSlice(second, func(p TimeSeriesPoint) float64 {
			if p.Turns > 0 {
				return float64(p.CachedCount) / float64(p.Turns)
			}
			return 0
		}))
	return trend
}

// computeQualityForModel queries turn_feedback for quality metrics.
func (r *EfficiencyRepository) computeQualityForModel(
	ctx context.Context,
	model, cutoff string,
	totalTurns int64,
) *QualityMetrics {
	qualitySQL := `SELECT tf.grade, t.cost
		FROM turn_feedback tf
		JOIN turns t ON t.id = tf.turn_id
		WHERE t.model = ? AND tf.created_at >= ` + cutoff

	rows, err := r.q.QueryContext(ctx, qualitySQL, model)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	type gradeRow struct {
		grade int
		cost  float64
	}
	var gradeRows []gradeRow
	for rows.Next() {
		var g gradeRow
		var cost sql.NullFloat64
		if err := rows.Scan(&g.grade, &cost); err != nil {
			continue
		}
		g.cost = cost.Float64
		gradeRows = append(gradeRows, g)
	}

	if len(gradeRows) == 0 {
		return nil
	}

	gradeCount := int64(len(gradeRows))
	sumGrade := int64(0)
	totalCost := 0.0
	totalQuality := 0.0
	for _, g := range gradeRows {
		sumGrade += int64(g.grade)
		totalCost += g.cost
		totalQuality += float64(g.grade)
	}

	avgGrade := float64(sumGrade) / float64(gradeCount)
	gradeCoverage := 0.0
	if totalTurns > 0 {
		gradeCoverage = float64(gradeCount) / float64(totalTurns)
	}
	costPerQP := 0.0
	if totalQuality > 0 {
		costPerQP = totalCost / totalQuality
	}

	trend := "stable"
	if len(gradeRows) >= 4 {
		half := len(gradeRows) / 2
		firstSum := 0.0
		for _, g := range gradeRows[:half] {
			firstSum += float64(g.grade)
		}
		secondSum := 0.0
		for _, g := range gradeRows[half:] {
			secondSum += float64(g.grade)
		}
		trend = trendLabel(firstSum/float64(half), secondSum/float64(len(gradeRows)-half))
	}

	return &QualityMetrics{
		AvgGrade:            avgGrade,
		GradeCount:          gradeCount,
		GradeCoverage:       gradeCoverage,
		CostPerQualityPoint: costPerQP,
		ByComplexity:        make(map[string]float64),
		MemoryImpact:        MemoryImpact{},
		Trend:               trend,
	}
}
