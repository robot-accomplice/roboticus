package daemon

import (
	"slices"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/hardware"
)

// Every bundled external-application sidecar must honor operator-configured extra_args
// (for example MoE tensor CPU offload flags like -ot / --n-cpu-moe) without rebuilding.
func TestSidecarArgs_AppendOperatorExtraArgs(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Models.LocalChatHost.ExtraArgs = []string{"-ot", ".ffn_.*_exps.=CPU", "  ", "--cache-type-k", "q8_0"}

	tuning := resolveChatTuningFor(&cfg, hardware.Assessment{TotalRAMBytes: 32 * 1024 * 1024 * 1024})
	chatArgs := chatLlamaServerArgs("/models/nemotron.gguf", 11436, tuning)
	wantChatTail := []string{"-ot", ".ffn_.*_exps.=CPU", "--cache-type-k", "q8_0"}
	if len(chatArgs) < len(wantChatTail) || !slices.Equal(chatArgs[len(chatArgs)-len(wantChatTail):], wantChatTail) {
		t.Fatalf("chatLlamaServerArgs tail = %v, want %v (full: %v)", chatArgs[max(0, len(chatArgs)-len(wantChatTail)):], wantChatTail, chatArgs)
	}

	embedArgs := llamaServerArgs("/models/nomic.gguf", 11435, "--n-gpu-layers", "0", "")
	wantEmbedTail := []string{"--n-gpu-layers", "0"}
	if len(embedArgs) < len(wantEmbedTail) || !slices.Equal(embedArgs[len(embedArgs)-len(wantEmbedTail):], wantEmbedTail) {
		t.Fatalf("llamaServerArgs tail = %v, want %v", embedArgs[max(0, len(embedArgs)-len(wantEmbedTail)):], wantEmbedTail)
	}

	whisperArgs := whisperServerArgs("/models/ggml-base.en.bin", 11437, "--threads", "4", " ")
	wantWhisperTail := []string{"--threads", "4"}
	if len(whisperArgs) < len(wantWhisperTail) || !slices.Equal(whisperArgs[len(whisperArgs)-len(wantWhisperTail):], wantWhisperTail) {
		t.Fatalf("whisperServerArgs tail = %v, want %v", whisperArgs[max(0, len(whisperArgs)-len(wantWhisperTail)):], wantWhisperTail)
	}
}
