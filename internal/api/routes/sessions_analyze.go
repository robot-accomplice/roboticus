package routes

import (
	"context"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
)

// loadSessionTurnsForAnalysis loads each turn for a session together with its
// context snapshot and tool-call counts, shaped for context analysis.
// loadSessionTurnsForAnalysis loads a session's turns with their context snapshots and
// tool-call counts.
//
// THREE queries total, regardless of session length. It was 2N+1: a per-turn snapshot query and
// a per-turn tool-count query, both issued from INSIDE the open turns cursor. That is worse than
// a plain N+1 -- the inner reads ran while the outer cursor was still held, on a store whose
// writer is serialized, so analysing one long session held read work proportional to its own
// length. The cursor is now drained first, then the two side tables are fetched in one query
// each and joined in memory by turn id.
func loadSessionTurnsForAnalysis(ctx context.Context, store *db.Store, sessionID string) ([]pipeline.TurnData, error) {
	rq := db.NewRouteQueries(store)

	turnRows, err := rq.ListTurnsForAnalysis(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	var turns []pipeline.TurnData
	for turnRows.Next() {
		var turnID, model string
		var tokIn, tokOut int64
		var cost float64
		var cached int
		if err := turnRows.Scan(&turnID, &model, &tokIn, &tokOut, &cost, &cached); err != nil {
			continue
		}
		turns = append(turns, pipeline.TurnData{
			TurnID:    turnID,
			Model:     model,
			TokensIn:  tokIn,
			TokensOut: tokOut,
			Cost:      cost,
			Cached:    cached == 1,
		})
	}
	// Close before the next queries: the cursor's work is done, and holding it open across
	// further reads is the shape this function exists to stop doing.
	_ = turnRows.Close()
	if len(turns) == 0 {
		return turns, nil
	}

	snapshots, err := loadSessionSnapshots(ctx, rq, sessionID)
	if err != nil {
		return nil, err
	}
	toolCounts, err := loadSessionToolCounts(ctx, rq, sessionID)
	if err != nil {
		return nil, err
	}
	for i := range turns {
		if s, ok := snapshots[turns[i].TurnID]; ok {
			turns[i].TokenBudget = s.tokenBudget
			turns[i].SystemPromptTokens = s.systemPromptTokens
			turns[i].MemoryTokens = s.memoryTokens
			turns[i].HistoryTokens = s.historyTokens
			turns[i].HistoryDepth = s.historyDepth
		}
		if c, ok := toolCounts[turns[i].TurnID]; ok {
			turns[i].ToolCallCount = c.calls
			turns[i].ToolFailureCount = c.failures
		}
	}
	return turns, nil
}

type turnSnapshot struct {
	tokenBudget, systemPromptTokens, memoryTokens, historyTokens, historyDepth int64
}

func loadSessionSnapshots(ctx context.Context, rq *db.RouteQueries, sessionID string) (map[string]turnSnapshot, error) {
	rows, err := rq.SessionContextSnapshots(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]turnSnapshot)
	for rows.Next() {
		var turnID string
		var s turnSnapshot
		if rows.Scan(&turnID, &s.tokenBudget, &s.systemPromptTokens, &s.memoryTokens,
			&s.historyTokens, &s.historyDepth) == nil {
			out[turnID] = s
		}
	}
	return out, rows.Err()
}

type turnToolCounts struct{ calls, failures int64 }

func loadSessionToolCounts(ctx context.Context, rq *db.RouteQueries, sessionID string) (map[string]turnToolCounts, error) {
	rows, err := rq.SessionToolCallCounts(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]turnToolCounts)
	for rows.Next() {
		var turnID string
		var c turnToolCounts
		if rows.Scan(&turnID, &c.calls, &c.failures) == nil {
			out[turnID] = c
		}
	}
	return out, rows.Err()
}

// loadSessionGrades loads feedback grades for a session. Missing or
// unreadable grade rows yield a nil slice rather than an error: grades are an
// optional input to analysis.
func loadSessionGrades(ctx context.Context, store *db.Store, sessionID string) []pipeline.SessionGrade {
	gradeRows, err := db.NewRouteQueries(store).SessionFeedbackGrades(ctx, sessionID)
	if err != nil {
		return nil
	}
	defer func() { _ = gradeRows.Close() }()

	var grades []pipeline.SessionGrade
	for gradeRows.Next() {
		var turnID string
		var grade int
		if gradeRows.Scan(&turnID, &grade) == nil {
			grades = append(grades, pipeline.SessionGrade{TurnID: turnID, Grade: grade})
		}
	}
	return grades
}

// analyzeSessionTips runs session- and per-turn context analysis, then
// deduplicates the resulting tips by rule name keeping the highest severity.
// It also returns the critical and warning counts over the deduped set.
func analyzeSessionTips(sessionID string, turns []pipeline.TurnData, grades []pipeline.SessionGrade) (deduped []pipeline.Tip, critCount, warnCount int) {
	sd := &pipeline.SessionData{
		SessionID: sessionID,
		Turns:     turns,
		Grades:    grades,
	}
	analyzer := pipeline.NewContextAnalyzer()
	tips := analyzer.AnalyzeSession(sd)

	// Also run per-turn tips for aggregation.
	for i := range turns {
		turnTips := analyzer.AnalyzeTurn(&turns[i])
		tips = append(tips, turnTips...)
	}

	// Deduplicate by rule name, keeping highest severity.
	seen := make(map[string]pipeline.Tip)
	severityOrder := map[string]int{"critical": 3, "warning": 2, "info": 1}
	for _, tip := range tips {
		if existing, ok := seen[tip.RuleName]; !ok || severityOrder[tip.Severity] > severityOrder[existing.Severity] {
			seen[tip.RuleName] = tip
		}
	}
	for _, tip := range seen {
		deduped = append(deduped, tip)
	}

	for _, tip := range deduped {
		switch tip.Severity {
		case "critical":
			critCount++
		case "warning":
			warnCount++
		}
	}
	return deduped, critCount, warnCount
}

// sessionAnalysisResult carries the prose summary and its accounting.
type sessionAnalysisResult struct {
	Text      string
	Model     string
	TokensIn  int64
	TokensOut int64
	Cost      float64
}

// buildSessionAnalysisText produces a prose analysis from the heuristic tips,
// upgrading to an LLM summary when a service is available and the direct call
// succeeds. A heuristic result is always produced.
//
// APPROVED OFF-PIPELINE LLM CALLER: post-hoc session analysis is a read-only
// diagnostic over completed turns (see the off-pipeline LLM caller registry in
// ARCHITECTURE.md). The direct call only upgrades the summary to prose.
func buildSessionAnalysisText(ctx context.Context, llmSvc *llm.Service, sessionID string, turns []pipeline.TurnData, dedupedTips []pipeline.Tip, grades []pipeline.SessionGrade) sessionAnalysisResult {
	prompt := pipeline.BuildSessionAnalysisPrompt(sessionID, turns, dedupedTips, grades)
	if llmSvc == nil {
		return sessionAnalysisResult{Text: pipeline.BuildHeuristicSummary(dedupedTips)}
	}
	callCtx := llm.WithCostSource(core.WithLLMCaller(ctx, "session_analysis"), llm.CostSourceBackground, "session_analysis")
	resp, err := llmSvc.Complete(callCtx, &llm.Request{
		Messages:  []llm.Message{{Role: "user", Content: prompt}},
		MaxTokens: 1800,
		// Pin to the local maintenance route (RCA CC-4): a session-less dashboard
		// diagnostic must not let the router re-decide to cloud when a fallback exists.
		Model:       llmSvc.MaintenanceModel(),
		AgentRole:   "subagent",
		NoReasoning: true,
		NoEscalate:  true,
	})
	if err != nil {
		return sessionAnalysisResult{Text: pipeline.BuildHeuristicSummary(dedupedTips)}
	}
	return sessionAnalysisResult{
		Text:      resp.Content,
		Model:     resp.Model,
		TokensIn:  int64(resp.Usage.InputTokens),
		TokensOut: int64(resp.Usage.OutputTokens),
	}
}
