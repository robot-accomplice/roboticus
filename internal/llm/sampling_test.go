package llm

import (
	"encoding/json"
	"os"
	"testing"

	toml "github.com/pelletier/go-toml/v2"
)

// These tests pin the fix for KOP-187 (#435). They assert on the MARSHALLED WIRE BYTES rather
// than on the conformance helper directly, because the defect was never "the helper
// computes the wrong number" -- it was that a caller's temperature reached a provider
// that rejects it. The bytes are the thing the provider sees.

// measuredFixedTemperatureModels are the models proven on 2026-07-31 to reject any
// temperature but 1 against https://api.moonshot.ai/v1 (HTTP 400 "invalid
// temperature: only 1 is allowed for this model"; HTTP 200 at temperature 1).
var measuredFixedTemperatureModels = []string{"kimi-k3", "kimi-k2.7-code", "kimi-k2.6", "kimi-k2.5"}

// measuredFreeTemperatureModels are models on the SAME provider and key proven in the
// same session to accept temperature 0 (HTTP 200). They are why the declaration is
// keyed per model instead of per provider.
var measuredFreeTemperatureModels = []string{"moonshot-v1-8k", "moonshot-v1-32k", "moonshot-v1-auto"}

func moonshotTestClient(t *testing.T, format APIFormat) *Client {
	t.Helper()
	fixed := map[string]float64{}
	for _, m := range measuredFixedTemperatureModels {
		fixed[m] = 1.0
	}
	c, err := NewClientWithHTTP(&Provider{
		Name:     "moonshot",
		URL:      "https://api.moonshot.ai",
		Format:   format,
		Behavior: ProviderBehavior{FixedTemperatureModels: fixed},
	}, nil)
	if err != nil {
		t.Fatalf("NewClientWithHTTP: %v", err)
	}
	return c
}

// payloadTemperature marshals a request and reports the temperature actually placed
// on the wire, and whether the key was present at all.
func payloadTemperature(t *testing.T, c *Client, model string, requested *float64) (float64, bool) {
	t.Helper()
	body, err := c.marshalRequest(&Request{
		Model:       model,
		Messages:    []Message{{Role: "user", Content: "hello"}},
		Temperature: requested,
	})
	if err != nil {
		t.Fatalf("marshalRequest(%s): %v", model, err)
	}
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	raw, ok := payload["temperature"]
	if !ok {
		return 0, false
	}
	v, isNum := raw.(float64)
	if !isNum {
		t.Fatalf("temperature on the wire is %T, not a number", raw)
	}
	return v, true
}

func ptr(f float64) *float64 { return &f }

// TestConformSampling_DeclaredModelNeverReceivesARejectedTemperature is the core
// assertion: a caller asking for determinism against a model that forbids it must not
// produce a request the provider will reject.
func TestConformSampling_DeclaredModelNeverReceivesARejectedTemperature(t *testing.T) {
	c := moonshotTestClient(t, FormatOpenAI)
	for _, model := range measuredFixedTemperatureModels {
		got, present := payloadTemperature(t, c, model, ptr(DeterministicTemperature))
		if !present {
			t.Errorf("%s: temperature absent from the payload; the constraint is a FIXED value, not an omission", model)
			continue
		}
		if got != 1.0 {
			t.Errorf("%s: temperature %v reached the wire; this provider rejects anything but 1 with HTTP 400", model, got)
		}
	}
}

// TestConformSampling_UndeclaredModelOnTheSameProviderIsUntouched is the test that
// makes the per-model design load-bearing. A provider-wide flag would pass the test
// above and silently destroy determinism for these models, which measurably accept
// temperature 0. If someone "simplifies" this to a provider-level boolean, this fails.
func TestConformSampling_UndeclaredModelOnTheSameProviderIsUntouched(t *testing.T) {
	c := moonshotTestClient(t, FormatOpenAI)
	for _, model := range measuredFreeTemperatureModels {
		got, present := payloadTemperature(t, c, model, ptr(DeterministicTemperature))
		if !present {
			t.Errorf("%s: temperature was stripped; this model accepts 0 and callers rely on determinism", model)
			continue
		}
		if got != DeterministicTemperature {
			t.Errorf("%s: temperature rewritten to %v; only DECLARED models may be conformed, or the "+
				"framework is asserting a constraint nobody measured", model, got)
		}
	}
}

// TestConformSampling_AppliesOnEveryWireFormat guards the chokepoint choice. The fix
// lives in prepareRequest precisely so no format can bypass it; patching the three
// individual payload sites would have left a fourth path unprotected.
func TestConformSampling_AppliesOnEveryWireFormat(t *testing.T) {
	for _, format := range []APIFormat{FormatOpenAI, FormatAnthropic, FormatOpenAIResponses, FormatOllama} {
		c := moonshotTestClient(t, format)
		got, present := payloadTemperature(t, c, "kimi-k3", ptr(DeterministicTemperature))
		if !present {
			t.Errorf("format %s: temperature absent", format)
			continue
		}
		if got != 1.0 {
			t.Errorf("format %s: temperature %v bypassed conformance; the %s serializer is not "+
				"protected by the chokepoint", format, got, format)
		}
	}
}

// TestConformSampling_AbsentTemperatureStaysAbsent pins that conformance never ADDS a
// parameter. A caller that omits temperature is inheriting the model default on
// purpose, and inventing one would change sampling behaviour nobody asked to change.
func TestConformSampling_AbsentTemperatureStaysAbsent(t *testing.T) {
	c := moonshotTestClient(t, FormatOpenAI)
	if _, present := payloadTemperature(t, c, "kimi-k3", nil); present {
		t.Error("conformance invented a temperature for a request that deliberately omitted one")
	}
}

// TestBundledDefaultsDeclareEveryMeasuredModel keeps the shipped configuration in sync
// with the measurement. The code path above is inert for any model the config does not
// declare, so a correct chokepoint plus an empty declaration still ships the bug.
func TestBundledDefaultsDeclareEveryMeasuredModel(t *testing.T) {
	raw, err := os.ReadFile("../core/bundled_providers.toml")
	if err != nil {
		t.Fatalf("read bundled_providers.toml: %v", err)
	}
	var bundled struct {
		Providers map[string]struct {
			Behavior struct {
				FixedTemperatureModels map[string]float64 `toml:"fixed_temperature_models"`
			} `toml:"behavior"`
		} `toml:"providers"`
	}
	if err := toml.Unmarshal(raw, &bundled); err != nil {
		t.Fatalf("parse bundled_providers.toml: %v", err)
	}
	declared := bundled.Providers["moonshot"].Behavior.FixedTemperatureModels
	if len(declared) == 0 {
		t.Fatal("moonshot declares no fixed_temperature_models; the shipped config cannot protect any caller")
	}
	for _, model := range measuredFixedTemperatureModels {
		got, ok := declared[model]
		if !ok {
			t.Errorf("%s was measured as fixed-temperature but is not declared in the bundled config", model)
			continue
		}
		if got != 1.0 {
			t.Errorf("%s declared as %v; the provider accepts only 1", model, got)
		}
	}
	for _, model := range measuredFreeTemperatureModels {
		if _, ok := declared[model]; ok {
			t.Errorf("%s accepts temperature 0 but is declared fixed; that asserts a constraint "+
				"contradicted by measurement", model)
		}
	}
}
