// Code organization: part of package statsview, split from state.go (~500-line cap).
package statsview

import (
	"context"
	"strconv"
	"strings"
	"time"

	"roboticus/internal/db"
	"roboticus/internal/textutil"
)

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
		displayPriority = textutil.UpperFirst(displayPriority)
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
