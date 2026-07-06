package hfcatalog

import "testing"

// TestIsProjectorGGUF pins that multimodal projector GGUFs (CLIP vision adapters,
// "*mmproj*.gguf") are recognized so they are excluded from the chat-model catalog.
// A projector cannot serve chat on its own — the bundled llama.cpp host fails to
// load it ("unsupported model architecture: 'clip'") — so offering one as an
// installable chat model is how a junk, unloadable entry gets pinned into routing.
func TestIsProjectorGGUF(t *testing.T) {
	cases := map[string]bool{
		"gemma-4-26B-it-mmproj.gguf":             true,
		"mmproj-model-f16.gguf":                  true,
		"llava-v1.6-vicuna-mmproj-Q4_0.gguf":     true,
		"vision/MMPROJ.gguf":                     true,
		"Qwen2.5-7B-Instruct-Q4_K_M.gguf":        false,
		"gemma-4-12b-it-qat-q4_0.gguf":           false,
		"Meta-Llama-3.1-8B-Instruct.Q5_K_M.gguf": false,
	}
	for name, want := range cases {
		if got := isProjectorGGUF(name); got != want {
			t.Errorf("isProjectorGGUF(%q) = %v, want %v", name, got, want)
		}
	}
}
