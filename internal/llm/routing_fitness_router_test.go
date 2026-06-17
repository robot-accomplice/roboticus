// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"math"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// 3. Router selection correctness
// ---------------------------------------------------------------------------

func TestRouter_CostAwareSelectsCheapest(t *testing.T) {
	targets := []RouteTarget{
		{Model: "expensive", Provider: "p1", Tier: TierSmall, Cost: 0.05},
		{Model: "cheap", Provider: "p2", Tier: TierSmall, Cost: 0.001},
	}
	router := NewRouter(targets, RouterConfig{CostAware: true})
	req := &Request{Messages: []Message{{Role: "user", Content: "hello"}}}
	got := router.Select(req)
	if got.Model != "cheap" {
		t.Fatalf("cost-aware should select cheapest model, got %q", got.Model)
	}
}

func TestRouter_LocalFirstPrefersLocal(t *testing.T) {
	targets := []RouteTarget{
		{Model: "cloud", Provider: "p1", Tier: TierSmall, Cost: 0.001},
		{Model: "local", Provider: "p2", Tier: TierSmall, Cost: 0.01, IsLocal: true},
	}
	router := NewRouter(targets, RouterConfig{LocalFirst: true})
	req := &Request{Messages: []Message{{Role: "user", Content: "hello"}}}
	got := router.Select(req)
	if got.Model != "local" {
		t.Fatalf("local-first should prefer local model, got %q", got.Model)
	}
}

func TestRouter_LocalFirstRequiresAtOrAboveTier(t *testing.T) {
	targets := []RouteTarget{
		{Model: "local-small", Provider: "p1", Tier: TierSmall, IsLocal: true},
		{Model: "cloud-large", Provider: "p2", Tier: TierLarge},
	}
	router := NewRouter(targets, RouterConfig{LocalFirst: true})
	// Build a request that needs TierLarge (complexity >= 0.4).
	req := &Request{
		Messages: makeMessages(25, strings.Repeat("x", 200)),
		Tools:    makeToolDefs(8),
	}
	got := router.Select(req)
	// Local model is TierSmall, but >= targetTier is false for TierLarge.
	// Should not select local-small since TierSmall < TierLarge.
	if got.Model == "local-small" {
		t.Fatal("local-first should not pick a local model below the target tier")
	}
}

func TestRouter_RoundRobinDistributesEvenly(t *testing.T) {
	targets := []RouteTarget{
		{Model: "a", Provider: "p1", Tier: TierSmall},
		{Model: "b", Provider: "p2", Tier: TierSmall},
		{Model: "c", Provider: "p3", Tier: TierSmall},
	}
	router := NewRouter(targets, RouterConfig{RoundRobin: true})
	req := &Request{Messages: []Message{{Role: "user", Content: "x"}}}

	counts := map[string]int{}
	for i := 0; i < 300; i++ {
		got := router.Select(req)
		counts[got.Model]++
	}

	for _, model := range []string{"a", "b", "c"} {
		if counts[model] != 100 {
			t.Errorf("round-robin: model %q got %d selections, want 100", model, counts[model])
		}
	}
}

func TestRouter_OverrideBypassesAllRouting(t *testing.T) {
	targets := []RouteTarget{
		{Model: "primary", Provider: "p1", Tier: TierSmall, Cost: 0.001},
		{Model: "override-target", Provider: "p2", Tier: TierFrontier, Cost: 0.1},
	}
	router := NewRouter(targets, RouterConfig{CostAware: true})
	router.SetOverride("override-target")

	req := &Request{Messages: []Message{{Role: "user", Content: "hello"}}}
	got := router.Select(req)
	if got.Model != "override-target" {
		t.Fatalf("override should bypass routing, got %q", got.Model)
	}

	// Clear override restores normal routing.
	router.ClearOverride()
	got = router.Select(req)
	if got.Model != "primary" {
		t.Fatalf("after clear override, should route normally, got %q", got.Model)
	}
}

func TestRouter_OverrideUnknownModelReturnsFabricatedTarget(t *testing.T) {
	targets := []RouteTarget{
		{Model: "primary", Provider: "p1", Tier: TierSmall},
	}
	router := NewRouter(targets, RouterConfig{})
	router.SetOverride("nonexistent-model")

	req := &Request{Messages: []Message{{Role: "user", Content: "hi"}}}
	got := router.Select(req)
	if got.Model != "nonexistent-model" {
		t.Fatalf("override with unknown model should return it anyway, got %q", got.Model)
	}
}

func TestRouter_MetascoreOverridesHeuristic(t *testing.T) {
	targets := []RouteTarget{
		{Model: "small", Provider: "small", Tier: TierSmall, Cost: 0.001},
		{Model: "frontier", Provider: "frontier", Tier: TierFrontier, Cost: 0.05},
	}
	router := NewRouter(targets, RouterConfig{CostAware: true})

	qt := NewQualityTracker(32)
	seedQuality(qt, "small", 0.1, 16)
	seedQuality(qt, "frontier", 0.95, 16)
	router.EnableMetascoreRouting(qt, nil, nil, nil)

	// "hello" would normally go to TierSmall, but metascore prefers frontier.
	req := &Request{Messages: []Message{{Role: "user", Content: "hello"}}}
	got := router.Select(req)
	if got.Model != "frontier" {
		t.Fatalf("metascore should override heuristic, got %q", got.Model)
	}
}

func TestRouter_BreakerBlockedSkippedInMetascore(t *testing.T) {
	targets := []RouteTarget{
		{Model: "fallback", Provider: "fallback", Tier: TierSmall, Cost: 0.001},
		{Model: "best", Provider: "best", Tier: TierFrontier, Cost: 0.05},
	}
	router := NewRouter(targets, RouterConfig{CostAware: true})

	qt := NewQualityTracker(32)
	seedQuality(qt, "fallback", 0.3, 16)
	seedQuality(qt, "best", 0.99, 16)
	breakers := NewBreakerRegistry(DefaultCircuitBreakerConfig())
	breakers.Get("best").ForceOpen()
	router.EnableMetascoreRouting(qt, nil, nil, breakers)

	req := &Request{Messages: []Message{{Role: "user", Content: "hi"}}}
	got := router.Select(req)
	if got.Model != "fallback" {
		t.Fatalf("breaker-blocked model should be skipped, got %q", got.Model)
	}
}

func TestRouter_LightTurnDemotesSlowLocalModel(t *testing.T) {
	targets := []RouteTarget{
		{Model: "ollama/qwen2.5:32b", Provider: "ollama", Tier: TierLarge, IsLocal: true, Cost: 0.0},
		{Model: "openrouter/openai/gpt-4o-mini", Provider: "openrouter", Tier: TierSmall, IsLocal: false, Cost: 0.00002},
	}
	router := NewRouter(targets, RouterConfig{CostAware: true})

	qt := NewQualityTracker(32)
	seedQuality(qt, "ollama/qwen2.5:32b", 0.95, 16)
	seedQuality(qt, "openrouter/openai/gpt-4o-mini", 0.75, 16)

	lt := NewLatencyTracker(32)
	for i := 0; i < 8; i++ {
		lt.Record("ollama/qwen2.5:32b", 120000)
		lt.Record("openrouter/openai/gpt-4o-mini", 1800)
	}

	breakers := NewBreakerRegistry(DefaultCircuitBreakerConfig())
	router.EnableMetascoreRouting(qt, lt, nil, breakers)

	req := &Request{
		Messages:   []Message{{Role: "user", Content: "hello"}},
		TurnWeight: "light",
	}
	got := router.Select(req)
	if got.Model != "openrouter/openai/gpt-4o-mini" {
		t.Fatalf("light turn should demote slow local model, got %q", got.Model)
	}
}

func TestRouter_LightTurnDoesNotCollapseToFirstCandidateOnColdQuality(t *testing.T) {
	targets := []RouteTarget{
		{Model: "qwen2.5:32b", Provider: "ollama", Tier: TierLarge, IsLocal: true, Cost: 0.0},
		{Model: "openai/gpt-4o-mini", Provider: "openrouter", Tier: TierSmall, IsLocal: false, Cost: 0.00002},
	}
	router := NewRouter(targets, RouterConfig{CostAware: true})

	// No quality observations: this matches a fresh restart before any turn
	// feedback is accumulated.
	qt := NewQualityTracker(32)

	lt := NewLatencyTracker(32)
	for i := 0; i < 8; i++ {
		lt.Record("qwen2.5:32b", 120000)
		lt.Record("openai/gpt-4o-mini", 1800)
	}

	breakers := NewBreakerRegistry(DefaultCircuitBreakerConfig())
	router.EnableMetascoreRouting(qt, lt, nil, breakers)

	req := &Request{
		Messages:   []Message{{Role: "user", Content: "hello"}},
		TurnWeight: "light",
	}
	got := router.Select(req)
	if got.Model != "openai/gpt-4o-mini" {
		t.Fatalf("cold-start light turn should prefer the faster model, got %q", got.Model)
	}
}

func TestRouter_StandardTurnPrefersHealthyLocalWhenCompetitive(t *testing.T) {
	targets := []RouteTarget{
		{Model: "gemma3:12b", Provider: "ollama", Tier: TierMedium, IsLocal: true, Cost: 0.0},
		{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Tier: TierFrontier, Cost: 0.00008},
	}
	router := NewRouter(targets, RouterConfig{CostAware: true})

	qt := NewQualityTracker(32)
	seedQuality(qt, "gemma3:12b", 0.78, 16)
	seedQuality(qt, "kimi-k2-turbo-preview", 0.84, 16)

	lt := NewLatencyTracker(32)
	for i := 0; i < 8; i++ {
		lt.Record("gemma3:12b", 1800)
		lt.Record("kimi-k2-turbo-preview", 2400)
	}

	breakers := NewBreakerRegistry(DefaultCircuitBreakerConfig())
	router.EnableMetascoreRouting(qt, lt, nil, breakers)

	req := &Request{
		Messages: []Message{{
			Role:    "user",
			Content: "Summarize the last meeting notes and pull out the key decisions.",
		}},
		TurnWeight: "standard",
	}
	got := router.Select(req)
	if got.Model != "gemma3:12b" {
		t.Fatalf("standard turn should prefer healthy local model when quality is competitive, got %q", got.Model)
	}
}

func TestRouter_StandardTurnDemotesUnhealthyLocalDespiteLocalBias(t *testing.T) {
	targets := []RouteTarget{
		{Model: "gemma3:12b", Provider: "ollama", Tier: TierMedium, IsLocal: true, Cost: 0.0},
		{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Tier: TierFrontier, Cost: 0.00008},
	}
	router := NewRouter(targets, RouterConfig{CostAware: true})

	qt := NewQualityTracker(32)
	seedQuality(qt, "gemma3:12b", 0.78, 16)
	seedQuality(qt, "kimi-k2-turbo-preview", 0.84, 16)

	lt := NewLatencyTracker(32)
	for i := 0; i < 8; i++ {
		lt.Record("gemma3:12b", 9000)
		lt.Record("kimi-k2-turbo-preview", 2400)
	}

	breakers := NewBreakerRegistry(DefaultCircuitBreakerConfig())
	breakers.Get("ollama").SetCapacityPressure(true)
	router.EnableMetascoreRouting(qt, lt, nil, breakers)

	req := &Request{
		Messages: []Message{{
			Role:    "user",
			Content: "Summarize the last meeting notes and pull out the key decisions.",
		}},
		TurnWeight: "standard",
	}
	got := router.Select(req)
	if got.Model != "kimi-k2-turbo-preview" {
		t.Fatalf("standard turn should demote unhealthy local model, got %q", got.Model)
	}
}

func TestRouter_HeavyTurnDemotesStalledLocalModel(t *testing.T) {
	targets := []RouteTarget{
		{Model: "gemma4", Provider: "ollama", Tier: TierLarge, IsLocal: true, Cost: 0.0},
		{Model: "kimi-k2-turbo-preview", Provider: "moonshot", Tier: TierFrontier, Cost: 0.00008},
	}
	router := NewRouter(targets, RouterConfig{CostAware: true})

	qt := NewQualityTracker(32)
	seedQuality(qt, "gemma4", 0.80, 16)
	seedQuality(qt, "kimi-k2-turbo-preview", 0.60, 16)

	lt := NewLatencyTracker(32)
	for i := 0; i < 8; i++ {
		lt.Record("gemma4", 120000)
		lt.Record("kimi-k2-turbo-preview", 2200)
	}

	breakers := NewBreakerRegistry(DefaultCircuitBreakerConfig())
	router.EnableMetascoreRouting(qt, lt, nil, breakers)

	req := &Request{
		Messages: []Message{{
			Role:    "user",
			Content: "Compare these approaches and explain the trade-offs for rolling out a medium-weight routing policy that preserves efficacy while preferring healthy local models when they are fit for the task.",
		}},
		Tools:      makeToolDefs(8),
		TurnWeight: "heavy",
	}
	got := router.Select(req)
	if got.Model != "kimi-k2-turbo-preview" {
		t.Fatalf("heavy turn should demote a stalled local model, got %q", got.Model)
	}
}

func TestRequestRoutingComplexity_PrefersPipelineSemanticLabel(t *testing.T) {
	req := &Request{
		Messages:       makeMessages(24, strings.Repeat("detail ", 200)),
		Tools:          makeToolDefs(8),
		TaskComplexity: "simple",
	}
	got := requestRoutingComplexity(req)
	if math.Abs(got-0.15) > 0.001 {
		t.Fatalf("requestRoutingComplexity = %f, want semantic simple score 0.15", got)
	}
}

func TestRouter_RequestIntentQualityShapesSelection(t *testing.T) {
	targets := []RouteTarget{
		{Model: "local-coder", Provider: "ollama", Tier: TierMedium, IsLocal: true, Cost: 0.0},
		{Model: "cloud-generalist", Provider: "openrouter", Tier: TierFrontier, IsLocal: false, Cost: 0.00004},
	}
	router := NewRouter(targets, RouterConfig{CostAware: true})

	qt := NewQualityTracker(32)
	seedQuality(qt, "local-coder", 0.65, 16)
	seedQuality(qt, "cloud-generalist", 0.80, 16)

	iq := NewIntentQualityTracker(32)
	iq.SeedFromBaselines(map[string]float64{
		IntentCoding.String(): 0.5,
	})
	iq.RecordWithIntent("local-coder", IntentCoding.String(), 0.92)
	iq.RecordWithIntent("cloud-generalist", IntentCoding.String(), 0.45)

	lt := NewLatencyTracker(32)
	for i := 0; i < 8; i++ {
		lt.Record("local-coder", 2200)
		lt.Record("cloud-generalist", 2400)
	}

	router.SetIntentQualityTracker(iq)
	router.EnableMetascoreRouting(qt, lt, nil, nil)

	req := &Request{
		Messages:       []Message{{Role: "user", Content: "Review this Go race condition and propose a safe fix."}},
		TurnWeight:     "heavy",
		TaskIntent:     "code",
		TaskComplexity: "complex",
		IntentClass:    IntentCoding.String(),
	}
	got := router.Select(req)
	if got.Model != "local-coder" {
		t.Fatalf("coding turn should prefer the stronger coding model, got %q", got.Model)
	}
}

func TestRouter_EmptyTargetsReturnsFallback(t *testing.T) {
	router := NewRouter(nil, RouterConfig{})
	req := &Request{Model: "requested-model", Messages: []Message{{Role: "user", Content: "hi"}}}
	got := router.Select(req)
	if got.Model != "requested-model" {
		t.Fatalf("empty targets should return request model as fallback, got %q", got.Model)
	}
}

func TestRouter_TierUpwardFallback(t *testing.T) {
	// Only a Large-tier model exists; target is Medium.
	targets := []RouteTarget{
		{Model: "large-only", Provider: "p1", Tier: TierLarge, Cost: 0.01},
	}
	router := NewRouter(targets, RouterConfig{})
	// Build a request that maps to TierMedium (complexity ~0.2-0.39).
	req := &Request{Messages: []Message{{Role: "user", Content: strings.Repeat("a", 3500)}}}
	got := router.Select(req)
	if got.Model != "large-only" {
		t.Fatalf("should fall back upward to Large when Medium is missing, got %q", got.Model)
	}
}

// ---------------------------------------------------------------------------
// 4. BuildModelProfiles correctness
