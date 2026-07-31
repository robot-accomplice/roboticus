package llm

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/rs/zerolog/log"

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

	// SidecarChatProviderName is the stable provider name the router routes to: the bundled
	// llama.cpp runtime, presented exactly like any other provider (BundledRuntimeName).
	SidecarChatProviderName = BundledRuntimeName

	sidecarChatCompletionsPath = "/v1/chat/completions"
)

// SidecarChatSlots is the bundled chat host's slot count: SERIAL (1). The host runs one
// inference at a time; concurrent turns queue client-side onto the single slot rather than
// contending for compute. Earlier builds scaled this by RAM, but RAM is not the bottleneck
// for parallel LOCAL inference — compute is, so N "parallel" slots just split one CPU N ways
// and one turn times out under burst (the v1.3.4 local-chat-host soak proved this). Serial is
// the reliable default; the only real case for parallel slots — intra-turn parallel cognition
// — is not built, and concurrent USER turns are rare for a personal agent. Single source of
// truth for llama-server's --parallel and the chat provider's client-side MaxConcurrency.
const SidecarChatSlots = 1

// The bundled chat model and the hardware-aware suggestion catalog live in
// chat_catalog.go. BundledChatGGUF (defined there) is the safe floor model that
// EffectiveChatHost falls back to when the host is enabled without a config GGUF.

// IsConfigured reports whether a GGUFSpec has been populated with the minimum
// fields needed to provision it. A zero/partial spec means "no chat model
// configured" and is the disabled signal, never an error.
//
// Provisioning needs Repo + File + SHA256 always, plus a way to locate the bytes:
// either a HuggingFace Revision (the resolve URL is built from repo/revision/file)
// OR an explicit URL (an alternative source such as Hugging Bay whose hosted file
// is self-addressed). Requiring one of the two keeps HF-pinned specs unchanged
// while admitting URL-sourced specs that legitimately have no HF commit SHA.
func (s GGUFSpec) IsConfigured() bool {
	locatable := strings.TrimSpace(s.Revision) != "" || strings.TrimSpace(s.URL) != ""
	return strings.TrimSpace(s.Repo) != "" &&
		strings.TrimSpace(s.File) != "" &&
		strings.TrimSpace(s.SHA256) != "" &&
		locatable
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
		URL:      strings.TrimSpace(host.GGUF.URL),
	}
	if cfgSpec.IsConfigured() {
		return reconcileChatSpecWithCatalog(cfgSpec)
	}
	return BundledChatGGUF
}

// reconcileChatSpecWithCatalog is the "framework owns what it supplies" rule for the chat GGUF: when
// the operator pins a model the framework SHIPS in its catalog (matched by repo+file), the immutable
// byte-facts of that file (Size, SHA256, Revision) are the framework's to supply, not the operator's
// to keep in sync. A stale or omitted size/hash in config must never break a model we ship (the RCA
// case: a 14B pinned with a 7B's leftover `size` false-failed the download's size check), so the
// catalog's authoritative values win over drift-prone config copies. The operator's real override is
// the model CHOICE (repo/file) and the runtime knobs, not the file's bytes. A repo/file the framework
// does not ship is returned unchanged (a genuinely custom pin is fully operator-owned); a URL-addressed
// spec is left alone (its bytes come from the URL, governed by the config SHA).
func reconcileChatSpecWithCatalog(spec GGUFSpec) GGUFSpec {
	if spec.URL != "" {
		return spec
	}
	cat, ok := CatalogGGUFByRepoFile(spec.Repo, spec.File)
	if !ok {
		return spec
	}
	if (spec.Size != 0 && spec.Size != cat.Size) ||
		(spec.SHA256 != "" && !strings.EqualFold(spec.SHA256, cat.SHA256)) ||
		(spec.Revision != "" && !strings.EqualFold(spec.Revision, cat.Revision)) {
		log.Warn().Str("repo", spec.Repo).Str("file", spec.File).
			Int64("config_size", spec.Size).Int64("catalog_size", cat.Size).
			Msg("chat host: pinned model is a shipped catalog entry but its config byte-facts drift from the catalog; using the catalog's authoritative size/sha/revision (the framework owns provisioning facts for a model it ships)")
	}
	spec.Size, spec.SHA256, spec.Revision = cat.Size, cat.SHA256, cat.Revision
	return spec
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
		MaxConcurrency: SidecarChatSlots,
	}
}

// SidecarChatRoutingSpec is the "provider/model" token the daemon appends to the
// fallback chain so the router treats the chat host as a genuine local route.
//
// It names the packaged-floor GGUF (the model the host serves when nothing else is
// pinned), never an opaque placeholder — callers with a resolved config spec should
// prefer SidecarChatRoutingSpecForSpec so the route displays the ACTUAL pinned model.
// IsBundledChatRoute keys on the provider prefix, so either token routes identically.
func SidecarChatRoutingSpec() string {
	return SidecarChatRoutingSpecForSpec(BundledChatGGUF)
}

// SidecarChatModelToken returns the routing/display model token for the bundled chat host: the
// real resolved GGUF filename when one is configured, falling back to the packaged-floor GGUF's
// real filename when the passed spec is empty. It NEVER returns an opaque placeholder — the host
// always reports a real model name. Kept consistent with syncBundledChatPrimary (which writes
// gguf.File into models.primary when a model is pinned) so a pinned primary and the last-resort
// floor route display the SAME real model name.
func SidecarChatModelToken(spec GGUFSpec) string {
	if f := strings.TrimSpace(spec.File); f != "" {
		return f
	}
	return BundledChatGGUF.File
}

// SidecarChatRoutingSpecForSpec builds the "provider/model" routing token using the effective
// GGUF's real filename (see SidecarChatModelToken). IsBundledChatRoute keys on the provider
// prefix, so a real-filename token routes identically to the placeholder while displaying honestly.
func SidecarChatRoutingSpecForSpec(spec GGUFSpec) string {
	return SidecarChatProviderName + "/" + SidecarChatModelToken(spec)
}

// BundledChatFloorSpec resolves the GGUF the bundled chat host WOULD serve if activated: the
// operator-configured spec when present, else the packaged floor (BundledChatGGUF). Unlike
// EffectiveChatHost it ignores the Enable flag, so the last-resort routing candidate can name
// the real model even before the host is turned on.
func BundledChatFloorSpec(cfg *core.Config) GGUFSpec {
	if cfg == nil {
		return BundledChatGGUF
	}
	return chatGGUFSpec(cfg.Models.LocalChatHost)
}

// IsBundledChatRoute reports whether a "provider/model" route spec targets the
// bundled llama.cpp chat host, identified by its PROVIDER prefix rather than the
// model token. The bundled host's model token VARIES — it is always the real resolved
// GGUF filename (the configured pin, else the packaged floor). So any identity check
// that keys on a specific model token silently returns false for a correctly-configured
// host, which is how the context-window clamp once came to be disabled for the real
// bundled route. Keying on the provider is the single robust predicate for "is this the
// bundled host."
func IsBundledChatRoute(routeSpec string) bool {
	return strings.HasPrefix(routeSpec, SidecarChatProviderName+"/")
}

// sidecarGenerationProbe is the one-shot prompt the generation validator sends.
// It is deterministic and trivially answerable, so a model actually serving
// completions must echo the requested token; a process that is up but not truly
// generating (wrong endpoint, embedding-only build, broken load) fails the gate.
const sidecarGenerationProbe = "Reply with exactly the single word: roboticus"

// sidecarGenerationProbeToken is the token a correctly-serving model must emit.
const sidecarGenerationProbeToken = "roboticus"

// sidecarGenerationProbeMaxTokens bounds the probe completion. Large enough to
// hold the trivial answer AND to let a hybrid "thinking" model emit some
// reasoning (so reasoning_content is populated as proof-of-life), small enough
// that the probe stays cheap. A non-thinking model stops after the single word.
const sidecarGenerationProbeMaxTokens = 64

// ValidateSidecarGeneration is the fail-closed gate run before the chat host is
// treated as a live route. Analogous to ValidateSidecarEmbeddings: /health only
// proves the process is up; this proves it actually SERVES generation by running
// a tiny one-shot completion. It gates on LIVENESS (is the host generating?), not
// final-answer correctness — see the thinking-model handling below.
func ValidateSidecarGeneration(ctx context.Context, c *Client) error {
	zero := DeterministicTemperature
	resp, err := c.Complete(ctx, &Request{
		Model:       BundledChatGGUF.File,
		Messages:    []Message{{Role: "user", Content: sidecarGenerationProbe}},
		Temperature: &zero,
		MaxTokens:   sidecarGenerationProbeMaxTokens,
		NoEscalate:  true,
	})
	if err != nil {
		return fmt.Errorf("sidecar generation probe failed: %w", err)
	}
	if resp == nil {
		return fmt.Errorf("sidecar generation probe returned no response (process up but not generating)")
	}
	return evaluateSidecarGenerationProbe(resp.Content, resp.ReasoningContent)
}

// evaluateSidecarGenerationProbe decides liveness from a probe response's content and
// reasoning_content. It gates on LIVENESS, not final-answer correctness. A hybrid
// "thinking" model (Qwen3, GLM-4.5-Air) routes its output through reasoning_content and
// can return EMPTY content within a small probe budget -- that is a LIVE, generating
// host, not a dead one. The old gate required non-empty on-prompt content, so installing
// any thinking GGUF from the Catalog marked the local route down and killed every local
// inference (recorded prod: Qwen3-8B). Proof-of-life is therefore content OR
// reasoning_content; a dead / embedding-only / wrong-endpoint host yields neither. When
// a non-thinking model returns a final answer with NO reasoning, the probe token is still
// required so a wrong-model / garbage host is caught (reliable there; the pre-existing
// guard). A thinking model is accepted as live even if the token stayed in the reasoning.
func evaluateSidecarGenerationProbe(rawContent, rawReasoning string) error {
	content := strings.TrimSpace(rawContent)
	reasoning := strings.TrimSpace(rawReasoning)
	if content == "" && reasoning == "" {
		return fmt.Errorf("sidecar generation probe returned empty content and no reasoning (process up but not generating)")
	}
	if reasoning == "" && !contentEchoesProbeToken(content) {
		return fmt.Errorf("sidecar generation probe output does not resemble the requested token %q and produced no reasoning: got %q", sidecarGenerationProbeToken, content)
	}
	return nil
}

// probeTokenMaxEdits is how far a word may be from the probe token and still count as an attempt at
// it. Two edits on a nine-character neologism is unambiguous: random or off-prompt output does not
// land there, while a model that read the prompt and mis-spelled a made-up word does.
const probeTokenMaxEdits = 2

// contentEchoesProbeToken reports whether the probe response contains a word that is the probe
// token or a near-miss of it.
//
// THE DEFECT THIS CLOSES: the check was an exact substring match, and "roboticus" is a neologism no
// tokenizer holds as one token. A 1.5B model answered "roboricus", one substituted character, and
// the gate concluded the host had "never passed generation validation" and fell back, taking a
// working model offline. Exact matching tests whether a model can SPELL an invented proper noun;
// the property the gate exists for is whether the output DERIVED FROM THE PROMPT at all, which
// distinguishes a live host from a dead one, an embedding-only build, or the wrong endpoint.
// "roboricus" answers that beyond doubt.
//
// This matters beyond one model. The smaller the model the likelier the typo, so an exact match
// silently raises the floor on what can serve locally, which is the opposite of the direction the
// product is trying to go.
func contentEchoesProbeToken(content string) bool {
	for _, word := range strings.FieldsFunc(strings.ToLower(content), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if editDistanceWithin(word, sidecarGenerationProbeToken, probeTokenMaxEdits) {
			return true
		}
	}
	return false
}

// editDistanceWithin reports whether a and b are within max single-character edits of each other.
// It bails out early rather than computing the full distance, since the only question asked is
// whether the answer is small.
func editDistanceWithin(a, b string, max int) bool {
	if a == b {
		return true
	}
	if len(a)-len(b) > max || len(b)-len(a) > max {
		return false
	}
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		curr[0] = i
		best := curr[0]
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			curr[j] = minInt(prev[j]+1, minInt(curr[j-1]+1, prev[j-1]+cost))
			if curr[j] < best {
				best = curr[j]
			}
		}
		if best > max {
			return false // every alignment on this row already exceeds the budget
		}
		prev, curr = curr, prev
	}
	return prev[len(b)] <= max
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
