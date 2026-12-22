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
