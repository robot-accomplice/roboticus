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
		t.Fatal("a healthy cloud route must NOT skip the grounding judge")
	}
}
