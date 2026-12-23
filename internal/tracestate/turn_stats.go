package tracestate

import (
	"context"
	"math"
	"sort"
	"strings"

	"kopos/internal/db"
)

const (
	frameworkOutlierMinTotalMs  int64   = 5000
	frameworkOutlierMinSharePct float64 = 25.0
)

// TurnDiagnosticsStats aggregates reconciled turn_diagnostics attribution rows
// into percentiles, slices (by_channel, by_model, by_status), and framework
// overhead outliers (KOP-210). The output is strictly content-free: it carries
// no user prompts, assistant answers, or narrative strings.
func TurnDiagnosticsStats(ctx context.Context, store *db.Store, window string) (map[string]any, error) {
	label, sqlOffset := normalizeTurnStatsWindow(window)
	rows, err := db.NewRouteQueries(store).ListTurnDiagnosticsAttribution(ctx, sqlOffset)
	if err != nil {
		return nil, err
	}

	totalMs := make([]int64, 0, len(rows))
	inferenceMs := make([]int64, 0, len(rows))
	toolMs := make([]int64, 0, len(rows))
	frameworkMs := make([]int64, 0, len(rows))
	residualMs := make([]int64, 0, len(rows))

	byChannel := make(map[string][]db.TurnAttributionRow)
	byModel := make(map[string][]db.TurnAttributionRow)
	byStatus := make(map[string]int)
	var outliers []map[string]any

	for _, r := range rows {
		totalMs = append(totalMs, r.TotalMs)
		inferenceMs = append(inferenceMs, r.InferenceMs)
		toolMs = append(toolMs, r.ToolMs)
		frameworkMs = append(frameworkMs, r.FrameworkStageMs)
		residualMs = append(residualMs, r.ResidualMs)

		ch := nonEmptyLabel(r.Channel, "unknown")
		model := nonEmptyLabel(r.FinalModel, "unknown")
		status := nonEmptyLabel(r.Status, "unknown")
		byChannel[ch] = append(byChannel[ch], r)
		byModel[model] = append(byModel[model], r)
		byStatus[status]++

		if r.TotalMs >= frameworkOutlierMinTotalMs {
			overhead := r.FrameworkStageMs + maxInt64(0, r.ResidualMs)
			sharePct := (float64(overhead) / float64(r.TotalMs)) * 100.0
			if sharePct >= frameworkOutlierMinSharePct {
				outliers = append(outliers, map[string]any{
					"channel":             ch,
					"model":               model,
					"status":              status,
					"total_ms":            r.TotalMs,
					"framework_stage_ms":  r.FrameworkStageMs,
					"residual_ms":         r.ResidualMs,
					"framework_share_pct": math.Round(sharePct*10) / 10,
				})
			}
		}
	}

	if outliers == nil {
		outliers = []map[string]any{}
	}

	return map[string]any{
		"route_family": "observability_turns",
		"artifact":     "turn_diagnostics_stats",
		"content_free": true,
		"window":       label,
		"total_turns":  len(rows),
		"percentiles": map[string]any{
			"total_ms":           computePercentiles(totalMs),
			"inference_ms":       computePercentiles(inferenceMs),
			"tool_ms":            computePercentiles(toolMs),
			"framework_stage_ms": computePercentiles(frameworkMs),
			"residual_ms":        computePercentiles(residualMs),
		},
		"by_channel":         summarizeTurnSlices(byChannel),
		"by_model":           summarizeTurnSlices(byModel),
		"by_status":          byStatus,
		"framework_outliers": outliers,
	}, nil
}

func normalizeTurnStatsWindow(window string) (label, sqlOffset string) {
	switch strings.ToLower(strings.TrimSpace(window)) {
	case "24h", "1d":
		return "24h", "-24 hours"
	case "30d":
		return "30d", "-30 days"
	case "all":
		return "all", ""
	default:
		return "7d", "-7 days"
	}
}

func nonEmptyLabel(v, fallback string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return fallback
	}
	return v
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func computePercentiles(values []int64) map[string]any {
	if len(values) == 0 {
		return map[string]any{"p50": int64(0), "p90": int64(0), "p95": int64(0), "p99": int64(0), "avg": int64(0), "max": int64(0)}
	}
	sorted := append([]int64(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	var sum int64
	for _, v := range sorted {
		sum += v
	}
	return map[string]any{
		"p50": percentileAt(sorted, 0.50),
		"p90": percentileAt(sorted, 0.90),
		"p95": percentileAt(sorted, 0.95),
		"p99": percentileAt(sorted, 0.99),
		"avg": sum / int64(len(sorted)),
		"max": sorted[len(sorted)-1],
	}
}

func percentileAt(sorted []int64, p float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func summarizeTurnSlices(groups map[string][]db.TurnAttributionRow) map[string]any {
	out := make(map[string]any, len(groups))
	for key, items := range groups {
		totals := make([]int64, 0, len(items))
		infs := make([]int64, 0, len(items))
		var shareSum float64
		var shareCount int
		for _, r := range items {
			totals = append(totals, r.TotalMs)
			infs = append(infs, r.InferenceMs)
			if r.TotalMs > 0 {
				overhead := r.FrameworkStageMs + maxInt64(0, r.ResidualMs)
				shareSum += (float64(overhead) / float64(r.TotalMs)) * 100.0
				shareCount++
			}
		}
		avgShare := 0.0
		if shareCount > 0 {
			avgShare = math.Round((shareSum/float64(shareCount))*10) / 10
		}
		totalPct := computePercentiles(totals)
		infPct := computePercentiles(infs)
		out[key] = map[string]any{
			"turns":                   len(items),
			"p50_total_ms":            totalPct["p50"],
			"p95_total_ms":            totalPct["p95"],
			"p50_inference_ms":        infPct["p50"],
			"avg_framework_share_pct": avgShare,
		}
	}
	return out
}
