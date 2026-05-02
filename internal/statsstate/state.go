package statsstate

import (
	"context"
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

func isMissingTableError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table")
}
