package turnstate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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

	// APPROVED OFF-PIPELINE LLM CALLER: post-hoc turn analysis is a read-only
	// dashboard diagnostic over an already-recorded turn — it summarizes what
	// happened, never feeds agent behavior, and has no guard-chain requirements.
	// A heuristic summary is always produced; the direct llm.Complete merely
	// upgrades it to prose when a model is available. See the off-pipeline LLM
	// caller registry in ARCHITECTURE.md.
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
