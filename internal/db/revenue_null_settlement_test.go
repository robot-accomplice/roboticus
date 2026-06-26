package db

import (
	"context"
	"testing"
)

// TestListOpportunitiesNullSettlementFloats pins #14: an UNSETTLED opportunity has NULL
// settlement financials (net_profit_usdc / retained_earnings_usdc / settled_amount_usdc).
// Before the fix those NULLs were scanned into plain float64 and rows.Scan failed with
// "converting NULL to float64", 500'ing the LIST endpoint for any non-empty dataset.
func TestListOpportunitiesNullSettlementFloats(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if _, err := store.ExecContext(ctx,
		`INSERT INTO revenue_opportunities
		   (id, source, strategy, payload_json, expected_revenue_usdc, status, created_at, updated_at,
		    attributable_costs_usdc, tax_rate, tax_amount_usdc, confidence_score, effort_score, risk_score,
		    priority_score, recommended_approved)
		 VALUES ('op-null','src','strat','{}',1.0,'qualified','2026-06-26 00:00:00','2026-06-26 00:00:00',
		    0,0,0,0.5,0.2,0.1,0.7,0)`); err != nil {
		t.Fatal(err)
	}

	repo := NewRevenueRepository(store)
	rows, err := repo.ListOpportunities(ctx, RevenueOpportunityFilter{})
	if err != nil {
		t.Fatalf("ListOpportunities must not fail on NULL settlement floats (#14): %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 opportunity, got %d", len(rows))
	}
	if rows[0].NetProfitUSDC != 0 || rows[0].RetainedEarningsUSDC != 0 {
		t.Errorf("NULL settlement floats must default to 0, got net=%v retained=%v", rows[0].NetProfitUSDC, rows[0].RetainedEarningsUSDC)
	}

	// The by-id path shares the scanner now — it must also tolerate the NULL row.
	if _, err := repo.GetOpportunity(ctx, "op-null"); err != nil {
		t.Fatalf("GetOpportunity must also tolerate NULL settlement floats: %v", err)
	}
}
