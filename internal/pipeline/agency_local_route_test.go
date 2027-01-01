package pipeline

import (
	"testing"

	"roboticus/internal/llm"
	"roboticus/internal/testutil"
)

// TestFindAgencyLocalRoute_BindsExplicitBundledRoute pins the agency-runs-local
// requirement: an autonomous turn must bind to the EXPLICIT bundled-llama.cpp routing
// spec ("bundled-llama.cpp/bundled-local"), not the bare provider name that
// findLocalModel returns (whose provider->model resolution is unverified). The
// explicit "provider/model" override is also what bypasses the router's
// capability-evidence gate so agency runs free local instead of paid cloud.
func TestFindAgencyLocalRoute_BindsExplicitBundledRoute(t *testing.T) {
	store := testutil.TempStore(t)
	svc, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{
			{Name: llm.SidecarChatProviderName, URL: "http://127.0.0.1:11436", Format: llm.FormatOpenAI, IsLocal: true},
		},
		Primary: llm.SidecarChatRoutingSpec(),
	}, store)
	if err != nil {
		t.Fatalf("build service: %v", err)
	}
	pipe := New(PipelineDeps{Store: store, LLM: svc})

	got := pipe.findAgencyLocalRoute()
	if got != llm.SidecarChatRoutingSpec() {
		t.Fatalf("agency local route = %q, want explicit %q (not the bare provider name)", got, llm.SidecarChatRoutingSpec())
	}
}

func TestFindLocalModel_PrefersConfiguredPrimaryLocalRoute(t *testing.T) {
	store := testutil.TempStore(t)
	svc, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{
			{Name: "sglang", URL: "http://127.0.0.1:30000/v1", Format: llm.FormatOpenAI, IsLocal: true},
			{Name: "vllm", URL: "http://127.0.0.1:8000/v1", Format: llm.FormatOpenAI, IsLocal: true},
			{Name: "llama-cpp", URL: "http://127.0.0.1:8091/v1", Format: llm.FormatOpenAI, IsLocal: true},
		},
		Primary: "llama-cpp/qwen3-30b-a3b",
	}, store)
	if err != nil {
		t.Fatalf("build service: %v", err)
	}
	pipe := New(PipelineDeps{Store: store, LLM: svc})

	for i := 0; i < 20; i++ {
		if got := pipe.findLocalModel(); got != "llama-cpp/qwen3-30b-a3b" {
			t.Fatalf("iter %d: findLocalModel() = %q, want %q", i, got, "llama-cpp/qwen3-30b-a3b")
		}
		if got := pipe.findAgencyLocalRoute(); got != "llama-cpp/qwen3-30b-a3b" {
			t.Fatalf("iter %d: findAgencyLocalRoute() = %q, want %q", i, got, "llama-cpp/qwen3-30b-a3b")
		}
	}
}
