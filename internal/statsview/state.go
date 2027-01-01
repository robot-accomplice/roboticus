package statsview

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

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
	bySource := make(map[string]float64)
	byJob := make(map[string]float64)
	for rows.Next() {
		var id, model, provider, createdAt, source, jobID string
		var cost float64
		var tokensIn, tokensOut, cached, latencyMs int64
		if err := rows.Scan(&id, &model, &provider, &cost, &tokensIn, &tokensOut, &createdAt, &cached, &latencyMs, &source, &jobID); err != nil {
			return nil, err
		}
		if source == "" {
			source = "interactive"
		}
		bySource[source] += cost
		if jobID != "" {
			byJob[jobID] += cost
		}
		row := map[string]any{
			"id":          id,
			"model":       model,
			"provider":    provider,
			"cost":        cost,
			"cost_source": InferCostSource(cost, tokensIn, tokensOut, cached == 1),
			"source":      source,
			"tokens_in":   tokensIn,
			"tokens_out":  tokensOut,
			"created_at":  createdAt,
			"cached":      cached == 1,
			"latency_ms":  latencyMs,
			"error":       nil,
		}
		if jobID != "" {
			row["job_id"] = jobID
		}
		costs = append(costs, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{
		"costs":     costs,
		"by_source": bySource,
		"by_job":    byJob,
	}, nil
}

func ReadCacheStats(ctx context.Context, store *db.Store) (map[string]any, error) {
	// The semantic response cache was removed in v1.1.1 (answers are never
	// replayed). The stats shape is kept for dashboard wire compatibility and
	// truthfully reports zero; removing the panel + wire key is a frontend
	// contract change deferred to the next minor (roboticus-site + web UI ship
	// together).
	return map[string]any{"cached_entries": int64(0), "hit_rate": 0.0}, nil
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

func isMissingTableError(err error) bool {
	return db.IsMissingTable(err)
}
