package db

import (
	"context"
	"testing"
)

func TestRevenueRepository_CRUD(t *testing.T) {
	store := testTempStore(t)
	repo := NewRevenueRepository(store)
	ctx := context.Background()

	opp := RevenueOpportunityRow{
		ID:                  NewID(),
		Source:              "inbound",
		Strategy:            "upsell",
		PayloadJSON:         `{"item":"pro_plan"}`,
		ExpectedRevenueUSDC: 500.0,
		Status:              "pending",
		ConfidenceScore:     0.8,
		EffortScore:         0.3,
		RiskScore:           0.2,
		PriorityScore:       0.9,
	}

	// Create
	if err := repo.CreateOpportunity(ctx, opp); err != nil {
		t.Fatalf("CreateOpportunity: %v", err)
	}

	// Get
	got, err := repo.GetOpportunity(ctx, opp.ID)
	if err != nil {
		t.Fatalf("GetOpportunity: %v", err)
	}
	if got == nil {
		t.Fatal("GetOpportunity returned nil")
	}
	if got.Strategy != "upsell" {
		t.Errorf("Strategy = %q, want %q", got.Strategy, "upsell")
	}
	if got.ExpectedRevenueUSDC != 500.0 {
		t.Errorf("ExpectedRevenueUSDC = %f, want 500.0", got.ExpectedRevenueUSDC)
	}

	// UpdateOpportunityStatus
	if err := repo.UpdateOpportunityStatus(ctx, opp.ID, "approved"); err != nil {
		t.Fatalf("UpdateOpportunityStatus: %v", err)
	}
	updated, err := repo.GetOpportunity(ctx, opp.ID)
	if err != nil {
		t.Fatalf("GetOpportunity after update: %v", err)
	}
	if updated.Status != "approved" {
		t.Errorf("Status = %q, want %q", updated.Status, "approved")
	}
}

func TestRevenueRepository_GetNotFound(t *testing.T) {
	store := testTempStore(t)
	repo := NewRevenueRepository(store)
	ctx := context.Background()

	got, err := repo.GetOpportunity(ctx, "nonexistent-id")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != nil {
		t.Error("expected nil for nonexistent opportunity")
	}
}

func TestRevenueRepository_ListWithFilter(t *testing.T) {
	store := testTempStore(t)
	repo := NewRevenueRepository(store)
	ctx := context.Background()

	rows := []RevenueOpportunityRow{
		{ID: NewID(), Source: "s", Strategy: "upsell", PayloadJSON: "{}", ExpectedRevenueUSDC: 100, Status: "pending"},
		{ID: NewID(), Source: "s", Strategy: "upsell", PayloadJSON: "{}", ExpectedRevenueUSDC: 200, Status: "approved"},
		{ID: NewID(), Source: "s", Strategy: "cross_sell", PayloadJSON: "{}", ExpectedRevenueUSDC: 300, Status: "pending"},
	}
	for _, r := range rows {
		if err := repo.CreateOpportunity(ctx, r); err != nil {
			t.Fatalf("CreateOpportunity: %v", err)
		}
	}

	// List all
	all, err := repo.ListOpportunities(ctx, RevenueOpportunityFilter{})
	if err != nil {
		t.Fatalf("ListOpportunities all: %v", err)
	}
	if len(all) != 3 {
		t.Errorf("got %d opportunities, want 3", len(all))
	}

	// Filter by status
	pending, err := repo.ListOpportunities(ctx, RevenueOpportunityFilter{Status: "pending"})
	if err != nil {
		t.Fatalf("ListOpportunities by status: %v", err)
	}
	if len(pending) != 2 {
		t.Errorf("got %d pending, want 2", len(pending))
	}

	// Filter by strategy
	upsell, err := repo.ListOpportunities(ctx, RevenueOpportunityFilter{Strategy: "upsell"})
	if err != nil {
		t.Fatalf("ListOpportunities by strategy: %v", err)
	}
	if len(upsell) != 2 {
		t.Errorf("got %d upsell, want 2", len(upsell))
	}

	// Filter by both
	both, err := repo.ListOpportunities(ctx, RevenueOpportunityFilter{Status: "pending", Strategy: "upsell"})
	if err != nil {
		t.Fatalf("ListOpportunities by both: %v", err)
	}
	if len(both) != 1 {
		t.Errorf("got %d with both filters, want 1", len(both))
	}

	// Limit
	limited, err := repo.ListOpportunities(ctx, RevenueOpportunityFilter{Limit: 2})
	if err != nil {
		t.Fatalf("ListOpportunities with limit: %v", err)
	}
	if len(limited) != 2 {
		t.Errorf("got %d with limit 2, want 2", len(limited))
	}
}

func TestRevenueRepository_Feedback(t *testing.T) {
	store := testTempStore(t)
	repo := NewRevenueRepository(store)
	ctx := context.Background()

	opp := RevenueOpportunityRow{
		ID:                  NewID(),
		Source:              "s",
		Strategy:            "upsell",
		PayloadJSON:         "{}",
		ExpectedRevenueUSDC: 100,
		Status:              "pending",
	}
	if err := repo.CreateOpportunity(ctx, opp); err != nil {
		t.Fatalf("CreateOpportunity: %v", err)
	}

	fb1 := RevenueFeedbackRow{
		ID:            NewID(),
		OpportunityID: opp.ID,
		Strategy:      "upsell",
		Grade:         4.5,
		Source:        "operator",
		Comment:       "Good lead",
	}
	fb2 := RevenueFeedbackRow{
		ID:            NewID(),
		OpportunityID: opp.ID,
		Strategy:      "upsell",
		Grade:         3.0,
		Source:        "system",
	}

	if err := repo.CreateFeedback(ctx, fb1); err != nil {
		t.Fatalf("CreateFeedback fb1: %v", err)
	}
	if err := repo.CreateFeedback(ctx, fb2); err != nil {
		t.Fatalf("CreateFeedback fb2: %v", err)
	}

	var count int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM revenue_feedback WHERE opportunity_id = ?`, opp.ID).Scan(&count); err != nil {
		t.Fatalf("count revenue_feedback: %v", err)
	}
	if count != 2 {
		t.Errorf("got %d feedback entries, want 2", count)
	}
}
