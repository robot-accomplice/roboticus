package llm

import (
	"context"
	"testing"
)

// TestPlannedModel_ReportsTheRoutedModelNotTheConfiguredPrimary is the context-budget correctness
// property, stated where the answer lives.
//
// The budgeter must size the window to the model that will actually serve the turn. It used to be
// handed llm.Service.Primary(), which is the CONFIGURED primary and not a claim about routing at
// all. Recorded consequence (turn 3c28a7a0, 2026-08-10, prod state.db):
//
//	model_attempt_started: deepseek-v4-flash x73 (pipeline), fallback_triggered x0
//	routing chain head:    deepseek/deepseek-v4-flash   (the bundled 3B was LAST of five)
//	window used to budget: 16384 (the bundled 3B's ctx-size) -> budget 12288
//	window that was right: 65536 (deepseek)               -> budget 49152
//
// Every attempt went to a 65k model while the turn was budgeted for a 16k one, so a 10,704-token
// preamble that should have been 22% of the budget was 87% of it. The routing chain is built
// BEFORE the attempt and its head was deepseek every single time, so the correct answer was
// available and a different, unrelated field was read instead.
func TestPlannedModel_ReportsTheRoutedModelNotTheConfiguredPrimary(t *testing.T) {
	svc := &Service{
		primary:   "bundled-llama.cpp/Qwen2.5-3B-Instruct-Q4_K_M.gguf",
		providers: map[string]*Client{},
		router: NewRouter(
			[]RouteTarget{{Provider: "deepseek", Model: "deepseek-v4-flash"}},
			RouterConfig{},
		),
	}

	got := svc.PlannedModel(context.Background())
	if want := "deepseek/deepseek-v4-flash"; got != want {
		t.Fatalf("PlannedModel = %q, want %q: the budgeter must size the window to the model that "+
			"will serve the turn, not to the configured primary", got, want)
	}
}

// With no router targets there is nothing to plan, so the configured primary is the honest answer
// and the budgeter keeps its existing behaviour rather than sizing to an empty spec.
func TestPlannedModel_FallsBackToConfiguredPrimary(t *testing.T) {
	svc := &Service{
		primary:   "bundled-llama.cpp/Qwen2.5-3B-Instruct-Q4_K_M.gguf",
		providers: map[string]*Client{},
		router:    NewRouter(nil, RouterConfig{}),
	}
	if got := svc.PlannedModel(context.Background()); got != svc.primary {
		t.Fatalf("PlannedModel = %q, want the configured primary %q when routing has no targets",
			got, svc.primary)
	}
}
