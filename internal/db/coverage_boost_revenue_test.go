// Code organization: test file split by responsibility (~500-line cap).
package db

import (
	"context"
	"testing"
)

// --- Revenue Accounting Repository ---

func TestRevenueAccountingRepository_RecordAndSum(t *testing.T) {
	store := openTestStore(t)
	repo := NewRevenueAccountingRepository(store)
	ctx := context.Background()

	_ = repo.RecordTransaction(ctx, "opp-1", "income", 100.50)
	_ = repo.RecordTransaction(ctx, "opp-2", "income", 49.50)
	_ = repo.RecordTransaction(ctx, "opp-3", "expense", 25.00)

	sum, err := repo.SumByType(ctx, "income")
	if err != nil {
		t.Fatalf("SumByType: %v", err)
	}
	if sum != 150.0 {
		t.Errorf("income sum = %f, want 150.0", sum)
	}

	sum, err = repo.SumByType(ctx, "expense")
	if err != nil {
		t.Fatalf("SumByType expense: %v", err)
	}
	if sum != 25.0 {
		t.Errorf("expense sum = %f, want 25.0", sum)
	}

	// Empty type returns 0.
	sum, err = repo.SumByType(ctx, "nonexistent")
	if err != nil {
		t.Fatalf("SumByType nonexistent: %v", err)
	}
	if sum != 0.0 {
		t.Errorf("nonexistent sum = %f, want 0.0", sum)
	}
}

// --- Revenue Feedback Repository ---

func TestRevenueFeedbackRepository_RecordAndList(t *testing.T) {
	store := openTestStore(t)
	repo := NewRevenueFeedbackRepository(store)
	ctx := context.Background()

	// Create an opportunity first.
	revRepo := NewRevenueRepository(store)
	opp := RevenueOpportunityRow{
		ID:       "opp-fb-1",
		Source:   "api",
		Strategy: "arbitrage",
		Status:   "qualified",
	}
	_ = revRepo.CreateOpportunity(ctx, opp)

	err := repo.RecordFeedback(ctx, "opp-fb-1", "A", "excellent work")
	if err != nil {
		t.Fatalf("RecordFeedback: %v", err)
	}

	err = repo.RecordFeedback(ctx, "opp-fb-1", "B", "needs improvement")
	if err != nil {
		t.Fatalf("RecordFeedback 2: %v", err)
	}

	feedback, err := repo.ListByOpportunity(ctx, "opp-fb-1")
	if err != nil {
		t.Fatalf("ListByOpportunity: %v", err)
	}
	if len(feedback) != 2 {
		t.Fatalf("expected 2, got %d", len(feedback))
	}
}

func TestRevenueFeedbackRepository_ListEmpty(t *testing.T) {
	store := openTestStore(t)
	repo := NewRevenueFeedbackRepository(store)
	ctx := context.Background()

	feedback, err := repo.ListByOpportunity(ctx, "nonexistent")
	if err != nil {
		t.Fatalf("ListByOpportunity: %v", err)
	}
	if len(feedback) != 0 {
		t.Errorf("expected 0, got %d", len(feedback))
	}
}

// --- Revenue Introspection Repository ---

func TestRevenueIntrospectionRepository_OpportunitySummary(t *testing.T) {
	store := openTestStore(t)
	introRepo := NewRevenueIntrospectionRepository(store)
	revRepo := NewRevenueRepository(store)
	ctx := context.Background()

	_ = revRepo.CreateOpportunity(ctx, RevenueOpportunityRow{
		ID: "opp-intro-1", Source: "api", Strategy: "arb", Status: "qualified",
		ExpectedRevenueUSDC: 100.0,
	})
	_ = revRepo.CreateOpportunity(ctx, RevenueOpportunityRow{
		ID: "opp-intro-2", Source: "api", Strategy: "arb", Status: "qualified",
		ExpectedRevenueUSDC: 200.0,
	})
	_ = revRepo.CreateOpportunity(ctx, RevenueOpportunityRow{
		ID: "opp-intro-3", Source: "api", Strategy: "lending", Status: "settled",
		ExpectedRevenueUSDC: 50.0,
	})

	summary, err := introRepo.OpportunitySummary(ctx)
	if err != nil {
		t.Fatalf("OpportunitySummary: %v", err)
	}
	if summary["qualified"] != 2 {
		t.Errorf("qualified = %d, want 2", summary["qualified"])
	}
	if summary["settled"] != 1 {
		t.Errorf("settled = %d, want 1", summary["settled"])
	}
}

func TestRevenueIntrospectionRepository_RevenueByStrategy(t *testing.T) {
	store := openTestStore(t)
	introRepo := NewRevenueIntrospectionRepository(store)
	revRepo := NewRevenueRepository(store)
	ctx := context.Background()

	_ = revRepo.CreateOpportunity(ctx, RevenueOpportunityRow{
		ID: "opp-strat-1", Source: "api", Strategy: "arb", Status: "qualified",
		ExpectedRevenueUSDC: 100.0,
	})
	_ = revRepo.CreateOpportunity(ctx, RevenueOpportunityRow{
		ID: "opp-strat-2", Source: "api", Strategy: "arb", Status: "qualified",
		ExpectedRevenueUSDC: 200.0,
	})

	byStrategy, err := introRepo.RevenueByStrategy(ctx)
	if err != nil {
		t.Fatalf("RevenueByStrategy: %v", err)
	}
	if byStrategy["arb"] != 300.0 {
		t.Errorf("arb total = %f, want 300.0", byStrategy["arb"])
	}
}

func TestRevenueIntrospectionRepository_Empty(t *testing.T) {
	store := openTestStore(t)
	introRepo := NewRevenueIntrospectionRepository(store)
	ctx := context.Background()

	summary, err := introRepo.OpportunitySummary(ctx)
	if err != nil {
		t.Fatalf("OpportunitySummary: %v", err)
	}
	if len(summary) != 0 {
		t.Errorf("expected empty, got %v", summary)
	}
}

// --- Revenue Scoring Repository ---

func TestRevenueScoringRepository_UpdateAndTopScored(t *testing.T) {
	store := openTestStore(t)
	scoringRepo := NewRevenueScoringRepository(store)
	revRepo := NewRevenueRepository(store)
	ctx := context.Background()

	_ = revRepo.CreateOpportunity(ctx, RevenueOpportunityRow{
		ID: "opp-score-1", Source: "api", Strategy: "arb", Status: "qualified",
	})
	_ = revRepo.CreateOpportunity(ctx, RevenueOpportunityRow{
		ID: "opp-score-2", Source: "api", Strategy: "lending", Status: "qualified",
	})

	err := scoringRepo.UpdateScore(ctx, "opp-score-1", 85.0)
	if err != nil {
		t.Fatalf("UpdateScore: %v", err)
	}
	err = scoringRepo.UpdateScore(ctx, "opp-score-2", 92.0)
	if err != nil {
		t.Fatalf("UpdateScore 2: %v", err)
	}

	top, err := scoringRepo.TopScored(ctx, 5)
	if err != nil {
		t.Fatalf("TopScored: %v", err)
	}
	if len(top) < 2 {
		t.Fatalf("expected >= 2, got %d", len(top))
	}
	// Highest score first.
	if top[0].PriorityScore != 92.0 {
		t.Errorf("top[0].PriorityScore = %f, want 92.0", top[0].PriorityScore)
	}
}

func TestRevenueScoringRepository_TopScoredEmpty(t *testing.T) {
	store := openTestStore(t)
	repo := NewRevenueScoringRepository(store)
	ctx := context.Background()

	top, err := repo.TopScored(ctx, 5)
	if err != nil {
		t.Fatalf("TopScored: %v", err)
	}
	if len(top) != 0 {
		t.Errorf("expected 0, got %d", len(top))
	}
}

// --- Revenue Strategy Repository ---

func TestRevenueStrategyRepository_Summary(t *testing.T) {
	store := openTestStore(t)
	stratRepo := NewRevenueStrategyRepository(store)
	revRepo := NewRevenueRepository(store)
	ctx := context.Background()

	_ = revRepo.CreateOpportunity(ctx, RevenueOpportunityRow{
		ID: "opp-str-1", Source: "api", Strategy: "arb", Status: "qualified", PriorityScore: 80,
	})
	_ = revRepo.CreateOpportunity(ctx, RevenueOpportunityRow{
		ID: "opp-str-2", Source: "api", Strategy: "arb", Status: "qualified", PriorityScore: 60,
	})
	_ = revRepo.CreateOpportunity(ctx, RevenueOpportunityRow{
		ID: "opp-str-3", Source: "api", Strategy: "lending", Status: "qualified", PriorityScore: 90,
	})

	stats, err := stratRepo.StrategySummary(ctx)
	if err != nil {
		t.Fatalf("StrategySummary: %v", err)
	}
	if len(stats) < 2 {
		t.Fatalf("expected >= 2 strategies, got %d", len(stats))
	}
	// Verify lending (avg 90) is above arb (avg 70).
	if stats[0].Strategy != "lending" {
		t.Errorf("expected lending first (highest avg), got %s", stats[0].Strategy)
	}
}

func TestRevenueStrategyRepository_Empty(t *testing.T) {
	store := openTestStore(t)
	repo := NewRevenueStrategyRepository(store)
	ctx := context.Background()

	stats, err := repo.StrategySummary(ctx)
	if err != nil {
		t.Fatalf("StrategySummary: %v", err)
	}
	if len(stats) != 0 {
		t.Errorf("expected 0, got %d", len(stats))
	}
}
