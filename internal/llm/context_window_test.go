package llm

import "testing"

func TestContextWindowForModel(t *testing.T) {
	cases := []struct {
		model string
		want  int
	}{
		// Known families resolve to their real input window (provider prefix stripped).
		{"openai/gpt-4o-mini", 128000},
		{"gpt-4o", 128000},
		{"gpt-4-turbo", 128000},
		{"anthropic/claude-3-5-sonnet", 200000},
		{"deepseek/deepseek-v4-flash", 65536},
		{"ollama/llama3.1:8b", 131072},
		// Qwen3 carries a 256k window and Qwen2.5 a 32k one. One "qwen" rule cannot hold both,
		// and the match was silent: Qwen3 ran on an 8x smaller budget than it has (KOP-408).
		{"ollama/qwen3:30b-a3b", 262144},
		{"bundled-llama.cpp/Qwen3-30B-A3B-Instruct-2507-Q4_K_M.gguf", 262144},
		{"ollama/qwen3.5:35b-a3b", 262144},
		{"ollama/qwen2.5:7b", 32768},
		{"bartowski/Qwen2.5-Coder-7B-Instruct-GGUF", 32768},
		// "qwen32b" is a 32B Qwen2.5 build, not Qwen3: the qwen3 rule must need a separator.
		{"ollama/qwen32b-tq", 32768},
		// Families that matched no rule and fell to the 8k fallback tier (KOP-408).
		{"moonshot/kimi-k2", 262144},
		{"moonshot/kimi-k3", 262144},
		{"moonshot/kimi-latest", 262144},
		{"moonshot/moonshot-v1-128k", 131072},
		{"moonshot/moonshot-v1-32k", 32768},
		{"moonshot/moonshot-v1-8k", 8192},
		{"zhipu/glm-4.6", 131072},
		{"minimax/MiniMax-M2", 196608},
		{"google/gemini-3-flash-preview", 1048576},
		{"google/gemini-2.5-pro", 1048576},
		{"google/gemini-2.0-flash", 1048576},
		{"google/gemini-1.5-pro", 1048576},
		{"google/gemini-1.0-pro", 32768},
		{"google/gemini-pro", 32768},
		{"xai/grok-4", 131072},
		{"cohere/command-r-plus", 128000},
		{"01ai/yi-1.5-34b-chat", 4096},
		{"openai/gpt-5", 272000},
		{"openai/gpt-5-mini", 272000},
		// "k2" alone is not Kimi: this is a 1B local model and must not get a 256k window.
		{"local-chat/k2-horizon-1b-q8", 0},
		{"phi4-mini:latest", 16384},
		{"gemma3:4b-it-qat", 8192},
		// Case-insensitive.
		{"OpenAI/GPT-4o", 128000},
		// Unknown models return 0 so the caller falls back to the configured tier
		// (never over-estimate a window we don't know).
		{"some-unknown-model-xyz", 0},
		{"", 0},
	}
	for _, c := range cases {
		if got := ContextWindowForModel(c.model); got != c.want {
			t.Errorf("ContextWindowForModel(%q) = %d, want %d", c.model, got, c.want)
		}
	}
}

// Every model the benchmark can run must resolve a known window (KOP-408 acceptance). A model
// that resolves 0 is benchmarked on the 8k fallback tier whatever its real window is, so the
// exercise row records a starved-context failure as a property of the model. The catalog and
// the eval candidates ARE the benchmark set; a new entry with an unlisted family fails here
// rather than silently running starved.
func TestContextWindowForModel_EveryBenchmarkModelResolves(t *testing.T) {
	for _, set := range [][]ChatModel{chatModelCatalog, chatModelEvalCandidates} {
		for _, m := range set {
			if got := ContextWindowForModel(m.GGUF.File); got <= 0 {
				t.Errorf("benchmark model %s (%s) resolves window %d, want > 0", m.ID, m.GGUF.File, got)
			}
		}
	}
}
