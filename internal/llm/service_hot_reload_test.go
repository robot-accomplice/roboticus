package llm

import "testing"

func TestService_ApplyHotConfig_UpdatesRoutesAndBudgets(t *testing.T) {
	svc, err := NewService(ServiceConfig{
		Primary:               "local/model-a",
		Fallbacks:             []string{"cloud/model-b"},
		DailyInferenceBudget:  10.0,
		BackgroundBudgetShare: 0.2,
		BudgetWarnAt:          0.8,
	}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	svc.ApplyHotConfig("local/model-c", []string{"cloud/model-d", "cloud/model-e"}, 25.0, 0.3, 0.9)
	if got := svc.Primary(); got != "local/model-c" {
		t.Fatalf("Primary() = %q, want local/model-c", got)
	}
	if fb := svc.Fallbacks(); len(fb) != 2 || fb[0] != "cloud/model-d" || fb[1] != "cloud/model-e" {
		t.Fatalf("Fallbacks() = %v, want [cloud/model-d cloud/model-e]", fb)
	}
	if got := svc.getDailyInferenceBudget(); got != 25.0 {
		t.Fatalf("dailyInferenceBudget = %v, want 25.0", got)
	}
	if got := svc.getBackgroundBudgetShare(); got != 0.3 {
		t.Fatalf("backgroundBudgetShare = %v, want 0.3", got)
	}
	if got := svc.getBudgetWarnAt(); got != 0.9 {
		t.Fatalf("budgetWarnAt = %v, want 0.9", got)
	}
}
