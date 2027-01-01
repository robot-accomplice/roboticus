package core

import (
	"os"
	"path/filepath"
	"testing"
)

// RECORDED (ABORT premortem, v1.7.0). Rates used to live in each [providers.*] block, and were
// unusable there: a serialized roboticus.toml writes cost_per_input_token = 0.0 for every
// provider, shadowing the shipped rates. Measured on the live instances at the time -- prod had
// 19 of 19 providers at 0.0, including openai and anthropic, which the bundled config prices.
// So the daily inference ceiling could never fire for ANY provider on ANY real install.
//
// These tests pin the two properties that fix demands: rates are owned in one place, and that
// place is editable without rebuilding.

func TestBundledPricing_SeedIsValidAndPricesTheProvidersItClaims(t *testing.T) {
	p, err := LoadPricing("")
	if err != nil {
		t.Fatalf("the embedded seed must always parse; a broken seed prices every provider at zero: %v", err)
	}
	for _, name := range []string{"openai", "anthropic", "deepseek", "moonshot", "groq", "mistral", "together", "xai"} {
		in, out, ok := p.For(name)
		if !ok {
			t.Errorf("provider %q has no seed rate, so unattended runs will refuse it", name)
			continue
		}
		if in <= 0 || out <= 0 {
			t.Errorf("provider %q priced at in=%g out=%g; a zero rate is exactly the defect", name, in, out)
		}
	}
}

// The deliberate absences. These fail closed by design, and the test states so, so a later reader
// does not "helpfully" price them from a guess.
func TestBundledPricing_UnsourcedProvidersAreAbsentNotZeroed(t *testing.T) {
	p, err := LoadPricing("")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"openrouter", "fireworks", "cerebras", "venice"} {
		if _, _, ok := p.For(name); ok {
			t.Errorf("provider %q is priced in the seed, but no authoritative vendor rate was sourced for it; "+
				"an invented rate on a money guard is worse than failing closed", name)
		}
	}
}

// The property the whole file exists for: an operator changes a price by editing a file, with no
// rebuild and no code change.
func TestLoadPricing_InstanceFileOverridesSeedWithoutCodeChange(t *testing.T) {
	dir := t.TempDir()
	const edited = 0.00000999
	write(t, dir, `[providers.deepseek]
cost_per_input_token = 0.00000999
cost_per_output_token = 0.00000999
`)
	p, err := LoadPricing(dir)
	if err != nil {
		t.Fatalf("a valid instance file must load: %v", err)
	}
	in, out, ok := p.For("deepseek")
	if !ok || in != edited || out != edited {
		t.Fatalf("instance rate did not take effect: got in=%g out=%g ok=%v", in, out, ok)
	}
}

// Overriding one vendor must not silently delete every other vendor's rate, or a one-line price
// correction would un-price the whole catalog and fail every provider closed.
func TestLoadPricing_OverrideIsPerProviderNotWholeFile(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[providers.deepseek]\ncost_per_input_token = 0.000009\ncost_per_output_token = 0.000009\n")
	p, err := LoadPricing(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := p.For("openai"); !ok {
		t.Fatal("overriding deepseek dropped openai's seed rate; a single price correction must not un-price the catalog")
	}
}

func TestLoadPricing_MissingInstanceFileIsNormal(t *testing.T) {
	p, err := LoadPricing(t.TempDir())
	if err != nil {
		t.Fatalf("no instance file is the default state, not an error: %v", err)
	}
	if _, _, ok := p.For("openai"); !ok {
		t.Fatal("seed rates must remain in force when no instance file exists")
	}
}

// A malformed file must not fall back to the seed: the operator would believe their edited rates
// are live while the old ones are being charged against.
func TestLoadPricing_MalformedInstanceFileFailsLoudly(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[providers.deepseek\ncost_per_input_token = ")
	if _, err := LoadPricing(dir); err == nil {
		t.Fatal("a malformed pricing file loaded silently; the operator would think their edit was in force")
	}
}

// The predictable authoring mistake: vendors quote per 1M tokens, so entering the quoted number
// verbatim is off by a factor of a million. Caught and named rather than charged.
func TestLoadPricing_RejectsPerMillionRateEnteredAsPerToken(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[providers.deepseek]\ncost_per_input_token = 1.32\ncost_per_output_token = 3.96\n")
	_, err := LoadPricing(dir)
	if err == nil {
		t.Fatal("a per-1M rate entered as per-token was accepted; the ceiling would fire on the first turn")
	}
	if !contains(err.Error(), "1000000") {
		t.Errorf("the error must tell the operator the actual fix (divide by 1000000), got: %v", err)
	}
}

func TestLoadPricing_RejectsNegativeRate(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "[providers.deepseek]\ncost_per_input_token = -0.001\n")
	if _, err := LoadPricing(dir); err == nil {
		t.Fatal("a negative rate was accepted; spend would count DOWN and the ceiling would never bind")
	}
}

func write(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, PricingFileName), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
