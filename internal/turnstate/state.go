package turnstate

import (
	"context"
	"database/sql"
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
