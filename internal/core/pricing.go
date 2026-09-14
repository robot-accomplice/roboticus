// Code organization: part of package core. Provider inference PRICING, owned separately from
// provider connection config so a vendor price change is a data edit rather than a code change
// and a release. See pricing.toml for the operator-facing contract.
package core

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"

	toml "github.com/pelletier/go-toml/v2"
)

//go:embed pricing.toml
var bundledPricingTOML string

// PricingFileName is the instance-local override, read from the config directory. Its presence is
// the whole refresh story: edit the numbers, restart, done.
const PricingFileName = "pricing.toml"

// maxPlausibleTokenRate bounds a per-TOKEN rate. Vendors quote per 1M tokens, so the predictable
// authoring mistake is entering 1.32 where 0.00000132 was meant -- a factor of a million, which
// would make the daily ceiling fire on the first turn and look like a broken product rather than
// a typo. No real per-token rate approaches a cent, so anything above this is rejected and named.
const maxPlausibleTokenRate = 0.01

// ProviderPricing is one provider's rates plus the provenance that lets a reader judge whether
// they are still true. Source and Retrieved are documentation, never used in arithmetic.
type ProviderPricing struct {
	Source             string  `toml:"source"`
	Retrieved          string  `toml:"retrieved"`
	CostPerInputToken  float64 `toml:"cost_per_input_token"`
	CostPerOutputToken float64 `toml:"cost_per_output_token"`
}

// Pricing is the resolved rate table: the embedded seed, with any instance-local file replacing
// the providers it names.
type Pricing struct {
	providers map[string]ProviderPricing
}

type pricingFile struct {
	Providers map[string]ProviderPricing `toml:"providers"`
}

// For returns the rates for a provider. ok is false when the provider has no entry, which means
// UNMEASURABLE -- not free. Callers must not substitute zero for a missing rate; that is the
// fail-open this whole mechanism exists to prevent.
func (p Pricing) For(provider string) (in, out float64, ok bool) {
	if p.providers == nil {
		return 0, 0, false
	}
	pp, ok := p.providers[provider]
	if !ok || (pp.CostPerInputToken == 0 && pp.CostPerOutputToken == 0) {
		return 0, 0, false
	}
	return pp.CostPerInputToken, pp.CostPerOutputToken, true
}

// LoadPricing resolves the rate table for an instance. A missing instance file is normal and
// leaves the embedded seed in force.
//
// A MALFORMED instance file is NOT normal and is not silently ignored: falling back to the seed
// would leave the operator believing the rates they just edited are live when they are not, and
// the failure would surface only as money spent at the wrong price. The error names the file.
func LoadPricing(configDir string) (Pricing, error) {
	seed, err := parsePricing(bundledPricingTOML)
	if err != nil {
		return Pricing{}, fmt.Errorf("core: bundled pricing.toml is invalid: %w", err)
	}
	if configDir == "" {
		return Pricing{providers: seed}, nil
	}

	path := filepath.Join(configDir, PricingFileName)
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Pricing{providers: seed}, nil
	}
	if err != nil {
		return Pricing{}, fmt.Errorf("core: reading %s: %w", path, err)
	}
	override, err := parsePricing(string(raw))
	if err != nil {
		return Pricing{}, fmt.Errorf("core: %s is invalid, so the rates you edited are NOT in force: %w", path, err)
	}
	// Per provider, not whole-file: an operator correcting one vendor's price must not have to
	// restate every other vendor's to keep them.
	for name, pp := range override {
		seed[name] = pp
	}
	return Pricing{providers: seed}, nil
}

func parsePricing(raw string) (map[string]ProviderPricing, error) {
	var f pricingFile
	if err := toml.Unmarshal([]byte(raw), &f); err != nil {
		return nil, err
	}
	out := make(map[string]ProviderPricing, len(f.Providers))
	for name, pp := range f.Providers {
		if pp.CostPerInputToken < 0 || pp.CostPerOutputToken < 0 {
			return nil, fmt.Errorf("provider %q has a negative rate", name)
		}
		if pp.CostPerInputToken > maxPlausibleTokenRate || pp.CostPerOutputToken > maxPlausibleTokenRate {
			return nil, fmt.Errorf(
				"provider %q has an implausible per-token rate (in=%g out=%g); rates are USD per SINGLE token, "+
					"so a vendor's per-1M price must be divided by 1000000",
				name, pp.CostPerInputToken, pp.CostPerOutputToken)
		}
		out[name] = pp
	}
	return out, nil
}
