package llm

import (
	"context"
	"strings"
	"testing"

	"kopos/internal/testutil"
)

func TestInferenceBudget_BackgroundShareStopsCronWhileInteractivePasses(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Seed $3.00 of cron spend today against a $10.00 daily ceiling with 25% ($2.50) background share.
	_, err := store.ExecContext(ctx,
		`INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, tier, latency_ms, quality_score, escalation, turn_id, cached, source, job_id, created_at)
		 VALUES ('c1', 'p/m', 'p', 100, 100, 3.00, 'cloud', 10, 1.0, 0, 't1', 0, 'cron', 'job-nightly', datetime('now'))`)
	if err != nil {
		t.Fatalf("seed inference_costs: %v", err)
	}

	warnings := 0
	svc := &Service{
		store:                 store,
		dailyInferenceBudget:  10.0,
		backgroundBudgetShare: 0.25,
		budgetWarnAt:          0.20,
		onBudgetWarning: func(spent, budget float64) {
			warnings++
		},
	}

	// Cron call must be refused because $3.00 >= $2.50 background share.
	cronCtx := WithCostSource(ctx, CostSourceCron, "job-nightly")
	if err := svc.checkInferenceBudget(cronCtx, svc.dailyInferenceBudget); err == nil {
		t.Fatal("expected cron call to be refused at background share cap")
	} else if !strings.Contains(err.Error(), "background inference budget share") {
		t.Fatalf("unexpected error: %v", err)
	}

	// Subagent call shares the same background pool and must also be refused.
	subCtx := WithCostSource(ctx, CostSourceSubagent, "sub-1")
	if err := svc.checkInferenceBudget(subCtx, svc.dailyInferenceBudget); err == nil {
		t.Fatal("expected subagent call to be refused at background share cap")
	}

	// Interactive call keeps the full $10.00 ceiling and must still pass.
	if err := svc.checkInferenceBudget(ctx, svc.dailyInferenceBudget); err != nil {
		t.Fatalf("interactive call should still pass below global ceiling, got: %v", err)
	}

	// Warning threshold ($2.00) must fire exactly once per day across all three checks.
	if warnings != 1 {
		t.Fatalf("budget warnings = %d, want 1 (once per day)", warnings)
	}
}
