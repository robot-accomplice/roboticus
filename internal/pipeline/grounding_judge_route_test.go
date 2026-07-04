package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/testutil"
)

// TestGroundingJudgeRouteSlow pins the all-in-on-shaping skip: the grounding judge
// is skipped when there is no healthy non-local route (it would run slow on the
// local host, a storm suspect, and its forgiveness is redundant since exhaustion
// delivers content). With a healthy cloud route present, it is not skipped.
func TestGroundingJudgeRouteSlow(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background() // no per-turn override -> effective route is the primary

	localOnly, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{Name: llm.SidecarChatProviderName, URL: "http://127.0.0.1:11436", Format: llm.FormatOpenAI, IsLocal: true}},
		Primary:   llm.SidecarChatRoutingSpec(),
	}, store)
	if err != nil {
		t.Fatalf("build local-only service: %v", err)
	}
	if got := New(PipelineDeps{Store: store, LLM: localOnly}).groundingJudgeRouteSlow(ctx); !got {
		t.Fatal("local-only routing must skip the grounding judge (route is slow)")
	}

	withCloud, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{
			{Name: llm.SidecarChatProviderName, URL: "http://127.0.0.1:11436", Format: llm.FormatOpenAI, IsLocal: true},
			{Name: "openai", URL: "https://api.openai.com", Format: llm.FormatOpenAI},
		},
		Primary: "openai/gpt-4o",
	}, store)
	if err != nil {
		t.Fatalf("build cloud service: %v", err)
	}
	if got := New(PipelineDeps{Store: store, LLM: withCloud}).groundingJudgeRouteSlow(ctx); got {
		t.Fatal("a cloud PRIMARY route must NOT skip the grounding judge")
	}

	// PROD/strixfeind scenario (the F28/storm route-blindness bug): a cloud provider
	// is CONFIGURED but the PRIMARY route is local, so the call (and its re-runs) ride
	// the slow local primary and must be skipped. The old Status()-based check returned
	// false here (a healthy cloud provider existed) and let the wedge through.
	cloudConfiguredLocalPrimary, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{
			{Name: llm.SidecarChatProviderName, URL: "http://127.0.0.1:11436", Format: llm.FormatOpenAI, IsLocal: true},
			{Name: "openai", URL: "https://api.openai.com", Format: llm.FormatOpenAI},
		},
		Primary: llm.SidecarChatRoutingSpec(), // local primary, cloud merely configured
	}, store)
	if err != nil {
		t.Fatalf("build cloud-configured/local-primary service: %v", err)
	}
	if got := New(PipelineDeps{Store: store, LLM: cloudConfiguredLocalPrimary}).groundingJudgeRouteSlow(ctx); !got {
		t.Fatal("cloud configured-but-off with a LOCAL primary must still skip the judge (route-aware, not provider-configured)")
	}
}

// TestGroundingJudgeRouteSlow_EffectiveOverride pins the F28 route-gate fix (Option C):
// the gate resolves the EFFECTIVE per-turn route via the model override, not Primary().
// On a CLOUD-primary host an agency/prefer-local turn binds to the bundled-local route;
// the gate must see that and skip the slow-local judge — the exact wedge the old
// Primary()-based gate let through.
func TestGroundingJudgeRouteSlow_EffectiveOverride(t *testing.T) {
	store := testutil.TempStore(t)
	cloudPrimary, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{
			{Name: llm.SidecarChatProviderName, URL: "http://127.0.0.1:11436", Format: llm.FormatOpenAI, IsLocal: true},
			{Name: "openai", URL: "https://api.openai.com", Format: llm.FormatOpenAI},
		},
		Primary: "openai/gpt-4o", // CLOUD primary
	}, store)
	if err != nil {
		t.Fatalf("build cloud-primary service: %v", err)
	}
	p := New(PipelineDeps{Store: store, LLM: cloudPrimary})

	// No override: effective route = the cloud primary -> NOT slow -> judge runs.
	if got := p.groundingJudgeRouteSlow(context.Background()); got {
		t.Fatal("cloud primary with no override must NOT skip the judge")
	}
	// Per-turn override to the bundled-local route (the agency/prefer-local binding):
	// the effective route is local, so the judge must be skipped even though Primary()
	// is cloud. This is the F28 wedge a Primary()-based gate let through.
	overridden := core.WithModelOverride(context.Background(), llm.SidecarChatRoutingSpec())
	if got := p.groundingJudgeRouteSlow(overridden); !got {
		t.Fatal("a per-turn override to the bundled-local route must skip the judge (effective route, not Primary())")
	}
}
