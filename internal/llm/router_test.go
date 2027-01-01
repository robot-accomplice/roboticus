package llm

import (
	"roboticus/internal/core"
	"testing"
)

func TestEstimateComplexity_SimpleGreeting(t *testing.T) {
	req := &Request{
		Messages: []Message{{Role: "user", Content: "hello"}},
	}
	c := estimateComplexity(req)
	if c >= 0.2 {
		t.Errorf("simple greeting should be low complexity, got %f", c)
	}
}

func TestEstimateComplexity_HonorsSemanticTaskComplexityWithoutKeywords(t *testing.T) {
	complexReq := &Request{
		Messages:       []Message{{Role: "user", Content: "ok"}},
		TaskComplexity: "complex",
	}
	if got := estimateComplexity(complexReq); got < 0.7 {
		t.Fatalf("expected TaskComplexity=complex to score >= 0.7, got %f", got)
	}
	simpleReq := &Request{
		Messages:       []Message{{Role: "user", Content: "analyze and refactor the architecture security trade-offs"}},
		Tools:          []ToolDef{{Function: ToolFuncDef{Name: "read_file"}}},
		TaskComplexity: "simple",
	}
	if got := estimateComplexity(simpleReq); got >= 0.2 {
		t.Fatalf("expected TaskComplexity=simple to score < 0.2 regardless of words, got %f", got)
	}
}

func TestEstimateComplexity_LongWithTools(t *testing.T) {
	req := &Request{
		Messages: []Message{
			{Role: "system", Content: "You are a helpful assistant."},
			{Role: "user", Content: "Please analyze this codebase and refactor the authentication module to use OAuth2 instead of session tokens. Consider the security implications and performance trade-offs."},
		},
		Tools: []ToolDef{
			{Function: ToolFuncDef{Name: "read_file"}},
			{Function: ToolFuncDef{Name: "write_file"}},
			{Function: ToolFuncDef{Name: "search"}},
			{Function: ToolFuncDef{Name: "run_tests"}},
			{Function: ToolFuncDef{Name: "git_diff"}},
			{Function: ToolFuncDef{Name: "lint"}},
		},
	}
	c := estimateComplexity(req)
	if c < 0.3 {
		t.Errorf("complex request with tools should be high complexity, got %f", c)
	}
}

func TestTierForComplexity(t *testing.T) {
	tests := []struct {
		complexity Complexity
		want       ModelTier
	}{
		{0.0, TierSmall},
		{0.1, TierSmall},
		{0.2, TierMedium},
		{0.4, TierLarge},
		{0.7, TierFrontier},
		{1.0, TierFrontier},
	}
	for _, tt := range tests {
		got := tierForComplexity(tt.complexity)
		if got != tt.want {
			t.Errorf("tierForComplexity(%f) = %d, want %d", tt.complexity, got, tt.want)
		}
	}
}

func TestRouter_SelectsCorrectTier(t *testing.T) {
	targets := []RouteTarget{
		{Model: "gpt-4o-mini", Provider: "openai", Tier: TierSmall, Cost: 0.001},
		{Model: "gpt-4o", Provider: "openai", Tier: TierLarge, Cost: 0.01},
		{Model: "claude-opus", Provider: "anthropic", Tier: TierFrontier, Cost: 0.05},
	}
	router := NewRouter(targets, RouterConfig{CostAware: true})

	// Simple request should route to small model.
	simple := &Request{Messages: []Message{{Role: "user", Content: "hi"}}}
	selected := router.Select(simple)
	if selected.Model != "gpt-4o-mini" {
		t.Errorf("simple request should route to small model, got %s", selected.Model)
	}
}

func TestRouter_FallsUpward(t *testing.T) {
	targets := []RouteTarget{
		{Model: "big-model", Provider: "provider-a", Tier: TierFrontier, Cost: 0.05},
	}
	router := NewRouter(targets, RouterConfig{})

	// Even a simple request should get the frontier model if it's all we have.
	req := &Request{Messages: []Message{{Role: "user", Content: "hi"}}}
	selected := router.Select(req)
	if selected.Model != "big-model" {
		t.Errorf("should fall upward to available model, got %s", selected.Model)
	}
}

func TestFilterProfilesForCapabilityEvidence_ToolBearingPrefersObservedToolUse(t *testing.T) {
	profiles := []ModelProfile{
		{Model: "under-evidenced", CapabilityEvidence: "unproven_for_intent"},
		{Model: "observed", CapabilityEvidence: "observed_for_intent"},
		{Model: "unexercised", CapabilityEvidence: "unexercised"},
	}
	req := &Request{Tools: []ToolDef{{Function: ToolFuncDef{Name: "list_tools"}}}}
	got := filterProfilesForCapabilityEvidence(profiles, req, 5)
	if len(got) != 1 || got[0].Model != "observed" {
		t.Fatalf("filtered profiles = %#v, want only observed candidate", got)
	}
}

func TestFilterProfilesForCapabilityEvidence_PrefersSufficientIntentEvidence(t *testing.T) {
	profiles := []ModelProfile{
		{Model: "thin-intent", CapabilityEvidence: "observed_for_intent", IntentObservationCount: 2},
		{Model: "sufficient-intent", CapabilityEvidence: "observed_for_intent", IntentObservationCount: 5},
		{Model: "unexercised", CapabilityEvidence: "unexercised"},
	}
	req := &Request{Tools: []ToolDef{{Function: ToolFuncDef{Name: "list_tools"}}}}
	got := filterProfilesForCapabilityEvidence(profiles, req, 5)
	if len(got) != 1 || got[0].Model != "sufficient-intent" {
		t.Fatalf("filtered profiles = %#v, want sufficient intent candidate only", got)
	}
}

func TestFilterProfilesForCapabilityEvidence_NoObservedIntentUseKeepsGenericEvidence(t *testing.T) {
	profiles := []ModelProfile{
		{Model: "under-evidenced", CapabilityEvidence: "unproven_for_intent"},
		{Model: "unexercised", CapabilityEvidence: "unexercised"},
	}
	req := &Request{Tools: []ToolDef{{Function: ToolFuncDef{Name: "list_tools"}}}}
	got := filterProfilesForCapabilityEvidence(profiles, req, 5)
	if len(got) != 1 || got[0].Model != "under-evidenced" {
		t.Fatalf("filtered profiles = %#v, want generic exercised candidate only", got)
	}
}

// TestSelect_LocalFirstPrefersLocalRegardlessOfPosition proves the routing PREFERENCE
// is already dynamic: with local-first on, a local candidate is selected by LOCALITY,
// not by its position in the candidate list. The local sidecar is listed LAST (the
// "last-resort" fallback position) yet is still selected over the cloud route — so a
// runtime-enabled local host needs no reboot to be preferred, only to be a candidate.
func TestSelect_LocalFirstPrefersLocalRegardlessOfPosition(t *testing.T) {
	cloud := RouteTarget{Model: "gpt-4o", Provider: "openai", Tier: TierSmall, OrchestratorEligible: true, SubagentEligible: true}
	local := RouteTarget{Model: BundledChatGGUF.File, Provider: SidecarChatProviderName, Tier: TierSmall, IsLocal: true, OrchestratorEligible: true, SubagentEligible: true}
	r := NewRouter([]RouteTarget{cloud, local}, RouterConfig{LocalFirst: true})
	req := &Request{Messages: []Message{{Role: "user", Content: "hello"}}}
	if got := r.Select(req); got.Provider != SidecarChatProviderName {
		t.Fatalf("local-first should pick the local route regardless of position, got %s/%s", got.Provider, got.Model)
	}
}

// A configured primary pin must beat every scoring input.
//
// Encodes WHY, and this is the defect it pins: models.routing.mode was a VALIDATED
// enum that reached config validation and stopped there. RouterConfig never carried
// it, so `mode = "primary"` silently did nothing and cost/latency/tier scoring
// picked the model anyway. An operator naming one model is stating intent, not
// offering a hint. The cheap-but-worse target here would win on score, so if the
// wiring is ever dropped again this test fails rather than degrading quietly.
func TestSelect_PrimaryModePinBeatsScoring(t *testing.T) {
	targets := []RouteTarget{
		{Model: "cheap-fast", Tier: TierSmall, Cost: 1},
		{Model: "pinned-primary", Tier: TierLarge, Cost: 100},
	}
	r := NewRouter(targets, RouterConfig{
		Mode:      core.RoutingModePrimary,
		Primary:   "pinned-primary",
		CostAware: true,
	})

	got := r.Select(&Request{Messages: []Message{{Role: "user", Content: "hi"}}})
	if got.Model != "pinned-primary" {
		t.Fatalf("Select() = %q, want the pinned primary; a pin must outrank scoring", got.Model)
	}
}

// Without the primary mode, scoring stays in charge. Encodes WHY: the pin must be
// opt-in, or every other routing mode becomes dead config.
func TestSelect_WithoutPrimaryModeScoringStillDecides(t *testing.T) {
	targets := []RouteTarget{
		{Model: "cheap-fast", Tier: TierSmall, Cost: 1},
		{Model: "pinned-primary", Tier: TierLarge, Cost: 100},
	}
	r := NewRouter(targets, RouterConfig{
		Mode:      core.RoutingModeAuto,
		Primary:   "pinned-primary",
		CostAware: true,
	})

	if got := r.Select(&Request{Messages: []Message{{Role: "user", Content: "hi"}}}); got.Model == "" {
		t.Fatal("Select() returned an empty target under auto mode")
	}
}

// Characterisation: what does the primary pin actually bypass?
// Not an approval of the behaviour, a measurement of it.
func TestSelect_PrimaryPinBypassSurface(t *testing.T) {
	t.Run("un-exercised model is still selected", func(t *testing.T) {
		r := NewRouter([]RouteTarget{
			{Model: "well-exercised", Tier: TierSmall},
			{Model: "never-exercised", Tier: TierLarge},
		}, RouterConfig{Mode: core.RoutingModePrimary, Primary: "never-exercised"})
		if got := r.Select(&Request{}); got.Model != "never-exercised" {
			t.Fatalf("got %q, want the pin honoured despite no evidence", got.Model)
		}
	})

	t.Run("policy-disabled model is not selected", func(t *testing.T) {
		r := NewRouter([]RouteTarget{
			{Model: "healthy", Tier: TierSmall},
			{Model: "banned", Tier: TierLarge, State: ModelStateDisabled},
		}, RouterConfig{Mode: core.RoutingModePrimary, Primary: "banned"})
		if got := r.Select(&Request{}).Model; got == "banned" {
			t.Fatal("the pin lifted a ban the operator recorded; the ban must win")
		}
	})

}

// A pin must lose to a ban, and the turn must still route.
//
// Encodes WHY: the pin outranks scoring because scoring is preference, but a ban is
// the operator's recorded judgement that the model must not take live traffic.
// Honouring the pin there would cross a decision they justified, and failing the
// turn would punish them for an incoherence they can only fix out of band. Falling
// through to the next eligible route keeps work moving while the conflict is raised
// at startup and in the UI.
func TestSelect_BannedPrimaryFallsThroughToNextEligible(t *testing.T) {
	r := NewRouter([]RouteTarget{
		{Model: "banned-primary", Tier: TierLarge, State: ModelStateDisabled},
		{Model: "next-in-line", Tier: TierLarge},
	}, RouterConfig{Mode: core.RoutingModePrimary, Primary: "banned-primary"})

	got := r.Select(&Request{})
	if got.Model == "banned-primary" {
		t.Fatal("a banned model was selected because it was pinned; the ban must win")
	}
	if got.Model != "next-in-line" {
		t.Fatalf("Select() = %q, want the next eligible route", got.Model)
	}
}

// A pinned model must not take a TOOL turn it cannot serve.
//
// Encodes WHY: assessTargetsForRequest already refuses to route a tool turn to a
// non-tool model even when nothing else is eligible, because that request is a
// guaranteed "does not support tools" 400 and failing honestly beats a certain
// failure. A pin expresses a preference between workable models; it cannot make a
// model capable of something it does not implement, so it must not be allowed to
// re-enter a turn that filter exists to block.
func TestSelect_PinDoesNotForceToolTurnOntoNonToolModel(t *testing.T) {
	r := NewRouter([]RouteTarget{
		{Model: "no-tools", Tier: TierLarge},
		{Model: "tool-capable", Tier: TierLarge},
	}, RouterConfig{Mode: core.RoutingModePrimary, Primary: "no-tools"})
	r.SetToolSupportPolicy(nil, []string{"no-tools"})

	got := r.Select(&Request{Tools: []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "read_file"}}}})
	if got.Model == "no-tools" {
		t.Fatalf("pin routed a tool turn to a tool-incapable model (%q); that request is a "+
			"guaranteed 400 and the same filter already blocks it for unpinned models", got.Model)
	}

	// A NON-tool turn must still honour the pin: the model is only unusable for tools.
	if plain := r.Select(&Request{}); plain.Model != "no-tools" {
		t.Errorf("non-tool turn = %q, want the pin honoured; the tool guard must not leak "+
			"into turns that need no tools", plain.Model)
	}
}

// A pinned primary must NOT capture delegated work when it is orchestrator-only.
//
// Encodes WHY this combination has to hold: the operator's answer to a slow,
// high-quality local primary is to pair it with a small fast model for delegated
// turns (models.role_eligibility already splits orchestrator from subagent, and
// AgentRole="subagent" is set by the distiller, reranker and turn analysis). That
// pairing only works if the pin respects role. If the pin were matched against ALL
// targets instead of the ELIGIBLE ones, the orchestrator model would answer every
// subagent turn too and the companion model would be dead config, which on a
// single-slot local host is exactly the delegation latency multiplier being
// designed away.
func TestSelect_PinnedOrchestratorDoesNotCaptureSubagentWork(t *testing.T) {
	targets := []RouteTarget{
		{
			Model: "bundled-llama.cpp/big-slow.gguf", Tier: TierLarge,
			OrchestratorEligible: true, SubagentEligible: false,
		},
		{
			Model: "bundled-llama.cpp/small-fast.gguf", Tier: TierSmall,
			OrchestratorEligible: false, SubagentEligible: true,
		},
	}
	r := NewRouter(targets, RouterConfig{
		Mode:    core.RoutingModePrimary,
		Primary: "bundled-llama.cpp/big-slow.gguf",
	})

	// The operator-facing turn goes to the pinned orchestrator.
	orchestrator := r.Select(&Request{AgentRole: "orchestrator"})
	if orchestrator.Model != "bundled-llama.cpp/big-slow.gguf" {
		t.Fatalf("orchestrator turn = %q, want the pinned primary", orchestrator.Model)
	}

	// A delegated turn must reach the companion, NOT the pin.
	subagent := r.Select(&Request{AgentRole: "subagent"})
	if subagent.Model == "bundled-llama.cpp/big-slow.gguf" {
		t.Fatal("the pinned orchestrator captured a subagent turn; role_eligibility would be " +
			"dead config and every delegated turn would pay the orchestrator's latency")
	}
	if subagent.Model != "bundled-llama.cpp/small-fast.gguf" {
		t.Fatalf("subagent turn = %q, want the subagent-eligible companion", subagent.Model)
	}
}
