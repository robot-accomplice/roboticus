package llm

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/testutil"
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

func TestCostSourceBackground_PreservedAndRecordsLocalCacheN(t *testing.T) {
	ctx := WithCostSource(context.Background(), CostSourceBackground, "memory_fact_extraction")
	src, job := CostSourceFromContext(ctx)
	if src != CostSourceBackground || job != "memory_fact_extraction" {
		t.Fatalf("CostSourceFromContext = (%q, %q), want (%q, %q)", src, job, CostSourceBackground, "memory_fact_extraction")
	}
	if !isBackgroundCostSource(CostSourceBackground) {
		t.Fatal("CostSourceBackground must count as a background cost source")
	}

	store := testutil.TempStore(t)
	svc := &Service{
		store: store,
		providers: map[string]*Client{
			"llama-cpp": {provider: &Provider{Name: "llama-cpp", IsLocal: true}},
		},
	}
	resp := &Response{
		ID:    "resp-local-1",
		Model: "gemma-4",
		Usage: Usage{InputTokens: 10000, OutputTokens: 200},
	}
	raw := []byte(`{"timings":{"cache_n":8500,"prompt_n":1500,"prompt_ms":100,"predicted_n":200,"predicted_ms":500}}`)
	if tmg, ok := ParseRuntimeTimings(raw); ok && tmg.CacheN > 0 {
		resp.Usage.CacheReadTokens = tmg.CacheN
	}
	svc.recordCostWithMeta(ctx, "llama-cpp", resp, CostMetadata{TurnID: "turn-local-1", Latency: 1200})

	var gotSrc, gotJob string
	var gotCache int
	if err := store.QueryRowContext(context.Background(),
		`SELECT source, COALESCE(job_id, ''), cache_read_tokens FROM inference_costs WHERE turn_id = 'turn-local-1'`,
	).Scan(&gotSrc, &gotJob, &gotCache); err != nil {
		t.Fatalf("query inference_costs: %v", err)
	}
	if gotSrc != CostSourceBackground || gotJob != "memory_fact_extraction" || gotCache != 8500 {
		t.Fatalf("recorded (source=%q, job=%q, cache_read_tokens=%d), want (%q, %q, 8500)",
			gotSrc, gotJob, gotCache, CostSourceBackground, "memory_fact_extraction")
	}
}
