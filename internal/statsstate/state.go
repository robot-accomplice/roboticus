package statsstate

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"roboticus/internal/db"
)

func ReadCosts(ctx context.Context, store *db.Store, limit int) (map[string]any, error) {
	if store == nil {
		return map[string]any{"costs": []map[string]any{}}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = 500
	}
	rows, err := db.NewRouteQueries(store).ListCostRows(ctx, limit)
	if err != nil {
		if isMissingTableError(err) {
			return map[string]any{"costs": []map[string]any{}}, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	costs := make([]map[string]any, 0)
	for rows.Next() {
		var id, model, provider, createdAt string
		var cost float64
		var tokensIn, tokensOut, cached, latencyMs int64
		if err := rows.Scan(&id, &model, &provider, &cost, &tokensIn, &tokensOut, &createdAt, &cached, &latencyMs); err != nil {
			return nil, err
		}
		costs = append(costs, map[string]any{
			"id":          id,
			"model":       model,
			"provider":    provider,
			"cost":        cost,
			"cost_source": InferCostSource(cost, tokensIn, tokensOut, cached == 1),
			"tokens_in":   tokensIn,
			"tokens_out":  tokensOut,
			"created_at":  createdAt,
			"cached":      cached == 1,
			"latency_ms":  latencyMs,
			"error":       nil,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"costs": costs}, nil
}

func ReadCacheStats(ctx context.Context, store *db.Store) (map[string]any, error) {
	if store == nil {
		return map[string]any{"cached_entries": int64(0), "hit_rate": 0.0}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	count, total, cached, err := db.NewRouteQueries(store).CacheStats(ctx)
	if err != nil {
		if isMissingTableError(err) {
			return map[string]any{"cached_entries": int64(0), "hit_rate": 0.0}, nil
		}
		return nil, err
	}

	hitRate := 0.0
	if total > 0 {
		hitRate = float64(cached) / float64(total)
	}
	return map[string]any{"cached_entries": count, "hit_rate": hitRate}, nil
}

func ReadTimeseries(ctx context.Context, store *db.Store, days int) (map[string]any, error) {
	if store == nil {
		return emptyTimeseries(), nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if days <= 0 {
		days = 7
	}
	rows, err := db.NewRouteQueries(store).CostTimeseries(ctx, days)
	if err != nil {
		if isMissingTableError(err) {
			return emptyTimeseries(), nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var buckets, requests, costs, tokens []any
	for rows.Next() {
		var bucket string
		var reqCount, tokCount int64
		var cost float64
		if err := rows.Scan(&bucket, &reqCount, &cost, &tokCount); err != nil {
			return nil, err
		}
		buckets = append(buckets, bucket)
		requests = append(requests, reqCount)
		costs = append(costs, cost)
		tokens = append(tokens, tokCount)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	empty := make([]any, len(buckets))
	for i := range empty {
		empty[i] = 0
	}
	return map[string]any{
		"labels": buckets,
		"series": map[string]any{
			"cost_per_hour":     costs,
			"tokens_per_hour":   tokens,
			"requests_per_hour": requests,
			"latency_p50_ms":    empty,
			"sessions_per_hour": empty,
			"cron_success_rate": empty,
		},
	}, nil
}

func ReadThrottleStats(ctx context.Context, store *db.Store, hours int) (map[string]any, error) {
	if store == nil {
		return emptyThrottle(hours), nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if hours <= 0 {
		hours = 24
	}
	offset := strconv.Itoa(-hours)
	rq := db.NewRouteQueries(store)

	totalEvents, err := rq.AbuseSummary(ctx, offset)
	if err != nil {
		if isMissingTableError(err) {
			return emptyThrottle(hours), nil
		}
		return nil, err
	}

	typeRows, err := rq.AbuseByType(ctx, offset)
	if err != nil {
		if isMissingTableError(err) {
			return emptyThrottle(hours), nil
		}
		return nil, err
	}
	defer func() { _ = typeRows.Close() }()
	byType := make([]map[string]any, 0)
	for typeRows.Next() {
		var sigType string
		var cnt int64
		var avgScore float64
		if err := typeRows.Scan(&sigType, &cnt, &avgScore); err != nil {
			return nil, err
		}
		byType = append(byType, map[string]any{
			"signal_type": sigType,
			"count":       cnt,
			"avg_score":   avgScore,
		})
	}
	if err := typeRows.Err(); err != nil {
		return nil, err
	}

	actorRows, err := rq.AbuseByActor(ctx, offset)
	if err != nil {
		if isMissingTableError(err) {
			return emptyThrottle(hours), nil
		}
		return nil, err
	}
	defer func() { _ = actorRows.Close() }()
	topActors := make([]map[string]any, 0)
	for actorRows.Next() {
		var actorID, action string
		var cnt int64
		var totalScore float64
		if err := actorRows.Scan(&actorID, &cnt, &totalScore, &action); err != nil {
			return nil, err
		}
		topActors = append(topActors, map[string]any{
			"actor_id":    actorID,
			"event_count": cnt,
			"total_score": totalScore,
			"last_action": action,
		})
	}
	if err := actorRows.Err(); err != nil {
		return nil, err
	}

	slowdownCount, quarantineCount, err := rq.RateLimitCurrent(ctx)
	if err != nil {
		if isMissingTableError(err) {
			return emptyThrottle(hours), nil
		}
		return nil, err
	}

	return map[string]any{
		"period_hours":       hours,
		"total_events":       totalEvents,
		"by_signal_type":     byType,
		"top_actors":         topActors,
		"active_slowdowns":   slowdownCount,
		"active_quarantines": quarantineCount,
	}, nil
}

func ReadTransactions(ctx context.Context, store *db.Store, limit int) (map[string]any, error) {
	if store == nil {
		return map[string]any{"transactions": []map[string]any{}}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := db.NewRouteQueries(store).ListFinancialTransactions(ctx, limit)
	if err != nil {
		if isMissingTableError(err) {
			return map[string]any{"transactions": []map[string]any{}}, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	txns := make([]map[string]any, 0)
	for rows.Next() {
		var id, txType, currency, createdAt string
		var amount float64
		var counterparty, txHash *string
		if err := rows.Scan(&id, &txType, &amount, &currency, &counterparty, &txHash, &createdAt); err != nil {
			return nil, err
		}
		txn := map[string]any{
			"id": id, "tx_type": txType, "amount": amount,
			"currency": currency, "created_at": createdAt,
		}
		if counterparty != nil {
			txn["counterparty"] = *counterparty
		}
		if txHash != nil {
			txn["tx_hash"] = *txHash
		}
		txns = append(txns, txn)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"transactions": txns}, nil
}

func ReadModelSelections(ctx context.Context, store *db.Store, limit int) (map[string]any, error) {
	if store == nil {
		return map[string]any{"events": []map[string]any{}}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = 50
	}
	rows, err := db.NewRouteQueries(store).ListModelSelectionEvents(ctx, limit)
	if err != nil {
		if isMissingTableError(err) {
			return map[string]any{"events": []map[string]any{}}, nil
		}
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	events := make([]map[string]any, 0)
	for rows.Next() {
		var id, turnID, sessionID, model, strategy, createdAt string
		var complexity, candidatesJSON *string
		if err := rows.Scan(&id, &turnID, &sessionID, &model, &strategy, &complexity, &candidatesJSON, &createdAt); err != nil {
			return nil, err
		}
		event := map[string]any{
			"id":             id,
			"turn_id":        turnID,
			"session_id":     sessionID,
			"selected_model": model,
			"strategy":       strategy,
			"created_at":     createdAt,
		}
		if complexity != nil {
			event["complexity"] = *complexity
		}
		if candidatesJSON != nil {
			var candidates any
			if json.Unmarshal([]byte(*candidatesJSON), &candidates) == nil {
				event["candidates"] = candidates
			}
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"events": events}, nil
}

func ReadExerciseRuns(ctx context.Context, store *db.Store, limit int) map[string]any {
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = 20
	}
	return map[string]any{
		"runs": db.ListBaselineRuns(ctx, store, limit),
	}
}

func ReadExerciseScorecard(ctx context.Context, store *db.Store) map[string]any {
	if ctx == nil {
		ctx = context.Background()
	}
	entries := db.ExerciseScorecard(ctx, store)
	if entries == nil {
		entries = []db.ExerciseScorecardEntry{}
	}
	return map[string]any{
		"entries": entries,
	}
}

func ReadRecommendations(ctx context.Context, store *db.Store, period string) (map[string]any, error) {
	if store == nil {
		return emptyRecommendations(period), nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	hours := parsePeriodHours(period, 24)
	requests, cachedCount, totalTokens, totalCost, avgLatency, err := db.NewRouteQueries(store).RecommendationMetrics(ctx, strconv.Itoa(-hours))
	if err != nil {
		if isMissingTableError(err) {
			return emptyRecommendations(period), nil
		}
		return nil, err
	}

	recommendations := make([]map[string]any, 0)
	cacheRate := 0.0
	if requests > 0 {
		cacheRate = float64(cachedCount) / float64(requests) * 100.0
	}
	if requests == 0 {
		recommendations = append(recommendations, recommendation("observability", "low",
			"No inference traffic recorded in the selected period; gather more traffic before tuning routing or cache settings.",
			"Run representative inference traffic or a targeted model exercise before changing tuning controls.", nil))
	} else {
		if cacheRate < 20 {
			recommendations = append(recommendations, recommendation("cache", "medium",
				"Cache hit rate is low; review prompt normalization and cache TTLs to improve reuse.",
				"Enable semantic caching only if responses are safe to reuse, then re-check cache hit rate after new traffic.", cacheRate))
		}
		if avgLatency > 1500 {
			recommendations = append(recommendations, recommendation("latency", "high",
				"Average latency is elevated; investigate provider health, fallback churn, and routing thresholds.",
				"Inspect provider health and routing diagnostics before lowering model quality or tightening timeouts.", avgLatency))
		}
		if totalCost/float64(requests) > 0.02 {
			recommendations = append(recommendations, recommendation("cost", "medium",
				"Average cost per request is high; audit routed model choices and fallback usage.",
				"Compare recent routed models against task complexity and move cheap models earlier only where quality remains acceptable.", totalCost/float64(requests)))
		}
		if float64(totalTokens)/float64(requests) > 4000 {
			recommendations = append(recommendations, recommendation("context", "medium",
				"Average token volume is high; trim context windows or increase pruning for long-running sessions.",
				"Review context-budget settings and memory retrieval volume for high-token turns before reducing model capability.", float64(totalTokens)/float64(requests)))
		}
	}

	return map[string]any{
		"recommendations": recommendations,
		"count":           len(recommendations),
		"period":          period,
		"profile": map[string]any{
			"total_turns":    requests,
			"total_cost":     totalCost,
			"cache_hit_rate": cacheRate,
		},
	}, nil
}

func GenerateRecommendationAnalysis(ctx context.Context, store *db.Store, period string) (map[string]any, error) {
	payload, err := ReadRecommendations(ctx, store, period)
	if err != nil {
		return nil, err
	}
	recs := recommendationsAsAny(payload["recommendations"])
	payload["analysis_generated_at"] = time.Now().UTC().Format(time.RFC3339)
	payload["message"] = "Deep analysis generated from current prompt-performance metrics."
	payload["actions"] = recommendationActions(recs)
	payload["summary"] = map[string]any{
		"recommendation_count": len(recs),
		"period":               period,
	}
	return payload, nil
}

func recommendationsAsAny(value any) []any {
	switch typed := value.(type) {
	case []any:
		return typed
	case []map[string]any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, item)
		}
		return out
	default:
		return nil
	}
}

func recommendationActions(recs []any) []string {
	actions := make([]string, 0, len(recs))
	for _, item := range recs {
		rec, ok := item.(map[string]any)
		if !ok {
			continue
		}
		action, _ := rec["action"].(string)
		if strings.TrimSpace(action) != "" {
			actions = append(actions, action)
		}
	}
	return actions
}

func emptyTimeseries() map[string]any {
	return map[string]any{
		"labels": []any{},
		"series": map[string]any{
			"cost_per_hour":     []any{},
			"tokens_per_hour":   []any{},
			"requests_per_hour": []any{},
			"latency_p50_ms":    []any{},
			"sessions_per_hour": []any{},
			"cron_success_rate": []any{},
		},
	}
}

func emptyThrottle(hours int) map[string]any {
	if hours <= 0 {
		hours = 24
	}
	return map[string]any{
		"period_hours":       hours,
		"total_events":       int64(0),
		"by_signal_type":     []map[string]any{},
		"top_actors":         []map[string]any{},
		"active_slowdowns":   int64(0),
		"active_quarantines": int64(0),
	}
}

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

	modelRows, err := rq.ModelCostBreakdown(ctx, offset)
	if err != nil {
		if isMissingTableError(err) {
			return emptyEfficiency(period), nil
		}
		return nil, err
	}
	defer func() { _ = modelRows.Close() }()

	models := make([]map[string]any, 0)
	for modelRows.Next() {
		var model string
		var cnt, tokIn, tokOut int64
		var cost float64
		if err := modelRows.Scan(&model, &cnt, &cost, &tokIn, &tokOut); err != nil {
			return nil, err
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
		return nil, err
	}

	qualityByModel := map[string]map[string]any{}
	qualityRows, qErr := rq.ModelQualityBreakdown(ctx, offset)
	if qErr != nil {
		if !isMissingColumnError(qErr) && !isMissingTableError(qErr) {
			return nil, qErr
		}
	} else {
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
	}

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

func InferCostSource(cost float64, tokensIn, tokensOut int64, cached bool) string {
	if cached {
		return "cached"
	}
	if cost == 0 && tokensIn == 0 && tokensOut == 0 {
		return "unknown"
	}
	if cost == 0 {
		return "zero_or_unpriced"
	}
	return "estimated"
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

func emptyRecommendations(period string) map[string]any {
	recs := []map[string]any{
		recommendation("observability", "low",
			"No inference traffic recorded in the selected period; gather more traffic before tuning routing or cache settings.",
			"Run representative inference traffic or a targeted model exercise before changing tuning controls.", nil),
	}
	return map[string]any{
		"recommendations": recs,
		"count":           len(recs),
		"period":          period,
		"profile": map[string]any{
			"total_turns":    int64(0),
			"total_cost":     0.0,
			"cache_hit_rate": 0.0,
		},
	}
}

func recommendation(category, priority, message, action string, value any) map[string]any {
	displayPriority := priority
	if len(displayPriority) > 0 {
		displayPriority = strings.ToUpper(displayPriority[:1]) + displayPriority[1:]
	}
	rec := map[string]any{
		"title":            message,
		"category":         category,
		"priority":         displayPriority,
		"explanation":      message,
		"action":           action,
		"estimated_impact": map[string]any{},
	}
	if value != nil {
		rec["value"] = value
	}
	return rec
}

func parsePeriodHours(period string, fallback int) int {
	period = strings.TrimSpace(strings.ToLower(period))
	if period == "" {
		return fallback
	}
	if strings.HasSuffix(period, "h") {
		if v, err := strconv.Atoi(strings.TrimSuffix(period, "h")); err == nil && v > 0 {
			return v
		}
	}
	if strings.HasSuffix(period, "d") {
		if v, err := strconv.Atoi(strings.TrimSuffix(period, "d")); err == nil && v > 0 {
			return v * 24
		}
	}
	if v, err := strconv.Atoi(period); err == nil && v > 0 {
		return v
	}
	return fallback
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

func isMissingTableError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table")
}

func isMissingColumnError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such column")
}
