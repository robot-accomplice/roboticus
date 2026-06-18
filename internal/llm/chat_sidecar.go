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

// BundledChatGGUF is the SHA-pinned chat model the host serves out of the box:
// Phi-3.5-mini-instruct in Q4_K_M (~2.4GB). It is chosen as the default suggestion
// for a self-contained local chat route because it is small enough to download and
// run on a typical machine, MIT-licensed (the cleanest license for a default
// download, no commercial restrictions), and strong for its size. The values are
// the real pinned HuggingFace metadata — the immutable commit revision plus the
// Git-LFS content SHA256 — resolved from the HF API and validated against the same
// method that produces the working BundledNomicGGUF embedder pin. ProvisionGGUF
// fetches and SHA-verifies it exactly like the embedder, so it is reproducible and
// tamper-evident.
//
// Populating this default does NOT enable the host on its own: EffectiveChatHost
// still requires ChatHostConfig.Enable, which defaults false, so existing installs
// are unaffected (degrade-not-regress). `roboticus setup` SUGGESTS this model and,
// when the operator accepts, writes Enable=true — install offers a working local
// chat model rather than leaving it gated. An operator can pin a different chat
// model via cfg.Models.LocalChatHost.GGUF, which takes precedence over this default.
var BundledChatGGUF = GGUFSpec{
	Repo:     "bartowski/Phi-3.5-mini-instruct-GGUF",
	Revision: "6d70da17e749a471ccb62ade694486011a75cda3",
	File:     "Phi-3.5-mini-instruct-Q4_K_M.gguf",
	SHA256:   "e4165e3a71af97f1b4820da61079826d8752a2088e313af0c7d346796c38eff5",
	Size:     2393232672,
}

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
