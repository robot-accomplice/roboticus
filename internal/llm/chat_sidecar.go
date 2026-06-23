package llm

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/hostresources"
)

// The bundled CHAT sidecar extends the embedder sidecar from embeddings-only to
// also serving generation: a roboticus-managed llama-server process serving the
// pinned chat GGUF over a loopback OpenAI-compatible /v1/chat/completions API. It
// is a local Provider like Ollama — the existing FormatOpenAI chat path already
// speaks to it, so registering it needs only the provider description and the
// supervised process, no new request code.
//
// It reuses the embedder sidecar substrate wholesale: GGUFSpec + ProvisionGGUF
// (SHA-pin/tamper-evidence), proc.Supervisor (health/restart), sidecarLibraryEnv
// (DYLD/LD_LIBRARY_PATH), and the same provisioned llama-server binary. The only
// genuinely new pieces are a generation-appropriate llama-server arg set, a
// generation validation probe, and registration as a routing candidate.
const (
	// DefaultChatSidecarPort is the loopback port for the chat sidecar. It is
	// distinct from the embedder's DefaultSidecarPort (11435) so both sidecars can
	// run concurrently against the same binary; loopback only, never exposed.
	DefaultChatSidecarPort = 11436

	// SidecarChatProviderName is the stable provider name the router routes to.
	SidecarChatProviderName = "bundled-chat"

	// SidecarChatModelName is the model field sent in chat requests. llama-server
	// serves a single loaded model, so the value is advisory for the wire format;
	// it is also the model token used in the "provider/model" routing spec.
	SidecarChatModelName = "bundled-local"

	sidecarChatCompletionsPath = "/v1/chat/completions"
)

// SidecarChatParallelSlots is the bundled chat host's parallel slot count, scaled to
// the host's total RAM. It is the single source of truth for both llama-server's
// --parallel slots (the daemon scales --ctx-size by it so each slot keeps the full
// per-turn context) AND the chat provider's client-side MaxConcurrency cap, so the
// two cannot drift. More slots give more concurrent local turns (sub-agent fan-out)
// but each slot multiplies KV-cache memory, so the count scales with RAM and is
// capped; concurrency beyond the slots queues client-side rather than failing.
func SidecarChatParallelSlots() int {
	return chatParallelSlotsForRAM(hostresources.Sample(context.Background()).MemoryTotalBytes)
}

// chatParallelSlotsForRAM maps total system RAM to the slot count. The floor is
// always 1 (the memory-bounded single-user default), so a constrained machine — or
// one where detection failed (0 bytes) — keeps a single slot and never pays the
// multi-slot KV-cache cost. Tiers are deliberately conservative because each slot
// multiplies KV memory and larger hosts may also run larger models.
func chatParallelSlotsForRAM(totalRAMBytes uint64) int {
	switch {
	case totalRAMBytes >= 32*GiB:
		return 3
	case totalRAMBytes >= 8*GiB:
		return 2
	default:
		return 1
	}
}

// The bundled chat model and the hardware-aware suggestion catalog live in
// chat_catalog.go. BundledChatGGUF (defined there) is the safe floor model that
// EffectiveChatHost falls back to when the host is enabled without a config GGUF.

// IsConfigured reports whether a GGUFSpec has been populated with the minimum
// fields needed to provision it. A zero/partial spec means "no chat model
// configured" and is the disabled signal, never an error.
func (s GGUFSpec) IsConfigured() bool {
	return strings.TrimSpace(s.Repo) != "" &&
		strings.TrimSpace(s.Revision) != "" &&
		strings.TrimSpace(s.File) != "" &&
		strings.TrimSpace(s.SHA256) != ""
}

// EffectiveChatHost resolves the chat host's enablement and the GGUF it should
// serve. It is DISABLED-BY-DEFAULT and fail-quiet: the host activates only when
// BOTH the enable flag is on AND a chat GGUF is configured. Anything else
// (flag off, or flag on but no model supplied) resolves to disabled — existing
// installs see no behavior change because both conditions default to off/empty.
//
// Resolution precedence for the GGUF:
//   - an operator-supplied spec in cfg.Models.LocalChatHost.GGUF wins (the
//     primary config seam: an operator pins their own chat model in config);
//   - else the BundledChatGGUF package default (populated by the operator/release
//     at build time).
func EffectiveChatHost(cfg *core.Config) (spec GGUFSpec, enabled bool) {
	if cfg == nil {
		return GGUFSpec{}, false
	}
	host := cfg.Models.LocalChatHost
	if !host.Enable {
		return GGUFSpec{}, false
	}
	spec = chatGGUFSpec(host)
	if !spec.IsConfigured() {
		// Flag on but no model supplied: documented "no chat model configured ->
		// host disabled" path. Honest degrade, not a fabricated route.
		return GGUFSpec{}, false
	}
	return spec, true
}

// chatGGUFSpec selects the configured-or-bundled chat GGUF spec. A
// config-supplied spec (any field set) takes precedence so an operator can pin
// their own model without rebuilding; otherwise the package default applies.
func chatGGUFSpec(host core.LocalChatHostConfig) GGUFSpec {
	cfgSpec := GGUFSpec{
		Repo:     strings.TrimSpace(host.GGUF.Repo),
		Revision: strings.TrimSpace(host.GGUF.Revision),
		File:     strings.TrimSpace(host.GGUF.File),
		SHA256:   strings.TrimSpace(host.GGUF.SHA256),
		Size:     host.GGUF.Size,
	}
	if cfgSpec.IsConfigured() {
		return cfgSpec
	}
	return BundledChatGGUF
}

// SidecarChatProvider builds the Provider that registers the chat sidecar as a
// first-class LOCAL routing candidate. It is local, key-free, and speaks the
// OpenAI chat-completions wire format — identical request code to any other
// FormatOpenAI provider; only the URL/path and IsLocal differ.
func SidecarChatProvider(port int) *Provider {
	return &Provider{
		Name:     SidecarChatProviderName,
		URL:      SidecarBaseURL(port),
		Format:   FormatOpenAI,
		ChatPath: sidecarChatCompletionsPath,
		IsLocal:  true,
		// The bundled floor model is small (e.g. Qwen2.5-1.5B) and cannot reliably
		// honor tool_choice=required: it returns prose instead of a forced tool call,
		// which the framework otherwise treats as a provider failure (500, dropped
		// turn). Like Ollama-format local models, it rejects required tool choice so
		// the framework degrades to auto rather than failing the turn.
		Behavior:       ProviderBehavior{RejectRequiredToolChoice: true},
		MaxConcurrency: SidecarChatParallelSlots(),
	}
}

// SidecarChatRoutingSpec is the "provider/model" token the daemon appends to the
// fallback chain so the router treats the chat host as a genuine local route.
func SidecarChatRoutingSpec() string {
	return SidecarChatProviderName + "/" + SidecarChatModelName
}

// sidecarGenerationProbe is the one-shot prompt the generation validator sends.
// It is deterministic and trivially answerable, so a model actually serving
// completions must echo the requested token; a process that is up but not truly
// generating (wrong endpoint, embedding-only build, broken load) fails the gate.
const sidecarGenerationProbe = "Reply with exactly the single word: roboticus"

// sidecarGenerationProbeToken is the token a correctly-serving model must emit.
const sidecarGenerationProbeToken = "roboticus"

// ValidateSidecarGeneration is the fail-closed gate run before the chat host is
// treated as a live route. Analogous to ValidateSidecarEmbeddings: /health only
// proves the process is up; this proves it actually SERVES generation by running
// a tiny one-shot completion and confirming non-empty, on-prompt output. A
// process that is healthy but not generating must not be advertised as a route —
// honest degrade over a fabricated local capability.
func ValidateSidecarGeneration(ctx context.Context, c *Client) error {
	zero := 0.0
	resp, err := c.Complete(ctx, &Request{
		Model:       SidecarChatModelName,
		Messages:    []Message{{Role: "user", Content: sidecarGenerationProbe}},
		Temperature: &zero,
		MaxTokens:   16,
		NoEscalate:  true,
	})
	if err != nil {
		return fmt.Errorf("sidecar generation probe failed: %w", err)
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		return fmt.Errorf("sidecar generation probe returned empty content (process up but not generating)")
	}
	if !strings.Contains(strings.ToLower(resp.Content), sidecarGenerationProbeToken) {
		return fmt.Errorf("sidecar generation probe output did not contain the requested token %q: got %q", sidecarGenerationProbeToken, resp.Content)
	}
	return nil
}
