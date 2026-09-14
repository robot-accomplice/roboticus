package pipeline

import "testing"

// BudgetTierIsCeiling changes what a preset's BudgetTier MEANS, so which presets set it is a
// product decision and not an implementation detail. Pinned here because the failure is silent in
// both directions: set it on a conversational preset and long chats quietly lose history, memory
// and evidence to a tier the model could easily exceed; leave it off cron and a scheduled task is
// handed the whole window of whatever model answered, which is how a cron turn came to assemble
// 20268 tokens for a 16384-token host.
func TestBudgetTierIsCeiling_OnlyScheduledTurnsDeclareOne(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  Config
		want bool
	}{
		{"cron", PresetCron(), true},
		{"api", PresetAPI(), false},
		{"benchmark", PresetBenchmark(), false},
	} {
		if got := tc.cfg.BudgetTierIsCeiling; got != tc.want {
			t.Errorf("%s preset: BudgetTierIsCeiling = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The ceiling must be the operator's configured number, not a constant introduced alongside the
// flag: an operator who raises L0 must see cron's ceiling move with it.
func TestBudgetTierIsCeiling_ResolvesToTheOperatorsTierBudget(t *testing.T) {
	cfg := PresetCron()
	cfg.BudgetTokens = [4]int{4242, 8000, 16000, 32000}
	if got := cfg.ResolveBudget(); got != 4242 {
		t.Fatalf("cron ceiling = %d, want the configured L0 of 4242", got)
	}
}
