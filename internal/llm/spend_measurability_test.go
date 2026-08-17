package llm

import (
	"context"
	"math"
	"os"
	"testing"

	toml "github.com/pelletier/go-toml/v2"

	"roboticus/internal/core"
)

// RECORDED (ABORT premortem, v1.7.0 frozen HEAD ff0ad6e4). The daily inference ceiling ships ON
// at $50/day and was arithmetically inert for ten of the paid providers in the bundled config.
// The chain: Usage.Cost is the ONLY term ever written to inference_costs.cost (there is no
// provider-reported cost anywhere), so a provider with no configured rate records 0.00 on every
// call, `spent < budget` stays true forever, and the ceiling never fires for the unattended
// callers it exists to stop.
//
// These tests pin the distinction the config could not previously express: a zero that is TRUE
// (a local provider bills nothing) versus a zero that is MISSING (a paid provider nobody priced).

func TestSpendMeasurable_LocalProviderIsMeasurableAtZero(t *testing.T) {
	p := &Provider{Name: "ollama", IsLocal: true}
	if !p.SpendMeasurable() {
		t.Fatal("a local provider genuinely bills nothing, so 0.00 is its CORRECT cost; " +
			"treating it as unmeasurable would refuse the free route the product depends on")
	}
}

func TestSpendMeasurable_PricedProviderIsMeasurable(t *testing.T) {
	p := &Provider{Name: "openai", CostPerInputTok: 0.00003, CostPerOutputTok: 0.00006}
	if !p.SpendMeasurable() {
		t.Fatal("a provider with a real rate produces a real cost; it must be measurable")
	}
}

// The defect itself: a PAID provider with no rate is indistinguishable from a free one unless
// something draws this line.
func TestSpendMeasurable_UnpricedPaidProviderIsNotMeasurable(t *testing.T) {
	p := &Provider{Name: "deepseek"} // not local, no rate, no declared reason
	if p.SpendMeasurable() {
		t.Fatal("an unpriced non-local provider was reported measurable; every call would record " +
			"cost 0.00 and the daily ceiling would never fire while real money was spent")
	}
}

// A flat subscription bills by plan, not per token, so its zero rate is a decision rather than an
// omission -- and the config has to be able to SAY so, or the two cases stay indistinguishable.
func TestSpendMeasurable_DeclaredUnmeteredProviderIsMeasurable(t *testing.T) {
	p := &Provider{Name: "kimi", UnmeteredReason: "flat subscription billed by plan tier"}
	if !p.SpendMeasurable() {
		t.Fatal("a provider whose zero rate is explicitly justified must be measurable; " +
			"otherwise there is no way to express legitimate non-per-token billing")
	}
}

// The aggravator, and the reason a missing rate is worse than merely unrecorded: cost-aware
// selection picks the SMALLEST Cost, so an unpriced paid provider left at 0.0 does not just
// escape the ceiling -- it OUTRANKS every correctly-priced provider and attracts exactly the
// traffic whose spend is invisible.
func TestRouteTargetCost_UnpricedPaidProviderRanksLastNotFirst(t *testing.T) {
	unpriced := &Provider{Name: "deepseek"}
	priced := &Provider{Name: "openai", CostPerOutputTok: 0.00006}
	free := &Provider{Name: "ollama", IsLocal: true}

	if got := routeTargetCost(unpriced); got != unmeasurableRouteCost {
		t.Fatalf("unpriced paid provider ranked at cost %v; cost-aware routing selects the "+
			"cheapest, so anything but last makes it the preferred route", got)
	}
	if routeTargetCost(unpriced) <= routeTargetCost(priced) {
		t.Fatal("an unpriced provider must never rank cheaper than a priced one")
	}
	if got := routeTargetCost(free); got != 0 {
		t.Fatalf("a local provider must keep its true zero cost, got %v", got)
	}
	if got := routeTargetCost(priced); got != 0.00006 {
		t.Fatalf("a priced provider must rank by its real rate, got %v", got)
	}
}

// The guard binds on the UNATTENDED path only, matching SpendAuthorizer's existing meaning.
func TestRefuseUnmeasurableSpend(t *testing.T) {
	pm := providerModel{provider: "deepseek", model: "deepseek-v4-flash"}
	unpriced := &Provider{Name: "deepseek"}

	t.Run("unattended run refuses an unaccountable provider", func(t *testing.T) {
		s := &Service{dailyInferenceBudget: 50.0}
		if err := s.refuseUnmeasurableSpend(context.Background(), unpriced, pm); err == nil {
			t.Fatal("unattended run proceeded on a provider whose spend cannot be counted; " +
				"the ceiling is configured but cannot bind, which is the fail-open case")
		}
	})

	t.Run("attended run is allowed to decide for itself", func(t *testing.T) {
		s := &Service{dailyInferenceBudget: 50.0, spendAuth: allowSpendAuthorizer{}}
		if err := s.refuseUnmeasurableSpend(context.Background(), unpriced, pm); err != nil {
			t.Fatalf("an operator is present and can see the spend; refusing is not ours to do: %v", err)
		}
	})

	t.Run("no configured ceiling means nothing to enforce", func(t *testing.T) {
		s := &Service{dailyInferenceBudget: 0}
		if err := s.refuseUnmeasurableSpend(context.Background(), unpriced, pm); err != nil {
			t.Fatalf("with no budget there is no ceiling to protect, so no route may be refused: %v", err)
		}
	})

	t.Run("a priced provider is never refused", func(t *testing.T) {
		s := &Service{dailyInferenceBudget: 50.0}
		priced := &Provider{Name: "openai", CostPerOutputTok: 0.00006}
		if err := s.refuseUnmeasurableSpend(context.Background(), priced, pm); err != nil {
			t.Fatalf("a measurable provider must pass: %v", err)
		}
	})
}

// knownUnmeasurableProviders are shipped providers deliberately left unpriced, each for a stated
// reason. They are UNMEASURABLE by design and fail closed on unattended runs. Listing them here
// makes the choice explicit and greppable instead of an accident that looks like free inference.
var knownUnmeasurableProviders = map[string]string{
	"openrouter": "prices per underlying model, so no single provider-level rate is correct",
	"fireworks":  "no authoritative vendor per-token rate table found at seed time",
	"cerebras":   "public pricing quotes subscription tiers, not per-token rates",
	"venice":     "no reachable public per-token rate table at seed time",
}

// The ratchet. The mechanism is worthless if a provider can be added with no rate and no
// declaration -- that is how all ten got there. Every non-local provider that can serve inference
// must be priced IN THE PRICING CATALOG, declared unmetered, or knowingly listed above. Rates are
// read from the catalog, never from the provider block, because the provider block is the surface
// that shadowed them to zero on every live instance.
func TestBundledProviders_EveryMeteredChatProviderIsPricedOrDeclared(t *testing.T) {
	raw, err := os.ReadFile("../core/bundled_providers.toml")
	if err != nil {
		t.Fatalf("read bundled_providers.toml: %v", err)
	}
	var bundled struct {
		Providers map[string]struct {
			ChatPath        string `toml:"chat_path"`
			IsLocal         bool   `toml:"is_local"`
			UnmeteredReason string `toml:"unmetered_reason"`
		} `toml:"providers"`
	}
	if err := toml.Unmarshal(raw, &bundled); err != nil {
		t.Fatalf("parse bundled_providers.toml: %v", err)
	}
	if len(bundled.Providers) == 0 {
		t.Fatal("parsed no providers; the ratchet would pass vacuously")
	}
	pricing, err := core.LoadPricing("")
	if err != nil {
		t.Fatalf("load pricing catalog: %v", err)
	}

	seenUnmeasurable := map[string]bool{}
	for name, p := range bundled.Providers {
		if p.IsLocal || p.ChatPath == "" {
			continue // free, or cannot reach inference at all
		}
		if _, _, priced := pricing.For(name); priced || p.UnmeteredReason != "" {
			continue
		}
		if _, known := knownUnmeasurableProviders[name]; known {
			seenUnmeasurable[name] = true
			continue
		}
		t.Errorf("provider %q is a paid chat provider with no rate in the pricing catalog: every call "+
			"through it records cost 0.00, so the daily inference ceiling cannot bind and cost-aware "+
			"routing treats it as the cheapest route. Add a rate to internal/core/pricing.toml, or "+
			"unmetered_reason if it does not bill per token, or list it in knownUnmeasurableProviders "+
			"to fail closed deliberately", name)
	}

	// Keep the escape hatch honest: an entry that no longer applies must not linger and silently
	// bless a provider that has since been priced.
	for name := range knownUnmeasurableProviders {
		if _, ok := bundled.Providers[name]; !ok {
			t.Errorf("knownUnmeasurableProviders lists %q, which is not in the bundled config", name)
			continue
		}
		if !seenUnmeasurable[name] {
			t.Errorf("%q is listed as knowingly unmeasurable but is now priced or declared; "+
				"remove the exemption so it cannot mask a future regression", name)
		}
	}
}

// Guards the sentinel itself: cost-aware comparison is a plain `<`, so the unmeasurable value has
// to survive arithmetic as the largest cost rather than overflowing to something small.
func TestUnmeasurableRouteCost_IsTheLargestCost(t *testing.T) {
	if unmeasurableRouteCost != math.MaxFloat64 {
		t.Fatalf("unmeasurableRouteCost = %v, want math.MaxFloat64", unmeasurableRouteCost)
	}
	if !(unmeasurableRouteCost > 1000.0) {
		t.Fatal("the unmeasurable sentinel must exceed any plausible real rate")
	}
}

// allowSpendAuthorizer stands in for a present operator: its only job here is to be non-nil, so
// the attended path is exercised distinctly from the unattended one.
type allowSpendAuthorizer struct{}

func (allowSpendAuthorizer) AuthorizeOverspend(context.Context, float64, float64) bool { return true }
