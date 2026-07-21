package llm

import "testing"

// An UNSCORED local model (cold-start, no observations) must rank at LOWEST priority:
// it is a usable candidate, but it never outranks another available candidate, scored or
// not. This encodes the product rule that benchmarking/onboarding EARNS routing priority —
// until a local model has measured quality, a configured capable route (or even an unscored
// cloud route) must win. Regression guard for the v1.3.0 finding that the always-on bundled
// chat floor host silently preempted the configured cloud primary (the real cause of chat
// turns, including delegation, running on a weak local model).
func TestSelectByMetascore_UnscoredLocalIsLowestPriority(t *testing.T) {
	// A standard-weight turn is the realistic chat surface and the one whose local-tier
	// fitness boost produced the regression.
	req := &Request{
		TurnWeight: "standard",
		Messages:   []Message{{Role: "user", Content: "have a subagent write a brief report"}},
	}

	scoredCloud := ModelProfile{
		Model: "deepseek-v4-flash", Provider: "deepseek", Tier: TierLarge,
		IsLocal: false, Quality: 0.85, Availability: 1.0, Cost: 0.4,
		Locality: 0.0, Confidence: 1.0, Speed: 0.7, GlobalObservationCount: 50,
	}
	unscoredCloud := ModelProfile{
		Model: "deepseek-v4-flash", Provider: "deepseek", Tier: TierLarge,
		IsLocal: false, Quality: 0.5, Availability: 1.0, Cost: 0.4,
		Locality: 0.0, Confidence: coldStartConfidenceFloor, Speed: 0.7, GlobalObservationCount: 0,
	}
	unscoredLocalFloor := ModelProfile{
		Model: BundledChatGGUF.File, Provider: SidecarChatProviderName, Tier: TierSmall,
		IsLocal: true, Quality: 0.5, Availability: 1.0, Cost: 0.0,
		Locality: 1.0, Confidence: coldStartConfidenceFloor, Speed: 0.6, GlobalObservationCount: 0,
	}

	t.Run("scored cloud beats unscored local floor", func(t *testing.T) {
		got := selectByMetascoreForRequest([]ModelProfile{unscoredLocalFloor, scoredCloud}, DefaultRoutingWeights(), nil, req)
		if got == nil || got.Provider != "deepseek" {
			t.Fatalf("expected scored cloud primary, got %+v", got)
		}
	})

	t.Run("even unscored cloud beats unscored local floor", func(t *testing.T) {
		got := selectByMetascoreForRequest([]ModelProfile{unscoredLocalFloor, unscoredCloud}, DefaultRoutingWeights(), nil, req)
		if got == nil || got.Provider != "deepseek" {
			t.Fatalf("unscored local floor must not outrank an unscored cloud route, got %+v", got)
		}
	})

	t.Run("unscored local floor still serves as last resort when alone", func(t *testing.T) {
		got := selectByMetascoreForRequest([]ModelProfile{unscoredLocalFloor}, DefaultRoutingWeights(), nil, req)
		if got == nil || got.Provider != SidecarChatProviderName {
			t.Fatalf("the floor host must remain a usable last-resort candidate, got %+v", got)
		}
	})
}
