package turnstate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
)

var ErrNotFound = errors.New("turn not found")

type AnalysisResult struct {
	TurnID          string           `json:"turn_id"`
	Status          string           `json:"status"`
	HeuristicTips   []pipeline.Tip   `json:"heuristic_tips"`
	Analysis        string           `json:"analysis"`
	Summary         string           `json:"summary"`
	Recommendations []map[string]any `json:"recommendations"`
	AnalysisModel   string           `json:"analysis_model"`
	TokensIn        int64            `json:"tokens_in"`
	TokensOut       int64            `json:"tokens_out"`
	Cost            float64          `json:"cost"`
}

func Detail(ctx context.Context, store *db.Store, turnID string) (map[string]any, error) {
	if store == nil {
		return nil, errors.New("turn database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	turnID = strings.TrimSpace(turnID)
	if turnID == "" {
		return nil, ErrNotFound
	}

	rq := db.NewRouteQueries(store)
	var model string
	var tokIn, tokOut int64
	var cost float64
	if err := rq.GetTurnForAnalysis(ctx, turnID).Scan(&model, &tokIn, &tokOut, &cost); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}

	return map[string]any{
		"turn_id":         turnID,
		"context":         readContext(ctx, store, rq, turnID, model),
		"tools":           map[string]any{"tool_calls": readTools(ctx, rq, turnID)},
		"tips":            map[string]any{"tips": buildTokenTips(tokIn, tokOut)},
		"model_selection": readModelSelection(ctx, rq, turnID),
	}, nil
}

func Context(ctx context.Context, store *db.Store, turnID string) (map[string]any, error) {
	if store == nil {
		return nil, errors.New("turn database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	turnID = strings.TrimSpace(turnID)
	if turnID == "" {
		return nil, ErrNotFound
	}
	rq := db.NewRouteQueries(store)
	row := rq.GetTurnContext(ctx, turnID)
	var complexity, model string
	var budget int64
	var sysTokens, memTokens, histTokens, histDepth *int64
	if err := row.Scan(&complexity, &budget, &sysTokens, &memTokens, &histTokens, &histDepth, &model); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			fallbackModel := ""
			var tokIn, tokOut int64
			var cost float64
			_ = rq.GetTurnForAnalysis(ctx, turnID).Scan(&fallbackModel, &tokIn, &tokOut, &cost)
			if fp, ok := contextFootprintForTurn(ctx, store, turnID); ok {
				return map[string]any{
					"turn_id":              turnID,
					"system_tokens":        int64(0),
					"system_prompt_tokens": int64(0),
					"memory_tokens":        int64(0),
					"history_tokens":       int64(0),
					"total_tokens":         fp["used_tokens"],
					"max_tokens":           fp["token_budget"],
					"token_budget":         fp["token_budget"],
					"complexity_level":     "unknown",
					"history_depth":        int64(0),
					"model":                fallbackModel,
					"snapshot":             false,
					"source":               "pipeline_trace",
					"footprint":            fp,
				}, nil
			}
			return nil, ErrNotFound
		}
		return nil, err
	}
	st := derefInt64(sysTokens)
	mt := derefInt64(memTokens)
	ht := derefInt64(histTokens)
	out := contextSnapshot(turnID, complexity, model, budget, st, mt, ht, derefInt64(histDepth))
	fp, ok := contextFootprintForTurn(ctx, store, turnID)
	if !ok {
		fp = legacyContextFootprint(budget, st, mt, ht)
	}
	out["footprint"] = fp
	return out, nil
}

func Tools(ctx context.Context, store *db.Store, turnID string) (map[string]any, error) {
	if store == nil {
		return nil, errors.New("turn database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return map[string]any{"tool_calls": readTools(ctx, db.NewRouteQueries(store), strings.TrimSpace(turnID))}, nil
}

func Tips(ctx context.Context, store *db.Store, turnID string) (map[string]any, error) {
	if store == nil {
		return nil, errors.New("turn database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var tokIn, tokOut int64
	var cost float64
	_ = db.NewRouteQueries(store).GetTurnTokens(ctx, strings.TrimSpace(turnID)).Scan(&tokIn, &tokOut, &cost)
	return map[string]any{"tips": buildTokenTips(tokIn, tokOut)}, nil
}

func ModelSelection(ctx context.Context, store *db.Store, turnID string) (map[string]any, error) {
	if store == nil {
		return nil, errors.New("turn database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	out := readModelSelection(ctx, db.NewRouteQueries(store), strings.TrimSpace(turnID))
	if out == nil {
		return nil, ErrNotFound
	}
	return out, nil
}

func Analyze(ctx context.Context, store *db.Store, llmSvc *llm.Service, turnID string) (AnalysisResult, error) {
	if store == nil {
		return AnalysisResult{}, errors.New("turn database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	turnID = strings.TrimSpace(turnID)
	if turnID == "" {
		return AnalysisResult{}, ErrNotFound
	}

	rq := db.NewRouteQueries(store)
	row := rq.GetTurnForAnalysis(ctx, turnID)
	var model string
	var tokIn, tokOut int64
	var cost float64
	if err := row.Scan(&model, &tokIn, &tokOut, &cost); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AnalysisResult{}, ErrNotFound
		}
		return AnalysisResult{}, err
	}

	var cached int
	_ = rq.TurnCachedFlag(ctx, turnID).Scan(&cached)

	var toolCount, toolFails int64
	_ = rq.ToolCallCountsForTurn(ctx, turnID).Scan(&toolCount, &toolFails)

	var tokenBudget, sysTok, memTok, histTok, histDepth int64
	var complexLevel string
	_ = rq.GetContextSnapshotForAnalysis(ctx, turnID).
		Scan(&tokenBudget, &sysTok, &memTok, &histTok, &histDepth, &complexLevel)

	td := &pipeline.TurnData{
		TurnID:             turnID,
		TokenBudget:        tokenBudget,
		SystemPromptTokens: sysTok,
		MemoryTokens:       memTok,
		HistoryTokens:      histTok,
		HistoryDepth:       histDepth,
		ComplexityLevel:    complexLevel,
		Model:              model,
		Cost:               cost,
		TokensIn:           tokIn,
		TokensOut:          tokOut,
		ToolCallCount:      toolCount,
		ToolFailureCount:   toolFails,
		Cached:             cached == 1,
	}

	analyzer := pipeline.NewContextAnalyzer()
	tips := analyzer.AnalyzeTurn(td)
	analysisText := pipeline.BuildHeuristicSummary(tips)
	var analysisModel string
	var analysisTokIn, analysisTokOut int64
	var analysisCost float64

	if llmSvc != nil {
		resp, err := llmSvc.Complete(ctx, &llm.Request{
			Messages:  []llm.Message{{Role: "user", Content: pipeline.BuildTurnAnalysisPrompt(td, tips)}},
			MaxTokens: 1200,
		})
		if err == nil {
			analysisText = resp.Content
			analysisModel = resp.Model
			analysisTokIn = int64(resp.Usage.InputTokens)
			analysisTokOut = int64(resp.Usage.OutputTokens)
			_ = analysisCost
		}
	}

	return AnalysisResult{
		TurnID:          turnID,
		Status:          "complete",
		HeuristicTips:   tips,
		Analysis:        analysisText,
		Summary:         analysisText,
		Recommendations: RecommendationsFromTips(tips),
		AnalysisModel:   analysisModel,
		TokensIn:        analysisTokIn,
		TokensOut:       analysisTokOut,
		Cost:            analysisCost,
	}, nil
}

func readContext(ctx context.Context, store *db.Store, rq *db.RouteQueries, turnID, fallbackModel string) map[string]any {
	row := rq.GetTurnContext(ctx, turnID)
	var complexity, model string
	var budget int64
	var sysTokens, memTokens, histTokens, histDepth *int64
	if err := row.Scan(&complexity, &budget, &sysTokens, &memTokens, &histTokens, &histDepth, &model); err != nil {
		if fp, ok := contextFootprintForTurn(ctx, store, turnID); ok {
			return map[string]any{
				"turn_id":              turnID,
				"system_tokens":        int64(0),
				"system_prompt_tokens": int64(0),
				"memory_tokens":        int64(0),
				"history_tokens":       int64(0),
				"total_tokens":         fp["used_tokens"],
				"max_tokens":           fp["token_budget"],
				"token_budget":         fp["token_budget"],
				"complexity_level":     "unknown",
				"history_depth":        int64(0),
				"model":                fallbackModel,
				"snapshot":             false,
				"source":               "pipeline_trace",
				"footprint":            fp,
			}
		}
		return map[string]any{
			"turn_id":          turnID,
			"snapshot":         false,
			"complexity_level": "unknown",
			"token_budget":     int64(0),
			"history_depth":    int64(0),
			"model":            fallbackModel,
		}
	}
	st := derefInt64(sysTokens)
	mt := derefInt64(memTokens)
	ht := derefInt64(histTokens)
	out := contextSnapshot(turnID, complexity, model, budget, st, mt, ht, derefInt64(histDepth))
	if fp, ok := contextFootprintForTurn(ctx, store, turnID); ok {
		out["footprint"] = fp
	} else {
		out["footprint"] = legacyContextFootprint(budget, st, mt, ht)
	}
	return out
}

func contextSnapshot(turnID, complexity, model string, budget, systemTokens, memoryTokens, historyTokens, historyDepth int64) map[string]any {
	return map[string]any{
		"turn_id":              turnID,
		"system_tokens":        systemTokens,
		"system_prompt_tokens": systemTokens,
		"memory_tokens":        memoryTokens,
		"history_tokens":       historyTokens,
		"total_tokens":         systemTokens + memoryTokens + historyTokens,
		"max_tokens":           budget,
		"token_budget":         budget,
		"complexity_level":     complexity,
		"history_depth":        historyDepth,
		"model":                model,
		"snapshot":             true,
		"source":               "context_snapshot",
	}
}

func contextFootprintForTurn(ctx context.Context, store *db.Store, turnID string) (map[string]any, bool) {
	var stagesJSON string
	err := store.QueryRowContext(ctx,
		`SELECT stages_json FROM pipeline_traces WHERE turn_id = ? ORDER BY created_at DESC LIMIT 1`,
		turnID,
	).Scan(&stagesJSON)
	if err != nil || stagesJSON == "" {
		return nil, false
	}
	var stages []pipeline.TraceSpan
	if err := json.Unmarshal([]byte(stagesJSON), &stages); err != nil {
		return nil, false
	}
	for i := len(stages) - 1; i >= 0; i-- {
		meta := stages[i].Metadata
		if len(meta) == 0 {
			continue
		}
		if _, ok := meta["inference.context_footprint.categories"]; !ok {
			continue
		}
		return normalizeContextFootprint(meta), true
	}
	return nil, false
}

func normalizeContextFootprint(meta map[string]any) map[string]any {
	categories := normalizeTokenMap(meta["inference.context_footprint.categories"])
	budget := numberToInt64(meta["inference.context_footprint.token_budget"])
	used := numberToInt64(meta["inference.context_footprint.used_tokens"])
	unused := numberToInt64(meta["inference.context_footprint.unused_tokens"])
	overhead := numberToInt64(meta["inference.context_footprint.overhead_tokens"])
	if budget <= 0 {
		budget = used + unused
	}
	if used <= 0 {
		for key, val := range categories {
			if key != llm.ContextKindUnused {
				used += val
			}
		}
	}
	if unused <= 0 && budget > used {
		unused = budget - used
	}
	if overhead <= 0 {
		overhead = used - categories[llm.ContextKindCurrentUser]
		if overhead < 0 {
			overhead = 0
		}
	}
	details := normalizeFootprintDetails(meta["inference.context_footprint.details"])
	if len(details[llm.ContextKindTools]) == 0 {
		if selected := normalizeStringList(meta["inference.routing.selected_tools"]); len(selected) > 0 {
			for _, name := range selected {
				details[llm.ContextKindTools] = append(details[llm.ContextKindTools], map[string]any{
					"kind":    "tool",
					"name":    name,
					"tokens":  int64(0),
					"preview": "Selected for this turn; definition token attribution was not captured on this trace span.",
				})
			}
			if _, ok := categories[llm.ContextKindTools]; !ok {
				categories[llm.ContextKindTools] = 0
			}
		}
	}
	return map[string]any{
		"token_budget":     budget,
		"used_tokens":      used,
		"unused_tokens":    unused,
		"overhead_tokens":  overhead,
		"overhead_pct":     percentOf(overhead, budget),
		"categories":       categories,
		"category_details": details,
		"segments":         footprintSegments(categories, details, budget),
		"source":           "pipeline_trace",
	}
}

func legacyContextFootprint(budget, system, memoryTokens, history int64) map[string]any {
	categories := map[string]int64{
		llm.ContextKindSystem:  system,
		llm.ContextKindMemory:  memoryTokens,
		llm.ContextKindHistory: history,
	}
	used := system + memoryTokens + history
	unused := budget - used
	if unused < 0 {
		unused = 0
	}
	categories[llm.ContextKindUnused] = unused
	details := map[string][]map[string]any{}
	return map[string]any{
		"token_budget":     budget,
		"used_tokens":      used,
		"unused_tokens":    unused,
		"overhead_tokens":  used,
		"overhead_pct":     percentOf(used, budget),
		"categories":       categories,
		"category_details": details,
		"segments":         footprintSegments(categories, details, budget),
		"source":           "context_snapshot_legacy",
	}
}

func normalizeTokenMap(v any) map[string]int64 {
	out := make(map[string]int64)
	if m, ok := v.(map[string]any); ok {
		for key, val := range m {
			out[key] = numberToInt64(val)
		}
	}
	return out
}

func normalizeFootprintDetails(v any) map[string][]map[string]any {
	out := make(map[string][]map[string]any)
	raw, ok := v.(map[string]any)
	if !ok {
		return out
	}
	for key, listAny := range raw {
		list, ok := listAny.([]any)
		if !ok {
			continue
		}
		for _, item := range list {
			itemMap, ok := item.(map[string]any)
			if !ok {
				continue
			}
			detail := map[string]any{
				"kind":    stringValue(itemMap["kind"]),
				"role":    stringValue(itemMap["role"]),
				"name":    stringValue(itemMap["name"]),
				"tokens":  numberToInt64(itemMap["tokens"]),
				"preview": stringValue(itemMap["preview"]),
			}
			out[key] = append(out[key], detail)
		}
	}
	return out
}

func normalizeStringList(v any) []string {
	var out []string
	switch list := v.(type) {
	case []string:
		for _, item := range list {
			if strings.TrimSpace(item) != "" {
				out = append(out, item)
			}
		}
	case []any:
		for _, item := range list {
			if s := strings.TrimSpace(stringValue(item)); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func footprintSegments(categories map[string]int64, details map[string][]map[string]any, budget int64) []map[string]any {
	order := []string{
		llm.ContextKindSystem,
		llm.ContextKindTools,
		llm.ContextKindMemory,
		llm.ContextKindMemoryIndex,
		llm.ContextKindAmbient,
		llm.ContextKindTopicSummary,
		llm.ContextKindHistory,
		llm.ContextKindCurrentUser,
		llm.ContextKindExecutionOverlay,
		llm.ContextKindReflection,
		llm.ContextKindUnused,
	}
	seen := make(map[string]bool)
	segments := make([]map[string]any, 0, len(categories))
	for _, key := range order {
		if val, ok := categories[key]; ok {
			segments = append(segments, footprintSegment(key, val, budget, details[key]))
			seen[key] = true
		}
	}
	var rest []string
	for key := range categories {
		if !seen[key] {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	for _, key := range rest {
		segments = append(segments, footprintSegment(key, categories[key], budget, details[key]))
	}
	return segments
}

func footprintSegment(key string, tokens, budget int64, details []map[string]any) map[string]any {
	if details == nil {
		details = []map[string]any{}
	}
	return map[string]any{
		"key":     key,
		"label":   footprintLabel(key),
		"tokens":  tokens,
		"percent": percentOf(tokens, budget),
		"details": details,
	}
}

func footprintLabel(key string) string {
	switch key {
	case llm.ContextKindSystem:
		return "System"
	case llm.ContextKindTools:
		return "Tools"
	case llm.ContextKindMemory:
		return "Memory"
	case llm.ContextKindMemoryIndex:
		return "Memory index"
	case llm.ContextKindAmbient:
		return "Ambient"
	case llm.ContextKindTopicSummary:
		return "Topic summary"
	case llm.ContextKindHistory:
		return "History"
	case llm.ContextKindCurrentUser:
		return "Current user"
	case llm.ContextKindExecutionOverlay:
		return "Execution overlay"
	case llm.ContextKindReflection:
		return "Reflection"
	case llm.ContextKindUnused:
		return "Unused"
	default:
		label := strings.ReplaceAll(key, "_", " ")
		if label == "" {
			return "Other"
		}
		return strings.ToUpper(label[:1]) + label[1:]
	}
}

func percentOf(part, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return float64(part) * 100 / float64(total)
}

func numberToInt64(v any) int64 {
	switch n := v.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case float64:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	default:
		return 0
	}
}

func stringValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func readTools(ctx context.Context, rq *db.RouteQueries, turnID string) []map[string]any {
	rows, err := rq.GetTurnToolsDetailed(ctx, turnID)
	if err != nil {
		return []map[string]any{}
	}
	defer func() { _ = rows.Close() }()
	calls := make([]map[string]any, 0)
	for rows.Next() {
		var id, toolName, input, status, createdAt string
		var output, skillName *string
		var durationMs *int64
		if err := rows.Scan(&id, &toolName, &input, &output, &status, &durationMs, &skillName, &createdAt); err != nil {
			return calls
		}
		call := map[string]any{
			"id":         id,
			"tool_name":  toolName,
			"input":      input,
			"status":     status,
			"created_at": createdAt,
		}
		if output != nil {
			call["output"] = *output
		}
		if durationMs != nil {
			call["duration_ms"] = *durationMs
		}
		if skillName != nil {
			call["skill_name"] = *skillName
		}
		calls = append(calls, call)
	}
	return calls
}

func buildTokenTips(tokIn, tokOut int64) []map[string]string {
	tips := make([]map[string]string, 0)
	if tokIn > 4000 {
		msg := "High input tokens — consider trimming context window"
		tips = append(tips, map[string]string{
			"type": "optimization", "message": msg,
			"severity": tipSeverity("optimization"), "suggestion": msg,
		})
	}
	if tokOut > 2000 {
		msg := "High output tokens — consider setting max_tokens"
		tips = append(tips, map[string]string{
			"type": "optimization", "message": msg,
			"severity": tipSeverity("optimization"), "suggestion": msg,
		})
	}
	return tips
}

func tipSeverity(tipType string) string {
	switch tipType {
	case "error":
		return "error"
	case "warning":
		return "warning"
	default:
		return "info"
	}
}

func readModelSelection(ctx context.Context, rq *db.RouteQueries, turnID string) map[string]any {
	row := rq.GetTurnModelSelection(ctx, turnID)
	var id, model, strategy, primary, createdAt string
	var override, complexity, candidatesJSON, attribution *string
	if err := row.Scan(&id, &model, &strategy, &primary, &override, &complexity, &candidatesJSON, &attribution, &createdAt); err != nil {
		return nil
	}
	result := map[string]any{
		"id":             id,
		"selected_model": model,
		"strategy":       strategy,
		"primary_model":  primary,
		"created_at":     createdAt,
	}
	if override != nil {
		result["override_model"] = *override
	}
	if complexity != nil {
		result["complexity"] = *complexity
	}
	if attribution != nil {
		result["attribution"] = *attribution
	}
	if candidatesJSON != nil {
		var candidates any
		if json.Unmarshal([]byte(*candidatesJSON), &candidates) == nil {
			result["candidates"] = candidates
		}
	}
	return result
}

func derefInt64(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

func RecommendationsFromTips(tips []pipeline.Tip) []map[string]any {
	recommendations := make([]map[string]any, 0, len(tips))
	for _, tip := range tips {
		action := strings.TrimSpace(tip.Suggestion)
		if action == "" {
			action = strings.TrimSpace(tip.Message)
		}
		if action == "" {
			continue
		}
		recommendations = append(recommendations, map[string]any{
			"rule_name": tip.RuleName,
			"severity":  tip.Severity,
			"message":   tip.Message,
			"action":    action,
		})
	}
	return recommendations
}
