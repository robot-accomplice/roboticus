package llm

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"roboticus/internal/core"
)

// The bundled embedder sidecar is a roboticus-managed llama-server process
// serving the pinned nomic GGUF over a loopback OpenAI-compatible API. It is a
// local Provider like Ollama — the Embed FormatOpenAI path (with the nomic task
// prefix) already speaks to it, so binding the sidecar needs no new request
// code, only the provider description and an explicit swap.
const (
	// SidecarHost/DefaultSidecarPort: loopback only — the sidecar is a local
	// inference process, never network-exposed.
	SidecarHost        = "127.0.0.1"
	DefaultSidecarPort = 11435 // adjacent to Ollama's 11434; overridable by the daemon

	// sidecarModelName is the request model field. llama-server serves a single
	// loaded model, so the value is advisory; it must contain "nomic-embed" so
	// Dimensions() resolves the 768-d nomic space.
	sidecarModelName = "nomic-embed-text-v1.5"

	sidecarEmbeddingsPath = "/v1/embeddings"
	sidecarHealthPath     = "/health"
)

// EngineKind is the resolved embedder backend a config selects.
type EngineKind string

const (
	// EngineBundled: the roboticus-managed llama-server sidecar over the pinned
	// nomic GGUF.
	EngineBundled EngineKind = "bundled"
	// EngineProvider: a config-resolved provider (local Ollama or a cloud
	// embedder) via the legacy local-first selection.
	EngineProvider EngineKind = "provider"
)

// EffectiveEmbeddingEngine resolves which embedder backend cfg selects, applying
// the v1.2.0 standing-default + explicit-override migration:
//   - an explicit memory.embedding_engine wins (so "ollama"/a provider/"custom"
//     all resolve to the provider path; only "bundled" selects the sidecar);
//   - else an explicit memory.embedding_provider is a preserved legacy choice;
//   - else bundled is the STANDING DEFAULT — implicit installs adopt it.
//
// Unset stays unset in config; the default is resolved here, never written back,
// so "explicitly chose a provider" and "never chose" remain distinguishable.
func EffectiveEmbeddingEngine(cfg *core.Config) EngineKind {
	if cfg == nil {
		return EngineBundled
	}
	if e := EngineKind(strings.TrimSpace(cfg.Memory.EmbeddingEngine)); e != "" {
		if e == EngineBundled {
			return EngineBundled
		}
		return EngineProvider
	}
	if strings.TrimSpace(cfg.Memory.EmbeddingProvider) != "" {
		return EngineProvider
	}
	return EngineBundled
}

// SidecarBaseURL is the loopback base URL for a sidecar on the given port.
func SidecarBaseURL(port int) string {
	return fmt.Sprintf("http://%s:%d", SidecarHost, port)
}

// SidecarHealthURL is the llama-server readiness endpoint used as the
// supervisor health probe.
func SidecarHealthURL(port int) string {
	return SidecarBaseURL(port) + sidecarHealthPath
}

// SidecarProvider builds the Provider that binds the EmbeddingClient to the
// loopback sidecar. It is a local, key-free, OpenAI-compatible embedder.
func SidecarProvider(port int) *Provider {
	return &Provider{
		Name:           "bundled-embedder",
		URL:            SidecarBaseURL(port),
		Format:         FormatOpenAI,
		EmbeddingPath:  sidecarEmbeddingsPath,
		EmbeddingModel: sidecarModelName,
		IsLocal:        true,
	}
}

// SidecarRuntimeToken is the embedder runtime identifier folded into the
// embedding_version fingerprint when the sidecar is bound. Pinning it to the
// GGUF content hash (not an Ollama runtime version) makes the bundled embedder's
// vector space self-describing and frozen: the fingerprint changes only when the
// pinned model changes, so an engine switch to/from the sidecar is correctly
// detected as a re-embed trigger. (Workstream 4 extends this with the llama
// build once the sidecar binary is provisioned.)
func SidecarRuntimeToken(spec GGUFSpec) string {
	hash := spec.SHA256
	if len(hash) > 12 {
		hash = hash[:12]
	}
	return "sidecar-gguf-" + hash
}

// BindProvider swaps in an explicitly-constructed provider with a caller-supplied
// embedding-runtime token, bypassing config re-resolution. It is the binding seam
// for a runtime-managed endpoint (the sidecar) that is not expressed in
// cfg.Providers. It shares setProvider with Rebind, so Embed dispatches through
// the identical path — there is no second request code path to diverge.
func (ec *EmbeddingClient) BindProvider(p *Provider, runtimeVersion string) {
	if ec == nil {
		return
	}
	ec.setProvider(p)
	ec.setRuntimeVersion(runtimeVersion)
}

// SidecarBinaryPath is where the provisioned llama-server binary lives for a
// given config — instance-local (via InstanceDir) alongside the GGUF, so a
// --config test instance never uses the operator's production sidecar.
func SidecarBinaryPath(cfg *core.Config) string {
	name := "llama-server"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(core.InstanceDir(cfg), "embedder", "bin", name)
}
