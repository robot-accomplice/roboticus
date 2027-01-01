package pipeline

import (
	"context"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// AnalysisResult is the post-hoc turn-analysis output: pipeline-aligned
// heuristics plus an optional LLM prose upgrade over an already-recorded turn.
// It lives here (not in the persistence package) because assembling it requires
// running inference — the persistence layer only reads the recorded turn state
// and delegates to AnalyzeRecordedTurn.
type AnalysisResult struct {
	TurnID          string           `json:"turn_id"`
	Status          string           `json:"status"`
	HeuristicTips   []Tip            `json:"heuristic_tips"`
	Analysis        string           `json:"analysis"`
	Summary         string           `json:"summary"`
	Recommendations []map[string]any `json:"recommendations"`
	AnalysisModel   string           `json:"analysis_model"`
	TokensIn        int64            `json:"tokens_in"`
	TokensOut       int64            `json:"tokens_out"`
	Cost            float64          `json:"cost"`
}

// TurnAnalysisLLM is the narrow seam turn analysis needs from the LLM service.
// *llm.Service satisfies it. Keeping it narrow means the
// analysis is unit-testable with a fake and decoupled from the concrete service.
type TurnAnalysisLLM interface {
	Complete(ctx context.Context, req *llm.Request) (*llm.Response, error)
	// MaintenanceModel pins this background diagnostic to the configured local
	// maintenance route (RCA CC-4) so it never lets the complexity router re-decide
	// per call and drift to cloud when a cloud fallback exists. *llm.Service satisfies it.
	MaintenanceModel() string
}

// AnalyzeRecordedTurn is the shared turn-analysis core. It runs the
// pipeline-aligned heuristics over a recorded turn, always producing a heuristic
// summary, and — when an LLM seam is available — upgrades that summary to prose.
// A nil llmSvc yields the heuristic-only result, so callers can invoke it
// unconditionally.
func AnalyzeRecordedTurn(ctx context.Context, td *TurnData, llmSvc TurnAnalysisLLM) AnalysisResult {
	analyzer := NewContextAnalyzer()
	tips := analyzer.AnalyzeTurn(td)
	analysisText := BuildHeuristicSummary(tips)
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
		callCtx := llm.WithCostSource(core.WithLLMCaller(ctx, "turn_analysis"), llm.CostSourceBackground, "turn_analysis")
		resp, err := llmSvc.Complete(callCtx, &llm.Request{
			Model:       llmSvc.MaintenanceModel(),
			Messages:    []llm.Message{{Role: "user", Content: BuildTurnAnalysisPrompt(td, tips)}},
			MaxTokens:   1200,
			AgentRole:   "subagent",
			NoReasoning: true,
			NoEscalate:  true,
		})
		if err == nil {
			analysisText = resp.Content
			analysisModel = resp.Model
			analysisTokIn = int64(resp.Usage.InputTokens)
			analysisTokOut = int64(resp.Usage.OutputTokens)
		}
	}

	return AnalysisResult{
		TurnID:          td.TurnID,
		Status:          "complete",
		HeuristicTips:   tips,
		Analysis:        analysisText,
		Summary:         analysisText,
		Recommendations: RecommendationsFromTips(tips),
		AnalysisModel:   analysisModel,
		TokensIn:        analysisTokIn,
		TokensOut:       analysisTokOut,
		Cost:            analysisCost,
	}
}

// RecommendationsFromTips projects heuristic tips into the recommendation shape
// the analysis surfaces expose. Tips with no actionable suggestion or message
// are dropped.
func RecommendationsFromTips(tips []Tip) []map[string]any {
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
