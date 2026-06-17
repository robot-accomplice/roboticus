// Code organization: part of package statsstate, split from state.go (~500-line cap).
package statsstate

import (
	"context"
	"strconv"
	"strings"

	"roboticus/internal/db"
)

func ReadEfficiency(ctx context.Context, store *db.Store, period string) (map[string]any, error) {
	if store == nil {
		return emptyEfficiency(period), nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	hours := parsePeriodHours(period, 24)
	offset := strconv.Itoa(-hours)
	rq := db.NewRouteQueries(store)

	totalTokens, count, cachedCount, totalCost, avgLatency, err := rq.EfficiencyMetrics(ctx, offset)
	if err != nil {
		if isMissingTableError(err) {
			return emptyEfficiency(period), nil
		}
		return nil, err
	}

	cacheRate := 0.0
	if count > 0 {
		cacheRate = float64(cachedCount) / float64(count) * 100.0
	}

	models, missing, err := buildEfficiencyModelRows(ctx, rq, offset)
	if err != nil {
		return nil, err
	}
	if missing {
		return emptyEfficiency(period), nil
	}

	qualityByModel, err := buildEfficiencyQuality(ctx, rq, offset)
	if err != nil {
		return nil, err
	}

	modelsMap, mostExpensiveModel, mostEfficientModel := aggregateEfficiencyModels(models, qualityByModel)

	return map[string]any{
		"period":         period,
		"total_tokens":   totalTokens,
		"total_cost":     totalCost,
		"cache_hit_rate": cacheRate,
		"avg_latency_ms": avgLatency,
		"requests":       count,
		"models":         modelsMap,
		"totals": map[string]any{
			"total_turns":          count,
			"total_cost":           totalCost,
			"most_expensive_model": mostExpensiveModel,
			"most_efficient_model": mostEfficientModel,
		},
	}, nil
}

func emptyEfficiency(period string) map[string]any {
	return map[string]any{
		"period":         period,
		"total_tokens":   int64(0),
		"total_cost":     0.0,
		"cache_hit_rate": 0.0,
		"avg_latency_ms": 0.0,
		"requests":       int64(0),
		"models":         map[string]any{},
		"totals": map[string]any{
			"total_turns":          int64(0),
			"total_cost":           0.0,
			"most_expensive_model": "",
			"most_efficient_model": "",
		},
	}
}

func aggregateCostSource(cost float64, requests, tokensIn, tokensOut int64) string {
	if requests == 0 {
		return "unavailable"
	}
	if cost == 0 && tokensIn == 0 && tokensOut == 0 {
		return "unknown"
	}
	if cost == 0 {
		return "zero_or_unpriced"
	}
	return "estimated"
}

func isMissingColumnError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such column")
}

// buildEfficiencyModelRows reads the per-model cost breakdown. The returned
// missing flag is true when the underlying table is absent, signaling the
// caller to fall back to emptyEfficiency. Extracted from ReadEfficiency
// (~120-line cap).
func buildEfficiencyModelRows(ctx context.Context, rq *db.RouteQueries, offset string) ([]map[string]any, bool, error) {
	modelRows, err := rq.ModelCostBreakdown(ctx, offset)
	if err != nil {
		if isMissingTableError(err) {
			return nil, true, nil
		}
		return nil, false, err
	}
	defer func() { _ = modelRows.Close() }()

	models := make([]map[string]any, 0)
	for modelRows.Next() {
		var model string
		var cnt, tokIn, tokOut int64
		var cost float64
		if err := modelRows.Scan(&model, &cnt, &cost, &tokIn, &tokOut); err != nil {
			return nil, false, err
		}
		avgOut := 0.0
		costPerTurn := 0.0
		if cnt > 0 {
			avgOut = float64(tokOut) / float64(cnt)
			costPerTurn = cost / float64(cnt)
		}
		perOutputToken := 0.0
		if tokOut > 0 {
			perOutputToken = cost / float64(tokOut)
		}
		models = append(models, map[string]any{
			"model": model, "requests": cnt,
			"tokens_in": tokIn, "tokens_out": tokOut,
			"total_turns":        cnt,
			"cache_hit_rate":     0.0,
			"avg_output_tokens":  avgOut,
			"avg_output_density": 0.0,
			"cost": map[string]any{
				"total":              cost,
				"effective_per_turn": costPerTurn,
				"source":             aggregateCostSource(cost, cnt, tokIn, tokOut),
				"cache_savings":      0.0,
				"per_output_token":   perOutputToken,
				"cumulative_trend":   "stable",
				"attribution":        map[string]any{},
			},
			"trend": map[string]any{},
		})
	}
	if err := modelRows.Err(); err != nil {
		return nil, false, err
	}
	return models, false, nil
}

// buildEfficiencyQuality reads the per-model quality breakdown. Missing column
// or table errors yield an empty map rather than an error. Extracted from
// ReadEfficiency (~120-line cap).
func buildEfficiencyQuality(ctx context.Context, rq *db.RouteQueries, offset string) (map[string]map[string]any, error) {
	qualityByModel := map[string]map[string]any{}
	qualityRows, qErr := rq.ModelQualityBreakdown(ctx, offset)
	if qErr != nil {
		if !isMissingColumnError(qErr) && !isMissingTableError(qErr) {
			return nil, qErr
		}
		return qualityByModel, nil
	}
	defer func() { _ = qualityRows.Close() }()
	for qualityRows.Next() {
		var qModel string
		var avgGrade float64
		var gradeCount, escalationCount int64
		var avgModelLatency float64
		if err := qualityRows.Scan(&qModel, &avgGrade, &gradeCount, &escalationCount, &avgModelLatency); err != nil {
			return nil, err
		}
		qualityByModel[qModel] = map[string]any{
			"avg_quality_score": avgGrade,
			"graded_turns":      gradeCount,
			"escalation_count":  escalationCount,
			"avg_latency_ms":    avgModelLatency,
		}
	}
	if err := qualityRows.Err(); err != nil {
		return nil, err
	}
	return qualityByModel, nil
}

// aggregateEfficiencyModels folds the per-model rows and quality data into the
// response map and identifies the most expensive and most efficient models.
// Extracted from ReadEfficiency (~120-line cap).
func aggregateEfficiencyModels(models []map[string]any, qualityByModel map[string]map[string]any) (map[string]any, string, string) {
	modelsMap := make(map[string]any, len(models))
	var mostExpensiveModel, mostEfficientModel string
	var maxCost float64
	minCostPerTurn := -1.0
	for _, model := range models {
		name, _ := model["model"].(string)
		entry := map[string]any{
			"total_turns":        model["total_turns"],
			"cache_hit_rate":     model["cache_hit_rate"],
			"avg_output_tokens":  model["avg_output_tokens"],
			"avg_output_density": model["avg_output_density"],
			"cost":               model["cost"],
		}
		if quality, ok := qualityByModel[name]; ok {
			entry["quality"] = quality
		}
		modelsMap[name] = entry

		costObj, _ := model["cost"].(map[string]any)
		total, _ := costObj["total"].(float64)
		effectivePerTurn, _ := costObj["effective_per_turn"].(float64)
		if total > maxCost {
			maxCost = total
			mostExpensiveModel = name
		}
		if minCostPerTurn < 0 || effectivePerTurn < minCostPerTurn {
			minCostPerTurn = effectivePerTurn
			mostEfficientModel = name
		}
	}
	return modelsMap, mostExpensiveModel, mostEfficientModel
}
