package pipeline

import (
	"fmt"
	"roboticus/internal/pipeline/turnpolicy"
)

// TurnData holds structured data about a single turn for analysis.
type TurnData struct {
	TurnID             string
	TokenBudget        int64
	SystemPromptTokens int64
	MemoryTokens       int64
	HistoryTokens      int64
	HistoryDepth       int64
	ComplexityLevel    string
	Model              string
	Cost               float64
	TokensIn           int64
	TokensOut          int64
	ToolCallCount      int64
	ToolFailureCount   int64
	ThinkingLength     int64
	HasReasoning       bool
	Cached             bool
}

// SessionData holds structured data about a session for analysis.
type SessionData struct {
	SessionID string
	Turns     []TurnData
	Grades    []SessionGrade
}

// SessionGrade pairs a turn with a quality grade.
type SessionGrade struct {
	TurnID string
	Grade  int
}

// Tip is a structured analysis finding.
type Tip struct {
	Severity   string `json:"severity"` // "critical", "warning", "info"
	Category   string `json:"category"` // "budget", "memory", "prompt", "tools", "cost", "quality"
	RuleName   string `json:"rule_name"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion"`
}

// ContextAnalyzer runs heuristic analysis on turn and session data.
type ContextAnalyzer struct{}

// NewContextAnalyzer creates a new analyzer.
func NewContextAnalyzer() *ContextAnalyzer {
	return &ContextAnalyzer{}
}

// AnalyzeTurn runs per-turn heuristic rules and returns tips.
func (a *ContextAnalyzer) AnalyzeTurn(td *TurnData) []Tip {
	budget := td.TokenBudget
	if budget == 0 {
		budget = turnpolicy.DefaultTokenBudget // default assumption
	}
	tips := analyzeTurnContextRules(td, budget)
	tips = append(tips, analyzeTurnCostRules(td, budget)...)
	return tips
}

// analyzeTurnContextRules covers the budget/prompt/memory/history/tool rules.
// Extracted verbatim from AnalyzeTurn (~120-line function cap).
func analyzeTurnContextRules(td *TurnData, budget int64) []Tip {
	var tips []Tip

	// 1. BudgetPressure: utilization > 90%
	totalUsed := td.SystemPromptTokens + td.MemoryTokens + td.HistoryTokens
	if budget > 0 {
		utilization := float64(totalUsed) / float64(budget)
		if utilization > 0.90 {
			tips = append(tips, Tip{
				Severity:   "warning",
				Category:   "budget",
				RuleName:   "BudgetPressure",
				Message:    fmt.Sprintf("Token budget utilization is %.0f%%, context is nearly full.", utilization*100),
				Suggestion: "Reduce system prompt length, lower memory budget, or increase token limit.",
			})
		}
	}

	// 2. SystemPromptHeavy: system tokens > 40% of budget
	if budget > 0 && float64(td.SystemPromptTokens)/float64(budget) > 0.40 {
		tips = append(tips, Tip{
			Severity:   "warning",
			Category:   "prompt",
			RuleName:   "SystemPromptHeavy",
			Message:    fmt.Sprintf("System prompt consumes %.0f%% of the token budget.", float64(td.SystemPromptTokens)/float64(budget)*100),
			Suggestion: "Trim the system prompt or move static context to memory retrieval.",
		})
	}

	// 3. MemoryStarvation: memory contribution < 5% when budget > 4000
	if budget > 4000 && td.MemoryTokens > 0 && float64(td.MemoryTokens)/float64(budget) < 0.05 {
		tips = append(tips, Tip{
			Severity:   "info",
			Category:   "memory",
			RuleName:   "MemoryStarvation",
			Message:    "Memory is using less than 5% of the context budget.",
			Suggestion: "Increase memory budgets or check retrieval relevance thresholds.",
		})
	}

	// 4. ShallowHistory: insufficient conversation depth
	if td.HistoryDepth < 2 && td.TokensIn > 500 {
		tips = append(tips, Tip{
			Severity:   "info",
			Category:   "prompt",
			RuleName:   "ShallowHistory",
			Message:    "Conversation history depth is very low despite substantial input.",
			Suggestion: "This may be a new session or aggressive history pruning.",
		})
	}

	// 5. HighToolDensity: many tool calls in one turn
	if td.ToolCallCount > 5 {
		tips = append(tips, Tip{
			Severity:   "info",
			Category:   "tools",
			RuleName:   "HighToolDensity",
			Message:    fmt.Sprintf("Turn used %d tool calls: high tool density.", td.ToolCallCount),
			Suggestion: "Consider decomposing into subtasks or using batch-capable tools.",
		})
	}

	// 6. ToolFailures: tool call success rate below 80%
	if td.ToolCallCount > 0 && td.ToolFailureCount > 0 {
		failRate := float64(td.ToolFailureCount) / float64(td.ToolCallCount)
		if failRate > 0.20 {
			tips = append(tips, Tip{
				Severity:   "warning",
				Category:   "tools",
				RuleName:   "ToolFailures",
				Message:    fmt.Sprintf("%.0f%% of tool calls failed in this turn.", failRate*100),
				Suggestion: "Check tool configurations and input validation.",
			})
		}
	}

	return tips
}

// analyzeTurnCostRules covers the cost/quality/output rules.
// Extracted verbatim from AnalyzeTurn (~120-line function cap).
func analyzeTurnCostRules(td *TurnData, budget int64) []Tip {
	var tips []Tip

	// 7. ExpensiveTurn: cost outlier
	if td.Cost > 0.05 {
		tips = append(tips, Tip{
			Severity:   "warning",
			Category:   "cost",
			RuleName:   "ExpensiveTurn",
			Message:    fmt.Sprintf("Turn cost $%.4f, above typical threshold.", td.Cost),
			Suggestion: "Route to a cheaper model for simpler tasks or enable caching.",
		})
	}

	// 8. EmptyReasoning: reasoning-capable model with no thinking output
	if td.HasReasoning && td.ThinkingLength == 0 && td.TokensOut > 100 {
		tips = append(tips, Tip{
			Severity:   "info",
			Category:   "quality",
			RuleName:   "EmptyReasoning",
			Message:    "Model supports reasoning but produced no thinking output.",
			Suggestion: "The task may not benefit from extended thinking, or the prompt may suppress it.",
		})
	}

	// 9. HistoryCostDominant: history tokens > 60% of budget
	if budget > 0 && float64(td.HistoryTokens)/float64(budget) > 0.60 {
		tips = append(tips, Tip{
			Severity:   "warning",
			Category:   "budget",
			RuleName:   "HistoryCostDominant",
			Message:    fmt.Sprintf("Conversation history uses %.0f%% of the context budget.", float64(td.HistoryTokens)/float64(budget)*100),
			Suggestion: "Enable more aggressive history compaction or summarization.",
		})
	}

	// 10. LargeOutputRatio: output tokens > 3x input tokens
	if td.TokensIn > 100 && td.TokensOut > 3*td.TokensIn {
		tips = append(tips, Tip{
			Severity:   "info",
			Category:   "cost",
			RuleName:   "LargeOutputRatio",
			Message:    fmt.Sprintf("Output tokens (%d) are %.1fx the input tokens (%d).", td.TokensOut, float64(td.TokensOut)/float64(td.TokensIn), td.TokensIn),
			Suggestion: "Consider constraining max_tokens or using a more concise prompt.",
		})
	}

	// 11. CachedTurnSavings: inform about cache benefit
	if td.Cached {
		tips = append(tips, Tip{
			Severity:   "info",
			Category:   "cost",
			RuleName:   "CachedTurnSavings",
			Message:    "This turn was served from cache: zero inference cost.",
			Suggestion: "Cache is working well for this query pattern.",
		})
	}

	// 12. SystemPromptTax: hidden system prompt cost
	if td.SystemPromptTokens > 2000 && td.Cost > 0 {
		sysCostFraction := float64(td.SystemPromptTokens) / float64(max64(td.TokensIn, 1))
		if sysCostFraction > 0.3 {
			tips = append(tips, Tip{
				Severity:   "info",
				Category:   "cost",
				RuleName:   "SystemPromptTax",
				Message:    fmt.Sprintf("System prompt accounts for ~%.0f%% of input tokens.", sysCostFraction*100),
				Suggestion: "Large system prompts are re-sent every turn; consider trimming or caching.",
			})
		}
	}

	return tips
}

// AnalyzeSession runs session-level heuristic rules and returns tips.
func (a *ContextAnalyzer) AnalyzeSession(sd *SessionData) []Tip {
	n := len(sd.Turns)
	if n == 0 {
		return nil
	}
	tips := analyzeSessionResourceRules(sd, n)
	tips = append(tips, analyzeSessionGradeRules(sd, n)...)
	tips = append(tips, analyzeSessionQualityRules(sd, n)...)
	return tips
}

// analyzeSessionResourceRules covers the drift/churn/cost/tool/grade/memory
// rules. Extracted verbatim from AnalyzeSession (~120-line function cap).
func analyzeSessionResourceRules(sd *SessionData, n int) []Tip {
	var tips []Tip

	// 1. ContextDrift: detect memory churn across turns
	var budgetUtilizations []float64
	for _, t := range sd.Turns {
		if t.TokenBudget > 0 {
			used := float64(t.SystemPromptTokens+t.MemoryTokens+t.HistoryTokens) / float64(t.TokenBudget)
			budgetUtilizations = append(budgetUtilizations, used)
		}
	}
	if len(budgetUtilizations) > 3 {
		variance := calcVariance(budgetUtilizations)
		if variance > 0.1 {
			tips = append(tips, Tip{
				Severity:   "warning",
				Category:   "memory",
				RuleName:   "ContextDrift",
				Message:    fmt.Sprintf("Context budget utilization varies significantly across turns (variance=%.2f).", variance),
				Suggestion: "Memory churn may be causing inconsistent context. Check retrieval relevance.",
			})
		}
	}

	// 2. FrequentEscalation: model switching
	models := make(map[string]int)
	for _, t := range sd.Turns {
		if t.Model != "" {
			models[t.Model]++
		}
	}
	if len(models) > 3 {
		tips = append(tips, Tip{
			Severity:   "warning",
			Category:   "quality",
			RuleName:   "ModelChurn",
			Message:    fmt.Sprintf("Session used %d different models: excessive switching.", len(models)),
			Suggestion: "Pin a primary model or adjust routing thresholds.",
		})
	}

	// 3. CostAcceleration: cost trending upward
	if n >= 4 {
		firstHalf := avgCost(sd.Turns[:n/2])
		secondHalf := avgCost(sd.Turns[n/2:])
		if secondHalf > firstHalf*1.5 && secondHalf > 0.01 {
			tips = append(tips, Tip{
				Severity:   "warning",
				Category:   "cost",
				RuleName:   "CostAcceleration",
				Message:    fmt.Sprintf("Inference cost is accelerating: first half avg $%.4f, second half avg $%.4f.", firstHalf, secondHalf),
				Suggestion: "Context growth or model escalation may be driving costs. Consider compaction.",
			})
		}
	}

	// 4. ToolSuccessRate: aggregate tool failure rate
	var totalTools, totalFails int64
	for _, t := range sd.Turns {
		totalTools += t.ToolCallCount
		totalFails += t.ToolFailureCount
	}
	if totalTools > 5 && totalFails > 0 {
		failRate := float64(totalFails) / float64(totalTools)
		if failRate > 0.15 {
			tips = append(tips, Tip{
				Severity:   "warning",
				Category:   "tools",
				RuleName:   "ToolSuccessRate",
				Message:    fmt.Sprintf("Session tool failure rate is %.0f%% (%d/%d).", failRate*100, totalFails, totalTools),
				Suggestion: "Investigate failing tool patterns; may indicate config or permission issues.",
			})
		}
	}

	return tips
}

// analyzeSessionGradeRules covers the grade/memory/cost-quality rules.
// Extracted verbatim from analyzeSessionResourceRules (~120-line function cap).
func analyzeSessionGradeRules(sd *SessionData, n int) []Tip {
	var tips []Tip

	// 5. QualityDeclining: grades trending down
	if len(sd.Grades) >= 3 {
		firstAvg := avgGrades(sd.Grades[:len(sd.Grades)/2])
		lastAvg := avgGrades(sd.Grades[len(sd.Grades)/2:])
		if firstAvg-lastAvg > 0.8 {
			tips = append(tips, Tip{
				Severity:   "warning",
				Category:   "quality",
				RuleName:   "QualityDeclining",
				Message:    fmt.Sprintf("Quality grades are declining: first half avg %.1f, second half avg %.1f.", firstAvg, lastAvg),
				Suggestion: "Context degradation or model fatigue may be a factor.",
			})
		}
	}

	// 6. UnderutilizedMemory: low memory token usage across session
	var avgMemFrac float64
	var memCount int
	for _, t := range sd.Turns {
		if t.TokenBudget > 0 {
			avgMemFrac += float64(t.MemoryTokens) / float64(t.TokenBudget)
			memCount++
		}
	}
	if memCount > 0 {
		avgMemFrac /= float64(memCount)
		if avgMemFrac < 0.03 && n > 5 {
			tips = append(tips, Tip{
				Severity:   "info",
				Category:   "memory",
				RuleName:   "UnderutilizedMemory",
				Message:    fmt.Sprintf("Average memory utilization is only %.1f%% across %d turns.", avgMemFrac*100, n),
				Suggestion: "Memory retrieval may be undertuned. Check embedding quality and retrieval thresholds.",
			})
		}
	}

	// 7. CostQualityMismatch: high cost but low grades
	var totalCost float64
	for _, t := range sd.Turns {
		totalCost += t.Cost
	}
	avgGrade := avgGrades(sd.Grades)
	if totalCost > 0.10 && avgGrade > 0 && avgGrade < 3.0 {
		tips = append(tips, Tip{
			Severity:   "critical",
			Category:   "cost",
			RuleName:   "CostQualityMismatch",
			Message:    fmt.Sprintf("Session cost $%.4f with average grade %.1f: poor cost-quality tradeoff.", totalCost, avgGrade),
			Suggestion: "The model may be overqualified for this task, or the prompt needs refinement.",
		})
	}

	return tips
}

// analyzeSessionQualityRules covers the complexity/memory-helps/coverage rules.
// Extracted verbatim from AnalyzeSession (~120-line function cap).
func analyzeSessionQualityRules(sd *SessionData, n int) []Tip {
	var tips []Tip
	if tip, ok := checkFrequentEscalation(sd.Turns, n); ok {
		tips = append(tips, tip)
	}
	if tip, ok := checkMemoryHelps(sd); ok {
		tips = append(tips, tip)
	}
	if n > 10 && len(sd.Grades) < n/3 {
		tips = append(tips, Tip{
			Severity:   "info",
			Category:   "quality",
			RuleName:   "LowCoverageWarning",
			Message:    fmt.Sprintf("Only %d/%d turns have feedback grades: limited analysis confidence.", len(sd.Grades), n),
			Suggestion: "Enable automatic quality scoring or encourage user feedback.",
		})
	}
	return tips
}

func checkFrequentEscalation(turns []TurnData, n int) (Tip, bool) {
	if n <= 0 {
		return Tip{}, false
	}
	highComplexity := 0
	for _, turn := range turns {
		if turn.ComplexityLevel == "L2" || turn.ComplexityLevel == "L3" {
			highComplexity++
		}
	}
	pct := float64(highComplexity) / float64(n)
	if pct <= 0.40 {
		return Tip{}, false
	}
	return Tip{
		Severity:   "warning",
		Category:   "quality",
		RuleName:   "FrequentEscalation",
		Message:    fmt.Sprintf("%.0f%% of turns (%d/%d) at L2/L3 complexity.", pct*100, highComplexity, n),
		Suggestion: "Frequent complexity escalation drives up cost. Evaluate whether escalation triggers are too sensitive or the base model could handle more queries.",
	}, true
}

func checkMemoryHelps(sd *SessionData) (Tip, bool) {
	if len(sd.Grades) < 4 {
		return Tip{}, false
	}
	turnHasMemory := make(map[string]bool, len(sd.Turns))
	for _, turn := range sd.Turns {
		turnHasMemory[turn.TurnID] = turn.MemoryTokens > 0
	}
	var withMem, withoutMem []float64
	for _, g := range sd.Grades {
		hasMem, ok := turnHasMemory[g.TurnID]
		if !ok {
			continue
		}
		if hasMem {
			withMem = append(withMem, float64(g.Grade))
		} else {
			withoutMem = append(withoutMem, float64(g.Grade))
		}
	}
	if len(withMem) < 2 || len(withoutMem) < 2 {
		return Tip{}, false
	}
	withAvg := meanFloat64(withMem)
	withoutAvg := meanFloat64(withoutMem)
	if withAvg <= withoutAvg+0.5 {
		return Tip{}, false
	}
	return Tip{
		Severity:   "info",
		Category:   "memory",
		RuleName:   "MemoryHelps",
		Message:    fmt.Sprintf("Quality is %.1f with memory vs %.1f without, memory retrieval is helping.", withAvg, withoutAvg),
		Suggestion: "Memory retrieval is positively correlated with quality. Consider increasing memory budgets.",
	}, true
}

func meanFloat64(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range vals {
		sum += v
	}
	return sum / float64(len(vals))
}
