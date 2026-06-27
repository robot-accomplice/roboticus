package pipeline

import (
	"testing"

	"roboticus/internal/llm"
	"roboticus/testutil"
)

// TestGroundingJudgeRouteSlow pins the all-in-on-shaping skip: the grounding judge
// is skipped when there is no healthy non-local route (it would run slow on the
// local host, a storm suspect, and its forgiveness is redundant since exhaustion
// delivers content). With a healthy cloud route present, it is not skipped.
func TestGroundingJudgeRouteSlow(t *testing.T) {
	store := testutil.TempStore(t)

	localOnly, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{Name: llm.SidecarChatProviderName, URL: "http://127.0.0.1:11436", Format: llm.FormatOpenAI, IsLocal: true}},
		Primary:   llm.SidecarChatRoutingSpec(),
	}, store)
	if err != nil {
		t.Fatalf("build local-only service: %v", err)
	}
	if got := New(PipelineDeps{Store: store, LLM: localOnly}).groundingJudgeRouteSlow(); !got {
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
	if got := New(PipelineDeps{Store: store, LLM: withCloud}).groundingJudgeRouteSlow(); got {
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
	if got := New(PipelineDeps{Store: store, LLM: cloudConfiguredLocalPrimary}).groundingJudgeRouteSlow(); !got {
		t.Fatal("cloud configured-but-off with a LOCAL primary must still skip the judge (route-aware, not provider-configured)")
	}
}
