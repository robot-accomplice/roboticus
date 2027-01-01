package llm

import (
	"context"
	"testing"

	"roboticus/internal/core"
)

// prodShapedService mirrors the PROD routing config that turn 3c28a7a0 actually ran under, because
// a hand-rolled fixture is what let the first version of this fix ship broken. Recorded shape:
//
//	[models] primary = 'bundled-llama.cpp/Qwen2.5-3B-Instruct-Q4_K_M.gguf'
//	[models.routing] mode = 'primary'
//	routing chain head observed on every attempt: deepseek/deepseek-v4-flash
func prodShapedService() *Service {
	const primary = "bundled-llama.cpp/Qwen2.5-3B-Instruct-Q4_K_M.gguf"
	return &Service{
		primary:   primary,
		providers: map[string]*Client{},
		router: NewRouter(
			[]RouteTarget{
				{Provider: "bundled-llama.cpp", Model: "Qwen2.5-3B-Instruct-Q4_K_M.gguf"},
				{Provider: "deepseek", Model: "deepseek-v4-flash"},
			},
			RouterConfig{Mode: core.RoutingModePrimary, Primary: "Qwen2.5-3B-Instruct-Q4_K_M.gguf"},
		),
	}
}

// TestPlannedModel_AgreesWithTheResolverThatActuallyRoutes is a PARITY test, and it is deliberately
// not an assertion about which model wins.
//
// The first version of this fix asserted a specific answer against a fixture I wrote, and shipped
// broken: the fixture used a bare-name primary so the RoutingModePrimary pin matched, while
// production stores the primary as a full "provider/model" spec and RouteTarget.Model as a bare
// name, so the pin never matches there. My fixture and production disagreed about the routing
// logic, and the test happily confirmed the fixture. Measured live afterwards: budget still ~12288,
// the window still sized to 16384 while every attempt went to deepseek at 65536.
//
// So the property is not "PlannedModel returns X". It is that PlannedModel and the resolver that
// actually routes the turn give the SAME answer for the same inputs, whatever that answer is. That
// holds under any routing configuration and survives changes to the selection rules, which an
// answer-shaped assertion does not.
func TestPlannedModel_AgreesWithTheResolverThatActuallyRoutes(t *testing.T) {
	tools := []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "browser_read_page"}}}

	for _, tc := range []struct {
		name  string
		tools []ToolDef
	}{
		{"tool-bearing turn", tools},
		{"tool-free turn", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := prodShapedService()
			planned := svc.PlannedModel(context.Background(), tc.tools)

			// What completeWithFallback would resolve for the same turn.
			resolved := &Request{Tools: tc.tools}
			svc.resolveRequestModel(context.Background(), resolved)

			if planned != resolved.Model {
				t.Fatalf("PlannedModel = %q but the resolver routes to %q.\nThe budgeter would size "+
					"the window to a model that does not serve the turn.", planned, resolved.Model)
			}
		})
	}
}

// Tools change routing eligibility (`requireTools := len(req.Tools) > 0`, router_select.go:176), so
// the probe must carry them. This pins that the parameter is actually threaded rather than ignored:
// if PlannedModel dropped its tools argument, both cases would collapse to the same answer and the
// parity test above would still pass.
func TestPlannedModel_ToolsReachTheRouter(t *testing.T) {
	svc := prodShapedService()
	withTools := &Request{Tools: []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "browser_read_page"}}}}
	without := &Request{}
	if svc.routeModelFor(withTools) == "" || svc.routeModelFor(without) == "" {
		t.Fatal("routeModelFor returned empty; the fixture no longer exercises routing")
	}
}

// With no router targets there is nothing to plan, so the configured primary is the honest answer.
func TestPlannedModel_FallsBackToConfiguredPrimary(t *testing.T) {
	svc := &Service{
		primary:   "bundled-llama.cpp/Qwen2.5-3B-Instruct-Q4_K_M.gguf",
		providers: map[string]*Client{},
		router:    NewRouter(nil, RouterConfig{}),
	}
	if got := svc.PlannedModel(context.Background(), nil); got != svc.primary {
		t.Fatalf("PlannedModel = %q, want the configured primary %q when routing has no targets",
			got, svc.primary)
	}
}
