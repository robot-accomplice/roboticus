package tracestate

import (
	"context"
	"math"
	"sort"
	"strings"

	"roboticus/internal/db"
)

const (
	frameworkOutlierMinTotalMs  int64   = 5000
	frameworkOutlierMinSharePct float64 = 25.0
)

// TurnDiagnosticsStatsReport is the typed, content-free attribution aggregate
// returned by TurnDiagnosticsStats (KOP-210).
type TurnDiagnosticsStatsReport struct {
	RouteFamily       string                      `json:"route_family"`
	Artifact          string                      `json:"artifact"`
	ContentFree       bool                        `json:"content_free"`
	Window            string                      `json:"window"`
	TotalTurns        int                         `json:"total_turns"`
	Percentiles       TurnPercentilesSet          `json:"percentiles"`
	ByChannel         map[string]TurnSliceSummary `json:"by_channel"`
	ByModel           map[string]TurnSliceSummary `json:"by_model"`
	ByStatus          map[string]int              `json:"by_status"`
	FrameworkOutliers []TurnFrameworkOutlier      `json:"framework_outliers"`
}

// TurnPercentilesSet groups latency percentiles by attribution bucket.
type TurnPercentilesSet struct {
	TotalMs          TurnPercentiles `json:"total_ms"`
	InferenceMs      TurnPercentiles `json:"inference_ms"`
	ToolMs           TurnPercentiles `json:"tool_ms"`
	FrameworkStageMs TurnPercentiles `json:"framework_stage_ms"`
	ResidualMs       TurnPercentiles `json:"residual_ms"`
}

// TurnPercentiles holds p50/p90/p95/p99/avg/max latency values in milliseconds.
type TurnPercentiles struct {
	P50 int64 `json:"p50"`
	P90 int64 `json:"p90"`
	P95 int64 `json:"p95"`
	P99 int64 `json:"p99"`
	Avg int64 `json:"avg"`
	Max int64 `json:"max"`
}

// TurnSliceSummary aggregates latency metrics for one channel or model slice.
type TurnSliceSummary struct {
	Turns                int     `json:"turns"`
	P50TotalMs           int64   `json:"p50_total_ms"`
	P95TotalMs           int64   `json:"p95_total_ms"`
	P50InferenceMs       int64   `json:"p50_inference_ms"`
	AvgFrameworkSharePct float64 `json:"avg_framework_share_pct"`
}

// TurnFrameworkOutlier identifies a turn with high framework/residual share.
type TurnFrameworkOutlier struct {
	Channel           string  `json:"channel"`
	Model             string  `json:"model"`
	Status            string  `json:"status"`
	TotalMs           int64   `json:"total_ms"`
	FrameworkStageMs  int64   `json:"framework_stage_ms"`
	ResidualMs        int64   `json:"residual_ms"`
	FrameworkSharePct float64 `json:"framework_share_pct"`
}

// TurnDiagnosticsStats aggregates reconciled turn_diagnostics attribution rows
// into percentiles, slices (by_channel, by_model, by_status), and framework
// overhead outliers (KOP-210). The output is strictly content-free: it carries
// no user prompts, assistant answers, or narrative strings.
func TurnDiagnosticsStats(ctx context.Context, store *db.Store, window string) (TurnDiagnosticsStatsReport, error) {
	label, sqlOffset := normalizeTurnStatsWindow(window)
	rows, err := db.NewRouteQueries(store).ListTurnDiagnosticsAttribution(ctx, sqlOffset)
	if err != nil {
		return TurnDiagnosticsStatsReport{}, err
	}

	totalMs := make([]int64, 0, len(rows))
	inferenceMs := make([]int64, 0, len(rows))
	toolMs := make([]int64, 0, len(rows))
	frameworkMs := make([]int64, 0, len(rows))
	residualMs := make([]int64, 0, len(rows))

	byChannel := make(map[string][]db.TurnAttributionRow)
	byModel := make(map[string][]db.TurnAttributionRow)
	byStatus := make(map[string]int)
	outliers := make([]TurnFrameworkOutlier, 0)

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
				outliers = append(outliers, TurnFrameworkOutlier{
					Channel:           ch,
					Model:             model,
					Status:            status,
					TotalMs:           r.TotalMs,
					FrameworkStageMs:  r.FrameworkStageMs,
					ResidualMs:        r.ResidualMs,
					FrameworkSharePct: math.Round(sharePct*10) / 10,
				})
			}
		}
	}

	return TurnDiagnosticsStatsReport{
		RouteFamily: "observability_turns",
		Artifact:    "turn_diagnostics_stats",
		ContentFree: true,
		Window:      label,
		TotalTurns:  len(rows),
		Percentiles: TurnPercentilesSet{
			TotalMs:          computePercentiles(totalMs),
			InferenceMs:      computePercentiles(inferenceMs),
			ToolMs:           computePercentiles(toolMs),
			FrameworkStageMs: computePercentiles(frameworkMs),
			ResidualMs:       computePercentiles(residualMs),
		},
		ByChannel:         summarizeTurnSlices(byChannel),
		ByModel:           summarizeTurnSlices(byModel),
		ByStatus:          byStatus,
		FrameworkOutliers: outliers,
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

func computePercentiles(values []int64) TurnPercentiles {
	if len(values) == 0 {
		return TurnPercentiles{}
	}
	sorted := append([]int64(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	var sum int64
	for _, v := range sorted {
		sum += v
	}
	return TurnPercentiles{
		P50: percentileAt(sorted, 0.50),
		P90: percentileAt(sorted, 0.90),
		P95: percentileAt(sorted, 0.95),
		P99: percentileAt(sorted, 0.99),
		Avg: sum / int64(len(sorted)),
		Max: sorted[len(sorted)-1],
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

func summarizeTurnSlices(groups map[string][]db.TurnAttributionRow) map[string]TurnSliceSummary {
	out := make(map[string]TurnSliceSummary, len(groups))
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
		out[key] = TurnSliceSummary{
			Turns:                len(items),
			P50TotalMs:           totalPct.P50,
			P95TotalMs:           totalPct.P95,
			P50InferenceMs:       infPct.P50,
			AvgFrameworkSharePct: avgShare,
		}
	}
	return out
}
