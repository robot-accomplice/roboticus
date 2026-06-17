package llm

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/core"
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

// BundledChatGGUF is the SHA-pinned chat model the host serves. It is the
// OPERATOR SEAM: it is intentionally a zero-value GGUFSpec because choosing which
// chat model to bundle (which architecture, size, license, and quantization) is
// an operator/release decision, not something this code should guess. The host
// stays DISABLED until this is populated with a real pinned spec (Repo +
// Revision + File + SHA256 + Size) AND ChatHostConfig.Enable is set — see
// EffectiveChatHost. Populate this var (or supply a spec via config wiring) to
// activate the host; ProvisionGGUF then fetches and SHA-verifies it exactly like
// BundledNomicGGUF.
//
// Deferred deliberately (Rule 16): the GGUF identity is a licensing/sizing
// decision the operator owns and the release workflow packages, so encoding a
// guessed model here would ship an unreviewed trust boundary (a download URL +
// hash) and bloat default installs. The mechanism is complete; only the model
// identity is left for the operator to supply.
var BundledChatGGUF = GGUFSpec{}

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
