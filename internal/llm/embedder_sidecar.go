package llm

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/textutil"
)

// EnvEmbedderPort / EnvChatSidecarPort override the bundled sidecar loopback ports
// (defaults 11435 / 11436). A co-located test/soak instance sets these so its bundled
// sidecars do not collide with a production instance's (which keep the defaults).
// Production never sets them. See SidecarPortFromEnv.
const (
	EnvEmbedderPort    = "ROBOTICUS_EMBEDDER_PORT"
	EnvChatSidecarPort = "ROBOTICUS_CHAT_SIDECAR_PORT"
)

// SidecarPortFromEnv returns the port named by env, or defaultPort when it is unset,
// empty, or not a valid TCP port. Lets a co-located soak/test daemon run its bundled
// sidecars off the default ports so they cannot collide with a production daemon's
// sidecars (the recurring "prod embedder fell back to ollama/n-gram while a soak held
// :11435" failure).
func SidecarPortFromEnv(env string, defaultPort int) int {
	if v := strings.TrimSpace(os.Getenv(env)); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 && p < 65536 {
			return p
		}
	}
	return defaultPort
}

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
	// nomic GGUF. Its value IS the canonical runtime name, bundled-llama.cpp
	// (core.BundledRuntimeName) -- there is exactly one bundled sidecar provider and
	// the bare token "bundled" is retired terminology (see legacyEngineBundledValue).
	EngineBundled EngineKind = EngineKind(core.BundledRuntimeName)
	// EngineProvider: a config-resolved provider (a turnkey local option like Ollama
	// or a cloud embedder) via the legacy local-first selection.
	EngineProvider EngineKind = "provider"
	// legacyEngineBundledValue is the retired bare token some installs still carry in
	// memory.embedding_engine. It is accepted on read; the prompt-first mechanic config
	// repair (core.proposedConfigRepairsFor) offers to rewrite a config still carrying it
	// to the canonical name. New writes use the canonical name only.
	legacyEngineBundledValue EngineKind = "bundled"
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
		if e == EngineBundled || e == legacyEngineBundledValue {
			return EngineBundled
		}
		return EngineProvider
	}
	// embedding_engine unset: infer from the provider. EngineProvider only when the
	// configured embedding_provider resolves to a REAL provider embedder; a set-but-
	// unresolved name (e.g. legacy 'llama-cpp', the prod 2026-06-26 case) maps to the
	// bundled engine — consistent with SelectEmbeddingProvider — so the bundled sidecar
	// starts instead of leaving the system stranded on the n-gram floor.
	if embeddingProviderIsConfigured(cfg, strings.TrimSpace(cfg.Memory.EmbeddingProvider)) {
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

// BundledEmbedderProviderName is the reserved provider name for the daemon-managed bundled
// embedder: the SAME bundled llama.cpp runtime that serves the chat model (BundledRuntimeName), so
// the embed model is presented as "bundled-llama.cpp / <model>" like any other provider. Selecting
// it (memory.embedding_provider) resolves to the bundled embedder (probed + validated), not a
// cfg.Providers entry. Legacy names ("bundled-embedder", "llama-cpp") still resolve here because
// SelectEmbeddingProvider routes any non-configured embedder name to the bundled sidecar.
const BundledEmbedderProviderName = BundledRuntimeName

// SidecarProvider builds the Provider that binds the EmbeddingClient to the
// loopback sidecar. It is a local, key-free, OpenAI-compatible embedder.
func SidecarProvider(port int) *Provider {
	return &Provider{
		Name:           BundledEmbedderProviderName,
		URL:            SidecarBaseURL(port),
		Format:         FormatOpenAI,
		EmbeddingPath:  sidecarEmbeddingsPath,
		EmbeddingModel: sidecarModelName,
		IsLocal:        true,
	}
}

// nomicEmbedDim is nomic-embed-text-v1.5's output dimensionality. A validated
// sidecar must return vectors of exactly this size — anything else (notably the
// 128-dim n-gram floor) means the sidecar didn't actually serve the embedding.
const nomicEmbedDim = 768

// validation probe texts. The near pair is clearly more related to the anchor
// than the far one, so a model producing MEANINGFUL embeddings must rank
// cos(anchor,near) above cos(anchor,far). Generic enough to be model-robust.
var (
	sidecarProbeAnchor = "a dog ran across the green park"
	sidecarProbeNear   = "the puppy sprinted through the open field"
	sidecarProbeFar    = "quarterly corporate tax accounting spreadsheet"
)

// ValidateSidecarEmbeddings is the fail-closed gate run before binding the
// embedder to a freshly-healthy sidecar. /health only says the process is up;
// this confirms it actually produces well-formed, meaningful nomic vectors —
// because Embed silently falls back to the n-gram floor on error, an unchecked
// broken sidecar would quietly poison the persisted vector space. It checks:
// correct dimensionality (not the 128-d floor / a wrong model), non-degenerate
// vectors, and that semantic ordering holds (near pair more similar than far).
func ValidateSidecarEmbeddings(ctx context.Context, ec *EmbeddingClient) error {
	vecs, err := ec.Embed(ctx, []string{sidecarProbeAnchor, sidecarProbeNear, sidecarProbeFar}, TaskSearchDocument)
	if err != nil {
		return fmt.Errorf("sidecar embed probe failed: %w", err)
	}
	if len(vecs) != 3 {
		return fmt.Errorf("sidecar returned %d vectors, want 3", len(vecs))
	}
	for i, v := range vecs {
		if len(v) != nomicEmbedDim {
			return fmt.Errorf("sidecar vector %d has dimension %d, want %d (n-gram fallback or wrong model)", i, len(v), nomicEmbedDim)
		}
		var norm float64
		for _, f := range v {
			norm += float64(f) * float64(f)
		}
		if norm == 0 {
			return fmt.Errorf("sidecar vector %d is degenerate (zero norm)", i)
		}
	}
	near := CosineSimilarity(vecs[0], vecs[1])
	far := CosineSimilarity(vecs[0], vecs[2])
	if math.IsNaN(near) || math.IsNaN(far) || near <= far {
		return fmt.Errorf("sidecar embeddings are not semantically ordered: cos(anchor,near)=%.4f not > cos(anchor,far)=%.4f", near, far)
	}
	return nil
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
		hash = textutil.TruncateBytes(hash, 12)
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
	ec.providerChanged()
}

// SidecarBinaryPath is where the provisioned llama-server binary lives for a
// given config — instance-local (via InstanceDir) alongside the GGUF, so a
// --config test instance never uses the operator's production sidecar.
func SidecarBinaryPath(cfg *core.Config) string {
	name := "llama-server"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(core.InstanceDir(cfg), embedderDirName, "bin", name)
}

// ChatSidecarGPUBinaryPath is where the bundled cross-vendor Vulkan llama-server (the GPU
// chat-host binary) lives, instance-local alongside the CPU binary. It returns "" when the GPU
// binary was not bundled for this platform (macOS -- Metal is built into the CPU binary -- and any
// build without a Vulkan asset). The chat sidecar tries this binary first and falls back to the
// CPU binary on any start/serve failure (the functional probe lives in the supervisor): a present
// GPU device is necessary but NOT sufficient -- the libvulkan loader can be missing or broken
// independent of the device, which a file-exists check would miss and would crash-loop a headless
// box into something worse than the working CPU baseline.
func ChatSidecarGPUBinaryPath(cfg *core.Config) string {
	name := "llama-server"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	p := filepath.Join(ChatSidecarGPUBinaryDir(cfg), name)
	if _, err := os.Stat(p); err != nil {
		return ""
	}
	return p
}

// ChatSidecarGPUBinaryDir is the directory the GPU (Vulkan) chat-host binary is
// installed into, returned unconditionally (unlike ChatSidecarGPUBinaryPath, which
// stats). ProvisionGPUBinary needs the target dir even when the binary is absent.
func ChatSidecarGPUBinaryDir(cfg *core.Config) string {
	return filepath.Join(core.InstanceDir(cfg), embedderDirName, "bin-gpu")
}

// EnsureSidecarBinaryExecutable verifies the bundled sidecar binary exists and is
// executable, self-healing a missing exec bit (chmod 0755). A bundled llama-server
// shipped without the exec bit (an install/upgrade defect) makes the supervisor's
// spawn fail "permission denied" and silently degrades the local runtime to
// cloud/n-gram; the daemon re-asserts the bit on every launch as defense-in-depth.
// Returns healed=true when it had to restore the bit (caller should log it), or an
// error when the binary is absent or the chmod fails (a distinct, surfaceable
// "present but not executable" condition).
func EnsureSidecarBinaryExecutable(binPath string) (healed bool, err error) {
	fi, statErr := os.Stat(binPath)
	if statErr != nil {
		return false, statErr
	}
	if runtime.GOOS == "windows" {
		// Windows has no Unix exec bit: executability is determined by file
		// extension/ACL, not a mode bit, so os.Chmod can't set 0o111 and there is
		// no stripped bit to heal. Verify presence (above) and no-op.
		return false, nil
	}
	if fi.Mode()&0o111 != 0 {
		return false, nil
	}
	if chErr := os.Chmod(binPath, 0o755); chErr != nil {
		return false, fmt.Errorf("sidecar binary %s is present but not executable and chmod failed: %w", binPath, chErr)
	}
	return true, nil
}
