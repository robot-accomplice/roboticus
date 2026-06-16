// Code organization: test file split by responsibility (~500-line cap).
package llm

import (
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------

func TestRoutingFitness_EndToEnd(t *testing.T) {
	type scenario struct {
		name      string
		req       *Request
		wantModel string
	}

	// Setup: local model has poor quality, two cloud models with different
	// quality/cost trade-offs. Costs are set so the frontier model has the
	// highest metascore despite being more expensive.
	targets := []RouteTarget{
		{Model: "local-llm", Provider: "local-llm", Tier: TierSmall, IsLocal: true, Cost: 0.00001},
		{Model: "cloud-gpt", Provider: "cloud-gpt", Tier: TierLarge, Cost: 0.00006},
		{Model: "cloud-frontier", Provider: "cloud-frontier", Tier: TierFrontier, Cost: 0.00007},
	}

	qt := NewQualityTracker(64)
	seedQuality(qt, "local-llm", 0.15, 20)
	seedQuality(qt, "cloud-gpt", 0.88, 20)
	seedQuality(qt, "cloud-frontier", 0.98, 20)

	breakers := NewBreakerRegistry(DefaultCircuitBreakerConfig())

	router := NewRouter(targets, RouterConfig{CostAware: true, LocalFirst: true})
	router.EnableMetascoreRouting(qt, nil, nil, breakers)

	// Verify that cloud-frontier actually has the highest metascore with
	// these parameters. Cost normalization is cost / 0.0001:
	// local-llm:      0.35*0.15 + 0.25*1.0 + 0.20*(1-0.1) + 0.10*1.0 + 0.10*1.0 = 0.0525+0.25+0.18+0.10+0.10 = 0.6825
	// cloud-gpt:      0.35*0.88 + 0.25*1.0 + 0.20*(1-0.6) + 0.10*0.0 + 0.10*1.0 = 0.308+0.25+0.08+0+0.10 = 0.738
	// cloud-frontier: 0.35*0.98 + 0.25*1.0 + 0.20*(1-0.7) + 0.10*0.0 + 0.10*1.0 = 0.343+0.25+0.06+0+0.10 = 0.753
	scenarios := []scenario{
		{name: "simple greeting", req: &Request{Messages: []Message{{Role: "user", Content: "hello"}}}, wantModel: "cloud-frontier"},
		{name: "short question", req: &Request{Messages: []Message{{Role: "user", Content: "what time is it?"}}}, wantModel: "cloud-frontier"},
		{name: "medium task", req: &Request{Messages: []Message{{Role: "user", Content: "explain the difference between TCP and UDP"}}}, wantModel: "cloud-frontier"},
		{name: "complex analysis", req: &Request{
			Messages: []Message{{Role: "user", Content: "analyze the architecture of our distributed system " + strings.Repeat("detail ", 500)}},
			Tools:    makeToolDefs(5),
		}, wantModel: "cloud-frontier"},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			got := router.Select(sc.req)
			if got.Model != sc.wantModel {
				t.Errorf("got %q, want %q", got.Model, sc.wantModel)
			}
		})
	}

	// Now block cloud-frontier: cloud-gpt should take over.
	breakers.Get("cloud-frontier").ForceOpen()
	for _, sc := range scenarios {
		t.Run(sc.name+"/frontier-blocked", func(t *testing.T) {
			got := router.Select(sc.req)
			if got.Model == "cloud-frontier" {
				t.Error("blocked model should never be selected")
			}
			if got.Model != "cloud-gpt" {
				t.Errorf("with frontier blocked, expected cloud-gpt, got %q", got.Model)
			}
		})
	}

	// Block both cloud providers: local should be the last resort.
	breakers.Get("cloud-gpt").ForceOpen()
	for _, sc := range scenarios {
		t.Run(sc.name+"/all-cloud-blocked", func(t *testing.T) {
			got := router.Select(sc.req)
			if got.Model != "local-llm" {
				t.Errorf("with all cloud blocked, expected local-llm, got %q", got.Model)
			}
		})
	}
}

func TestRoutingFitness_NeverSelectsZeroAvailability(t *testing.T) {
	targets := []RouteTarget{
		{Model: "good", Provider: "good-prov", Tier: TierSmall, Cost: 0.001},
		{Model: "blocked", Provider: "blocked-prov", Tier: TierSmall, Cost: 0.0001},
	}
	qt := NewQualityTracker(32)
	seedQuality(qt, "good", 0.5, 16)
	seedQuality(qt, "blocked", 0.99, 16)
	breakers := NewBreakerRegistry(DefaultCircuitBreakerConfig())
	breakers.Get("blocked-prov").ForceOpen()

	router := NewRouter(targets, RouterConfig{CostAware: true})
	router.EnableMetascoreRouting(qt, nil, nil, breakers)

	req := &Request{Messages: []Message{{Role: "user", Content: "hello"}}}
	for i := 0; i < 50; i++ {
		got := router.Select(req)
		if got.Model == "blocked" {
			t.Fatal("should never select a model with 0.0 availability")
		}
	}
}

func TestRoutingFitness_LocalPreferredWhenQualityCompetitive(t *testing.T) {
	targets := []RouteTarget{
		{Model: "local", Provider: "local", Tier: TierSmall, IsLocal: true, Cost: 0.00001},
		{Model: "cloud", Provider: "cloud", Tier: TierSmall, Cost: 0.00008},
	}
	qt := NewQualityTracker(64)
	// Both have similar quality; local should win due to locality + cost.
	seedQuality(qt, "local", 0.80, 20)
	seedQuality(qt, "cloud", 0.82, 20)

	router := NewRouter(targets, RouterConfig{CostAware: true})
	router.EnableMetascoreRouting(qt, nil, nil, nil)

	req := &Request{Messages: []Message{{Role: "user", Content: "hello"}}}
	got := router.Select(req)
	if got.Model != "local" {
		t.Fatalf("when quality is competitive, local should win due to locality+cost advantage, got %q", got.Model)
	}
}

func TestRoutingFitness_HighQualityCloudBeatsLowQualityLocal(t *testing.T) {
	targets := []RouteTarget{
		{Model: "local", Provider: "local", Tier: TierSmall, IsLocal: true, Cost: 0.00001},
		{Model: "cloud", Provider: "cloud", Tier: TierLarge, Cost: 0.00008},
	}
	qt := NewQualityTracker(64)
	seedQuality(qt, "local", 0.15, 20)
	seedQuality(qt, "cloud", 0.95, 20)

	router := NewRouter(targets, RouterConfig{CostAware: true, LocalFirst: true})
	router.EnableMetascoreRouting(qt, nil, nil, nil)

	req := &Request{Messages: []Message{{Role: "user", Content: "explain quantum computing"}}}
	got := router.Select(req)
	if got.Model != "cloud" {
		t.Fatalf("high-quality cloud should beat low-quality local, got %q", got.Model)
	}
}

func TestRoutingFitness_AccuracyFloorExcludesObservedLowQualityCandidate(t *testing.T) {
	targets := []RouteTarget{
		{Model: "known-bad-local", Provider: "ollama", Tier: TierSmall, IsLocal: true, Cost: 0.00001},
		{Model: "known-good-cloud", Provider: "openrouter", Tier: TierSmall, Cost: 0.00008},
	}
	qt := NewQualityTracker(64)
	seedQuality(qt, "known-bad-local", 0.10, 12)
	seedQuality(qt, "known-good-cloud", 0.82, 12)

	router := NewRouter(targets, RouterConfig{
		CostAware:      true,
		LocalFirst:     true,
		AccuracyFloor:  0.50,
		AccuracyMinObs: 10,
	})
	router.EnableMetascoreRouting(qt, nil, nil, nil)

	req := &Request{Messages: []Message{{Role: "user", Content: "list the files in my downloads folder"}}}
	got := router.Select(req)
	if got.Model != "known-good-cloud" {
		t.Fatalf("accuracy floor should exclude observed low-quality local candidate, got %q", got.Model)
	}
}

func TestRoutingFitness_AccuracyFloorUsesStandardIntentSliceEvidence(t *testing.T) {
	profiles := []ModelProfile{
		{Model: "bad-intent-fit", Provider: "ollama", Availability: 1, Quality: 0.10, IntentObservationCount: 5},
		{Model: "good-intent-fit", Provider: "openrouter", Availability: 1, Quality: 0.80, IntentObservationCount: 5},
	}
	filtered := filterProfilesForAccuracyFloor(profiles, 0.50, 10)
	if len(filtered) != 1 || filtered[0].Model != "good-intent-fit" {
		t.Fatalf("standard five-row intent slice should be enough floor evidence, got %#v", filtered)
	}
}

func TestRoutingFitness_LatencyBudgetExcludesObservedSlowCandidate(t *testing.T) {
	targets := []RouteTarget{
		{Model: "known-slow-local", Provider: "ollama", Tier: TierMedium, IsLocal: true, Cost: 0.00001},
		{Model: "known-fast-cloud", Provider: "openrouter", Tier: TierMedium, Cost: 0.00005},
	}
	qt := NewQualityTracker(32)
	seedQuality(qt, "known-slow-local", 0.82, 12)
	seedQuality(qt, "known-fast-cloud", 0.78, 12)

	lt := NewLatencyTracker(32)
	for i := 0; i < 12; i++ {
		lt.Record("known-slow-local", 45000)
		lt.Record("known-fast-cloud", 3000)
	}

	router := NewRouter(targets, RouterConfig{
		CostAware:             true,
		LocalFirst:            true,
		AccuracyFloor:         0.50,
		AccuracyMinObs:        10,
		PerProviderTimeoutSec: 30,
		LatencyBudgetFraction: 1.0,
	})
	router.EnableMetascoreRouting(qt, lt, nil, nil)

	req := &Request{Messages: []Message{{Role: "user", Content: "keep working through the architecture review"}}}
	got := router.Select(req)
	if got.Model != "known-fast-cloud" {
		t.Fatalf("latency budget should exclude observed slow local candidate, got %q", got.Model)
	}
}

func TestRoutingFitness_LatencyNonviableExcludedForInteractiveOrchestratorTurns(t *testing.T) {
	profiles := []ModelProfile{
		{Model: "slow-local", Provider: "ollama", Availability: 1, ReasonCodes: []string{"latency_nonviable"}},
		{Model: "fast-cloud", Provider: "openrouter", Availability: 1},
	}
	req := &Request{AgentRole: "orchestrator", TurnWeight: "standard"}

	got := filterProfilesForInteractiveLatencyViability(profiles, req)
	if len(got) != 1 || got[0].Model != "fast-cloud" {
		t.Fatalf("interactive viability filter = %#v, want only fast-cloud", got)
	}

	implicitStandard := filterProfilesForInteractiveLatencyViability(profiles, &Request{AgentRole: "orchestrator"})
	if len(implicitStandard) != 1 || implicitStandard[0].Model != "fast-cloud" {
		t.Fatalf("missing turn weight should default to standard viability, got %#v", implicitStandard)
	}
}

func TestRoutingFitness_LatencyNonviablePreservedForHeavyOrExhaustedRouting(t *testing.T) {
	profiles := []ModelProfile{
		{Model: "slow-local", Provider: "ollama", Availability: 1, ReasonCodes: []string{"latency_nonviable"}},
		{Model: "slower-local", Provider: "ollama", Availability: 1, ReasonCodes: []string{"latency_nonviable"}},
	}

	heavy := filterProfilesForInteractiveLatencyViability(profiles, &Request{AgentRole: "orchestrator", TurnWeight: "heavy"})
	if len(heavy) != len(profiles) {
		t.Fatalf("heavy routing should preserve latency-nonviable candidates, got %#v", heavy)
	}

	exhausted := filterProfilesForInteractiveLatencyViability(profiles, &Request{AgentRole: "orchestrator", TurnWeight: "light"})
	if len(exhausted) != len(profiles) {
		t.Fatalf("exhausted routing should fall back to original candidates, got %#v", exhausted)
	}
}

func TestRoutingFitness_ToolBearingIgnoresUnderEvidencedCandidatesWhenObservedExist(t *testing.T) {
	targets := []RouteTarget{
		{Model: "apertus", Provider: "ollama", Tier: TierMedium, IsLocal: true, Cost: 0.00001},
		{Model: "gemma4", Provider: "ollama", Tier: TierMedium, IsLocal: true, Cost: 0.00002},
	}
	qt := NewQualityTracker(32)
	qt.Record("ollama/apertus", 0.95)
	qt.Record("ollama/apertus", 0.95)
	qt.Record("ollama/gemma4", 0.70)
	qt.Record("ollama/gemma4", 0.70)

	iq := NewIntentQualityTracker(32)
	iq.RecordWithIntent("ollama/gemma4", IntentToolUse.String(), 0.71)

	router := NewRouter(targets, RouterConfig{CostAware: true})
	router.SetIntentQualityTracker(iq)
	router.EnableMetascoreRouting(qt, nil, nil, nil)

	req := &Request{
		TaskIntent: "question",
		Tools:      []ToolDef{{Function: ToolFuncDef{Name: "list_tools"}}},
	}
	got := router.Select(req)
	if got.Model != "gemma4" {
		t.Fatalf("tool-bearing request selected %q, want observed TOOL_USE model gemma4", got.Model)
	}
}

func TestRoutingFitness_UnexercisedModelsDoNotBeatExercisedCandidates(t *testing.T) {
	targets := []RouteTarget{
		{Model: "unexercised-local", Provider: "ollama", Tier: TierMedium, IsLocal: true, Cost: 0.00001},
		{Model: "exercised-cloud", Provider: "openrouter", Tier: TierMedium, Cost: 0.00005},
	}
	qt := NewQualityTracker(32)
	seedQuality(qt, "openrouter/exercised-cloud", 0.72, 8)

	iq := NewIntentQualityTracker(32)
	for i := 0; i < 5; i++ {
		iq.RecordWithIntent("openrouter/exercised-cloud", IntentConversation.String(), 0.72)
	}

	router := NewRouter(targets, RouterConfig{
		CostAware:      true,
		LocalFirst:     true,
		AccuracyFloor:  0.50,
		AccuracyMinObs: 5,
	})
	router.SetIntentQualityTracker(iq)
	router.EnableMetascoreRouting(qt, nil, nil, nil)

	req := &Request{
		TaskIntent: "conversation",
		Messages:   []Message{{Role: "user", Content: "thanks for the help"}},
	}
	got := router.Select(req)
	if got.Model != "exercised-cloud" {
		t.Fatalf("unexercised local candidate should not beat exercised cloud candidate, got %q", got.Model)
	}
}

func TestRoutingFitness_RealisticTrafficMix(t *testing.T) {
	targets := []RouteTarget{
		{Model: "local-fast", Provider: "local-fast", Tier: TierSmall, IsLocal: true, Cost: 0.00001},
		{Model: "cloud-balanced", Provider: "cloud-balanced", Tier: TierMedium, Cost: 0.00004},
		{Model: "cloud-frontier", Provider: "cloud-frontier", Tier: TierFrontier, Cost: 0.00009},
	}

	qt := NewQualityTracker(64)
	seedQuality(qt, "local-fast", 0.20, 20)
	seedQuality(qt, "cloud-balanced", 0.75, 20)
	seedQuality(qt, "cloud-frontier", 0.95, 20)
	breakers := NewBreakerRegistry(DefaultCircuitBreakerConfig())

	router := NewRouter(targets, RouterConfig{CostAware: true})
	router.EnableMetascoreRouting(qt, nil, nil, breakers)

	traffic := []*Request{
		{Messages: []Message{{Role: "user", Content: "hi"}}},
		{Messages: []Message{{Role: "user", Content: "yes"}}},
		{Messages: []Message{{Role: "user", Content: "thanks"}}},
		{Messages: []Message{{Role: "user", Content: "explain closures in Go"}}},
		{Messages: []Message{{Role: "user", Content: "what is 2+2?"}}},
		{Messages: []Message{{Role: "user", Content: "summarize this code " + strings.Repeat("x", 600)}}},
		{Messages: makeMessages(10, "context turn")},
		{Messages: []Message{{Role: "user", Content: "debug this crash" + strings.Repeat(" detail", 200)}}, Tools: makeToolDefs(4)},
		{Messages: []Message{{Role: "user", Content: "compare REST vs GraphQL for our use case"}}},
		{Messages: makeMessages(22, "long conversation"), Tools: makeToolDefs(7)},
		{Messages: []Message{{Role: "user", Content: "refactor the payment module"}}},
		{Messages: []Message{{Role: "user", Content: "ok"}}},
		{Messages: []Message{{Role: "user", Content: "no"}}},
		{Messages: []Message{{Role: "user", Content: "what date is it?"}}},
		{Messages: []Message{{Role: "user", Content: "analyze security implications of " + strings.Repeat("w ", 2000)}}, Tools: makeToolDefs(10)},
		{Messages: []Message{{Role: "user", Content: "hello"}}},
		{Messages: []Message{{Role: "user", Content: "write a unit test for the router"}}},
		{Messages: []Message{{Role: "user", Content: "explain why this test fails"}}},
		{Messages: []Message{{Role: "user", Content: "optimize the database query"}}},
		{Messages: append(makeMessages(25, strings.Repeat("ctx ", 50)),
			Message{Role: "user", Content: "now implement the solution with " + strings.Repeat("d ", 1000)}),
			Tools: makeToolDefs(12)},
	}

	// With metascore routing, cloud-frontier should dominate because of its
	// quality advantage. The key invariant: no blocked model is ever selected.
	for i, req := range traffic {
		got := router.Select(req)
		if got.Model == "" {
			t.Fatalf("request %d: got empty model selection", i)
		}
	}

	// Block cloud-frontier and verify fallback.
	breakers.Get("cloud-frontier").ForceOpen()
	for i, req := range traffic {
		got := router.Select(req)
		if got.Model == "cloud-frontier" {
			t.Fatalf("request %d: selected blocked model cloud-frontier", i)
		}
	}
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------
