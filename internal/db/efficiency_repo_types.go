// Code organization: part of package db, split from efficiency_repo.go (~500-line cap).
//
// Data-model types for per-model efficiency analytics and user-profile building.
package db

// ── Structs ─────────────────────────────────────────────────────────────

// AttributionDetail breaks down cost by component.
type AttributionDetail struct {
	Tokens int64   `json:"tokens"`
	Cost   float64 `json:"cost"`
	Pct    float64 `json:"pct"`
}

// CostAttribution attributes cost to system prompt, memories, and history.
type CostAttribution struct {
	SystemPrompt AttributionDetail `json:"system_prompt"`
	Memories     AttributionDetail `json:"memories"`
	History      AttributionDetail `json:"history"`
}

// CostMetrics captures cost breakdown for a model.
type CostMetrics struct {
	Total            float64         `json:"total"`
	PerOutputToken   float64         `json:"per_output_token"`
	EffectivePerTurn float64         `json:"effective_per_turn"`
	CacheSavings     float64         `json:"cache_savings"`
	CumulativeTrend  string          `json:"cumulative_trend"`
	Attribution      CostAttribution `json:"attribution"`
	WastedBudgetCost float64         `json:"wasted_budget_cost"`
}

// TrendMetrics tracks trend direction for key metrics.
type TrendMetrics struct {
	OutputDensity string `json:"output_density"`
	CostPerTurn   string `json:"cost_per_turn"`
	CacheHitRate  string `json:"cache_hit_rate"`
}

// MemoryImpact compares quality with and without memory.
type MemoryImpact struct {
	WithMemory    float64 `json:"with_memory"`
	WithoutMemory float64 `json:"without_memory"`
}

// QualityMetrics captures quality assessment for a model.
type QualityMetrics struct {
	AvgGrade            float64            `json:"avg_grade"`
	GradeCount          int64              `json:"grade_count"`
	GradeCoverage       float64            `json:"grade_coverage"`
	CostPerQualityPoint float64            `json:"cost_per_quality_point"`
	ByComplexity        map[string]float64 `json:"by_complexity"`
	MemoryImpact        MemoryImpact       `json:"memory_impact"`
	Trend               string             `json:"trend"`
}

// ModelEfficiency aggregates efficiency metrics for a single model.
type ModelEfficiency struct {
	Model                string          `json:"model"`
	TotalTurns           int64           `json:"total_turns"`
	LastInvokedAt        string          `json:"last_invoked_at,omitempty"`
	SuccessCount         int64           `json:"success_count"`
	ErrorCount           int64           `json:"error_count"`
	AvgOutputDensity     float64         `json:"avg_output_density"`
	AvgBudgetUtilization float64         `json:"avg_budget_utilization"`
	AvgMemoryROI         float64         `json:"avg_memory_roi"`
	AvgSystemPromptWt    float64         `json:"avg_system_prompt_weight"`
	CacheHitRate         float64         `json:"cache_hit_rate"`
	ContextPressureRate  float64         `json:"context_pressure_rate"`
	Cost                 CostMetrics     `json:"cost"`
	Trend                TrendMetrics    `json:"trend"`
	Quality              *QualityMetrics `json:"quality,omitempty"`
}

// TimeSeriesPoint is a single data point in the efficiency time series.
type TimeSeriesPoint struct {
	Bucket            string  `json:"bucket"`
	Model             string  `json:"model"`
	OutputDensity     float64 `json:"output_density"`
	Cost              float64 `json:"cost"`
	Turns             int64   `json:"turns"`
	BudgetUtilization float64 `json:"budget_utilization"`
	CachedCount       int64   `json:"cached_count"`
}

// EfficiencyTotals aggregates across all models.
type EfficiencyTotals struct {
	TotalCost          float64 `json:"total_cost"`
	TotalCacheSavings  float64 `json:"total_cache_savings"`
	TotalTurns         int64   `json:"total_turns"`
	MostExpensiveModel string  `json:"most_expensive_model,omitempty"`
	MostEfficientModel string  `json:"most_efficient_model,omitempty"`
	BiggestCostDriver  string  `json:"biggest_cost_driver"`
}

// EfficiencyReport is the full efficiency analysis result.
type EfficiencyReport struct {
	Period     string                     `json:"period"`
	Models     map[string]ModelEfficiency `json:"models"`
	TimeSeries []TimeSeriesPoint          `json:"time_series"`
	Totals     EfficiencyTotals           `json:"totals"`
}

// RecommendationModelStats captures per-model stats for user profile.
type RecommendationModelStats struct {
	Turns            int64    `json:"turns"`
	AvgCost          float64  `json:"avg_cost"`
	AvgQuality       *float64 `json:"avg_quality,omitempty"`
	CacheHitRate     float64  `json:"cache_hit_rate"`
	AvgOutputDensity float64  `json:"avg_output_density"`
}

// RecommendationUserProfile aggregates user behavior across sessions.
type RecommendationUserProfile struct {
	TotalSessions       int64                               `json:"total_sessions"`
	TotalTurns          int64                               `json:"total_turns"`
	TotalCost           float64                             `json:"total_cost"`
	AvgQuality          *float64                            `json:"avg_quality,omitempty"`
	GradeCoverage       float64                             `json:"grade_coverage"`
	ModelsUsed          []string                            `json:"models_used"`
	ModelStats          map[string]RecommendationModelStats `json:"model_stats"`
	AvgSessionLength    float64                             `json:"avg_session_length"`
	AvgTokensPerTurn    float64                             `json:"avg_tokens_per_turn"`
	ToolSuccessRate     float64                             `json:"tool_success_rate"`
	CacheHitRate        float64                             `json:"cache_hit_rate"`
	MemoryRetrievalRate float64                             `json:"memory_retrieval_rate"`
}
