package llm

import "testing"

func TestModelCapabilitiesCatalog_ValidEntriesAndTierResolution(t *testing.T) {
	entries := loadModelCapabilities()
	if len(entries) == 0 {
		t.Fatal("model_capabilities.toml must declare at least one family")
	}
	for _, e := range entries {
		if e.Match == "" {
			t.Fatalf("catalog entry has empty match: %+v", e)
		}
		if e.ContextWindow <= 0 {
			t.Fatalf("catalog entry %q has non-positive context_window: %d", e.Match, e.ContextWindow)
		}
		if e.Tier != "" {
			if _, ok := ParseModelTier(e.Tier); !ok {
				t.Fatalf("catalog entry %q has invalid tier label %q", e.Match, e.Tier)
			}
		}
	}

	if got := inferRouteTargetTier("moonshot/kimi-k2.5"); got != TierLarge {
		t.Fatalf("inferRouteTargetTier(kimi-k2.5) = %v, want TierLarge from catalog", got)
	}
	if got := inferRouteTargetTier("openai/gpt-4o"); got != TierLarge {
		t.Fatalf("inferRouteTargetTier(gpt-4o) = %v, want TierLarge from catalog", got)
	}
	if got := inferRouteTargetTier("ollama/gemma4"); got != TierLarge {
		t.Fatalf("inferRouteTargetTier(gemma4) = %v, want TierLarge from catalog", got)
	}
	if got := inferRouteTargetTier("unknown/brand-new-model"); got != TierMedium {
		t.Fatalf("inferRouteTargetTier(unknown) = %v, want TierMedium default", got)
	}
}
