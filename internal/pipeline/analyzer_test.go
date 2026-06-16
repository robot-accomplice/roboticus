package pipeline

import (
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// BuildTurnAnalysisPrompt tests
// ---------------------------------------------------------------------------

func TestBuildTurnAnalysisPrompt_IncludesAllMetricFields(t *testing.T) {
	td := &TurnData{
		TurnID:             "t-1",
		TokenBudget:        8192,
		SystemPromptTokens: 2000,
		MemoryTokens:       500,
		HistoryTokens:      1000,
		HistoryDepth:       5,
		ComplexityLevel:    "high",
		Model:              "gpt-4",
		Cost:               0.03,
		TokensIn:           3500,
		TokensOut:          800,
		ToolCallCount:      3,
		ToolFailureCount:   1,
		ThinkingLength:     200,
		HasReasoning:       true,
		Cached:             false,
	}
	prompt := BuildTurnAnalysisPrompt(td, nil)

	requiredFields := []string{
		"gpt-4",       // Model
		"3500",        // TokensIn
		"800",         // TokensOut
		"0.0300",      // Cost
		"8192",        // TokenBudget
		"2000",        // SystemPromptTokens
		"500",         // MemoryTokens
		"1000",        // HistoryTokens
		"depth 5",     // HistoryDepth
		"3",           // ToolCallCount
		"failures: 1", // ToolFailureCount
		"high",        // ComplexityLevel
		"false",       // Cached
	}

	for _, field := range requiredFields {
		if !strings.Contains(prompt, field) {
			t.Errorf("BuildTurnAnalysisPrompt missing expected field %q", field)
		}
	}
}

func TestBuildTurnAnalysisPrompt_IncludesHeuristicFindings(t *testing.T) {
	td := &TurnData{Model: "claude-3", TokensIn: 100, TokensOut: 50}
	tips := []Tip{
		{Severity: "warning", Category: "budget", RuleName: "BudgetPressure", Message: "Token budget is full."},
	}
	prompt := BuildTurnAnalysisPrompt(td, tips)
	if !strings.Contains(prompt, "BudgetPressure") {
		t.Error("prompt should contain heuristic rule name")
	}
	if !strings.Contains(prompt, "Heuristic findings:") {
		t.Error("prompt should contain heuristic findings header")
	}
}

func TestBuildTurnAnalysisPrompt_NoTips(t *testing.T) {
	td := &TurnData{Model: "claude-3", TokensIn: 100, TokensOut: 50}
	prompt := BuildTurnAnalysisPrompt(td, nil)
	if !strings.Contains(prompt, "No heuristic issues detected") {
		t.Error("prompt should state no issues when tips are empty")
	}
}

// ---------------------------------------------------------------------------
// BuildSessionAnalysisPrompt tests
// ---------------------------------------------------------------------------

func TestBuildSessionAnalysisPrompt_IncludesGradeAverages(t *testing.T) {
	turns := []TurnData{
		{Model: "gpt-4", TokensIn: 100, TokensOut: 50, Cost: 0.01},
		{Model: "gpt-4", TokensIn: 200, TokensOut: 100, Cost: 0.02},
	}
	grades := []SessionGrade{
		{TurnID: "t-1", Grade: 4},
		{TurnID: "t-2", Grade: 3},
	}
	prompt := BuildSessionAnalysisPrompt("sess-1", turns, nil, grades)
	if !strings.Contains(prompt, "3.5") {
		t.Error("prompt should contain grade average 3.5")
	}
	if !strings.Contains(prompt, "2 graded turns") {
		t.Error("prompt should indicate number of graded turns")
	}
}

func TestBuildSessionAnalysisPrompt_NoGrades(t *testing.T) {
	turns := []TurnData{{Model: "gpt-4", TokensIn: 100, TokensOut: 50, Cost: 0.01}}
	prompt := BuildSessionAnalysisPrompt("sess-1", turns, nil, nil)
	if strings.Contains(prompt, "quality grade") {
		t.Error("prompt should not mention quality grade when no grades exist")
	}
}

func TestBuildSessionAnalysisPrompt_IncludesSessionMetrics(t *testing.T) {
	turns := []TurnData{
		{Model: "gpt-4", TokensIn: 500, TokensOut: 200, Cost: 0.05},
		{Model: "claude-3", TokensIn: 300, TokensOut: 100, Cost: 0.03},
	}
	prompt := BuildSessionAnalysisPrompt("sess-2", turns, nil, nil)
	if !strings.Contains(prompt, "sess-2") {
		t.Error("prompt should contain session ID")
	}
	if !strings.Contains(prompt, "Turns: 2") {
		t.Error("prompt should contain turn count")
	}
	if !strings.Contains(prompt, "2 distinct") {
		t.Error("prompt should indicate distinct model count")
	}
}

// ---------------------------------------------------------------------------
// BuildHeuristicSummary tests
// ---------------------------------------------------------------------------

func TestBuildHeuristicSummary_AllSeverityLevels(t *testing.T) {
	tips := []Tip{
		{Severity: "critical", Category: "cost", RuleName: "CostQualityMismatch", Message: "Poor tradeoff.", Suggestion: "Reduce model tier."},
		{Severity: "warning", Category: "budget", RuleName: "BudgetPressure", Message: "Budget full.", Suggestion: "Trim system prompt."},
		{Severity: "info", Category: "memory", RuleName: "MemoryStarvation", Message: "Low memory.", Suggestion: "Increase budgets."},
	}
	summary := BuildHeuristicSummary(tips)

	if !strings.Contains(summary, "1 critical") {
		t.Error("summary should count critical tips")
	}
	if !strings.Contains(summary, "1 warnings") {
		t.Error("summary should count warnings")
	}
	if !strings.Contains(summary, "1 info") {
		t.Error("summary should count info tips")
	}
	for _, tip := range tips {
		if !strings.Contains(summary, tip.RuleName) {
			t.Errorf("summary missing rule name %q", tip.RuleName)
		}
		if !strings.Contains(summary, tip.Suggestion) {
			t.Errorf("summary missing suggestion for %q", tip.RuleName)
		}
	}
}

func TestBuildHeuristicSummary_NoTips(t *testing.T) {
	summary := BuildHeuristicSummary(nil)
	if !strings.Contains(summary, "No issues detected") {
		t.Error("empty tips should produce healthy message")
	}
}
