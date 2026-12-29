package db

import (
	"context"
	"database/sql"
)

// --- Inference Costs ---

// --- Stats ---

// --- Stats / Costs ---

// ListCostRows returns recent inference cost rows for the dashboard.
func (rq *RouteQueries) ListCostRows(ctx context.Context, limit int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT id, model, provider, cost, tokens_in, tokens_out, created_at, cached, COALESCE(latency_ms, 0),
		        COALESCE(source, 'interactive'), COALESCE(job_id, '')
		 FROM inference_costs ORDER BY created_at DESC LIMIT ?`, limit)
}

// DailyBackgroundInferenceSpend returns today's total inference spend in USD attributed
// to background sources (cron, subagent, and agency) (KOP-320, KOP-50).
func (rq *RouteQueries) DailyBackgroundInferenceSpend(ctx context.Context) (float64, error) {
	var total float64
	err := rq.q.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(cost), 0) FROM inference_costs
		 WHERE date(created_at) = date('now')
		   AND COALESCE(source, 'interactive') IN ('cron', 'subagent', 'agency', 'background')`,
	).Scan(&total)
	return total, err
}

// AgencyCloudSpendSince returns total paid-cloud tokens and USD spend attributed
// to autonomous agency turns within the last windowHours hours (KOP-50).
func (rq *RouteQueries) AgencyCloudSpendSince(ctx context.Context, windowHours int) (tokens int64, costUSD float64, err error) {
	err = rq.q.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(tokens_in + tokens_out), 0), COALESCE(SUM(cost), 0)
		 FROM inference_costs
		 WHERE created_at >= datetime('now', ? || ' hours')
		   AND COALESCE(source, 'interactive') = 'agency'
		   AND COALESCE(tier, '') != 'local'`,
		-windowHours,
	).Scan(&tokens, &costUSD)
	return tokens, costUSD, err
}

// ListFinancialTransactions returns recent financial transactions.
func (rq *RouteQueries) ListFinancialTransactions(ctx context.Context, limit int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT id, tx_type, amount, currency, counterparty, tx_hash, created_at
		 FROM transactions ORDER BY created_at DESC LIMIT ?`, limit)
}

// EfficiencyMetrics returns aggregate inference metrics for a time window.
func (rq *RouteQueries) EfficiencyMetrics(ctx context.Context, offset string) (totalTokens, count, cachedCount int64, totalCost, avgLatency float64, err error) {
	err = rq.q.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(tokens_in + tokens_out), 0),
		        COALESCE(SUM(cost), 0),
		        COALESCE(AVG(latency_ms), 0),
		        COUNT(*),
		        COALESCE(SUM(CASE WHEN cached = 1 THEN 1 ELSE 0 END), 0)
		 FROM inference_costs
		 WHERE created_at >= datetime('now', ? || ' hours')`, offset).
		Scan(&totalTokens, &totalCost, &avgLatency, &count, &cachedCount)
	return
}

// ModelCostBreakdown returns per-model cost breakdown for a time window.
func (rq *RouteQueries) ModelCostBreakdown(ctx context.Context, offset string) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT CASE WHEN model NOT LIKE '%/%' AND provider != '' THEN provider || '/' || model ELSE model END AS model,
		 COUNT(*), COALESCE(SUM(cost), 0), COALESCE(SUM(tokens_in), 0), COALESCE(SUM(tokens_out), 0)
		 FROM inference_costs
		 WHERE created_at >= datetime('now', ? || ' hours')
		 GROUP BY 1 ORDER BY COUNT(*) DESC`, offset)
}

// ModelQualityBreakdown returns per-model quality/efficacy aggregates.
func (rq *RouteQueries) ModelQualityBreakdown(ctx context.Context, offset string) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT CASE WHEN model NOT LIKE '%/%' AND provider != '' THEN provider || '/' || model ELSE model END AS model,
		        COALESCE(AVG(quality_score), 0),
		        SUM(CASE WHEN quality_score IS NOT NULL THEN 1 ELSE 0 END),
		        SUM(CASE WHEN escalation = 1 THEN 1 ELSE 0 END),
		        COALESCE(AVG(latency_ms), 0)
		 FROM inference_costs
		 WHERE created_at >= datetime('now', ? || ' hours')
		 GROUP BY 1`, offset)
}

// ListModelSelectionEvents returns recent model selection events with candidates.
func (rq *RouteQueries) ListModelSelectionEvents(ctx context.Context, limit int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT id, turn_id, session_id, selected_model, strategy, complexity, candidates_json, created_at
		 FROM model_selection_events ORDER BY created_at DESC LIMIT ?`, limit)
}

// RecommendationMetrics returns aggregate metrics for generating recommendations.
func (rq *RouteQueries) RecommendationMetrics(ctx context.Context, offset string) (requests, cachedCount, totalTokens int64, totalCost, avgLatency float64, err error) {
	err = rq.q.QueryRowContext(ctx,
		`SELECT COUNT(*),
		        COALESCE(SUM(cost), 0),
		        COALESCE(AVG(latency_ms), 0),
		        COALESCE(SUM(CASE WHEN cached = 1 THEN 1 ELSE 0 END), 0),
		        COALESCE(SUM(tokens_in + tokens_out), 0)
		 FROM inference_costs
		 WHERE created_at >= datetime('now', ? || ' hours')`, offset).
		Scan(&requests, &totalCost, &avgLatency, &cachedCount, &totalTokens)
	return
}

// CostTimeseries returns hourly cost/token/request buckets.
func (rq *RouteQueries) CostTimeseries(ctx context.Context, days int) (*sql.Rows, error) {
	return rq.q.QueryContext(ctx,
		`SELECT strftime('%Y-%m-%dT%H:00:00', created_at) as bucket,
		        COUNT(*) as requests, COALESCE(SUM(cost), 0) as cost,
		        COALESCE(SUM(tokens_in + tokens_out), 0) as tokens
		 FROM inference_costs
		 WHERE created_at >= datetime('now', ? || ' days')
		 GROUP BY bucket ORDER BY bucket`, -days)
}
