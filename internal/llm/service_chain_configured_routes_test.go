// Code organization: test file split by responsibility (~500-line cap).
//
// These tests pin the configured-routes-only invariant for the inference
// chain: routing must never ATTEMPT a model/provider the operator did not
// configure. The defect (operator symptom, Windows): when a model floundered,
// the chain fanned out across ALL registered providers with the original model
// name, attempting unconfigured routes that mostly error ("fall back to a model
// that is not configured, which barfs errors"). The legitimate seeding paths
// (explicit provider/model, bare-model-via-configured-primary, configured
// fallbacks) cover every intended route; the blind fanout only ever added
// unconfigured attempts.
package llm

import (
	"context"
	"errors"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// twoProviderService builds a Service with two registered providers and the
// supplied primary, exercising the real chain builders. Providers point at
// unroutable URLs because these tests only inspect chain construction, not
// network behavior.
func twoProviderService(t *testing.T, primary string, fallbacks []string) *Service {
	t.Helper()
	svc, err := NewService(ServiceConfig{
		Primary:   primary,
		Fallbacks: fallbacks,
		Providers: []Provider{
			{Name: "ollama", URL: "http://ollama.invalid", Format: FormatOpenAI, IsLocal: true},
			{Name: "openai", URL: "http://openai.invalid", Format: FormatOpenAI},
		},
	}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc
}

// TestBuildProviderChain_BareModelNoConfiguredPrimaryDoesNotFanOut is the
// primary RED proof. A bare model name ("gpt-4") with NO configured primary and
// NO matching provider name must NOT produce a chain that spans every
// registered provider. Pre-fix, buildProviderChain fanned out across all
// providers (ollama + openai), attempting an OpenAI model name on the ollama
// provider the operator never configured for it.
func TestBuildProviderChain_BareModelNoConfiguredPrimaryDoesNotFanOut(t *testing.T) {
	svc := twoProviderService(t, "", nil) // no configured primary
	req := &Request{Model: "gpt-4"}

	chain, err := svc.buildProviderChain(req)
	if err != nil {
		t.Fatalf("buildProviderChain err = %v", err)
	}
	if len(chain) != 0 {
		t.Fatalf("chain for unconfigured bare model = %+v (len %d), want empty (configured routes only)", chain, len(chain))
	}
}

// TestBuildStreamChain_BareModelNoConfiguredPrimaryDoesNotFanOut is the
// streaming-path RED proof. buildStreamChain had its own inline fanout for the
// no-primary bare-model case.
func TestBuildStreamChain_BareModelNoConfiguredPrimaryDoesNotFanOut(t *testing.T) {
	svc := twoProviderService(t, "", nil)
	req := &Request{Model: "gpt-4"}

	chain := svc.buildStreamChain(req)
	if len(chain) != 0 {
		t.Fatalf("stream chain for unconfigured bare model = %+v (len %d), want empty (configured routes only)", chain, len(chain))
	}
}

// TestCompleteWithFallback_NoConfiguredRouteReturnsClassifiedError proves the
// terminal outcome: an empty chain yields a CLEAN, classified
// "no-model-configured" error (not a blind attempt, not a raw provider barf).
// The error string must satisfy the pipeline's isNoModelConfiguredFailure
// classifier so the UI shows actionable recovery copy.
func TestCompleteWithFallback_NoConfiguredRouteReturnsClassifiedError(t *testing.T) {
	svc := twoProviderService(t, "", nil)

	_, err := svc.completeWithFallback(context.Background(), &Request{
		Model:    "gpt-4",
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err == nil {
		t.Fatal("completeWithFallback err = nil, want classified no-model-configured error")
	}
	// Mirror pipeline.isNoModelConfiguredFailure: "no providers available" and
	// "no provider route available" are the classified no-model-configured cases.
	lower := strings.ToLower(err.Error())
	if !strings.Contains(lower, "no providers available") && !strings.Contains(lower, "no provider route available") {
		t.Fatalf("err = %q, want a classified no-model-configured message", err.Error())
	}
}

// --- Preservation tests: legitimate seeding paths must still build correctly. ---

// TestBuildProviderChain_ExplicitProviderModelSeedsConfiguredRoute confirms an
// explicit "provider/model" still seeds exactly that route.
func TestBuildProviderChain_ExplicitProviderModelSeedsConfiguredRoute(t *testing.T) {
	svc := twoProviderService(t, "", nil)
	chain, err := svc.buildProviderChain(&Request{Model: "openai/gpt-4o"})
	if err != nil {
		t.Fatalf("buildProviderChain err = %v", err)
	}
	if len(chain) == 0 {
		t.Fatal("explicit provider/model produced empty chain")
	}
	if chain[0].provider != "openai" || chain[0].model != "gpt-4o" {
		t.Fatalf("chain[0] = %+v, want {openai gpt-4o}", chain[0])
	}
}

// TestBuildProviderChain_BareModelRoutesThroughConfiguredPrimary confirms a
// bare model name routes through the configured primary provider (the
// legitimate, configured path the fanout removal must not break).
func TestBuildProviderChain_BareModelRoutesThroughConfiguredPrimary(t *testing.T) {
	svc := twoProviderService(t, "openai", nil)
	chain, err := svc.buildProviderChain(&Request{Model: "gpt-4"})
	if err != nil {
		t.Fatalf("buildProviderChain err = %v", err)
	}
	if len(chain) == 0 {
		t.Fatal("bare model with configured primary produced empty chain")
	}
	if chain[0].provider != "openai" || chain[0].model != "gpt-4" {
		t.Fatalf("chain[0] = %+v, want {openai gpt-4}", chain[0])
	}
}

// TestBuildProviderChain_ConfiguredFallbacksStillAppended confirms configured
// fallbacks are still appended after the primary-seeded route.
func TestBuildProviderChain_ConfiguredFallbacksStillAppended(t *testing.T) {
	svc := twoProviderService(t, "ollama/llama3", []string{"openai/gpt-4o"})
	chain, err := svc.buildProviderChain(&Request{Model: "ollama/llama3"})
	if err != nil {
		t.Fatalf("buildProviderChain err = %v", err)
	}
	var hasPrimary, hasFallback bool
	for _, pm := range chain {
		if pm.provider == "ollama" && pm.model == "llama3" {
			hasPrimary = true
		}
		if pm.provider == "openai" && pm.model == "gpt-4o" {
			hasFallback = true
		}
	}
	if !hasPrimary {
		t.Errorf("chain %+v missing configured primary route", chain)
	}
	if !hasFallback {
		t.Errorf("chain %+v missing configured fallback route", chain)
	}
}

// TestBuildProviderChain_NoEscalateUnconfiguredModelReturnsError confirms the
// NoEscalate path already returns its explicit-route error (and never fans
// out). Removing the escalating fanout must leave this semantics intact.
func TestBuildProviderChain_NoEscalateUnconfiguredModelReturnsError(t *testing.T) {
	svc := twoProviderService(t, "", nil)
	_, err := svc.buildProviderChain(&Request{Model: "gpt-4", NoEscalate: true})
	if err == nil {
		t.Fatal("NoEscalate unconfigured model err = nil, want explicit-route error")
	}
	if !errors.Is(err, core.ErrLLM) {
		t.Fatalf("err category = %v, want ErrLLM", err)
	}
}
