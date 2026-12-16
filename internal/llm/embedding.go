package llm

import (
	"context"
	"fmt"
	"kopos/internal/vecmath"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"
)

const (
	ngramDim     = 128
	embedTimeout = 30 * time.Second
)

// EmbeddingClient generates vector embeddings via a remote provider or local
// n-gram fallback.
//
// The provider is held in an atomic.Pointer so a live reprovision (Rebind) can
// swap the underlying embedder in place. Every consumer — memory, the pipeline
// guards, plugin/tool routes — captures the shared *EmbeddingClient once at boot
// and never re-points it; making the client itself the swap point means a single
// Rebind activates the semantic tier everywhere at once, with no per-holder
// plumbing to forget. Reads take a single snapshot via provider.Load() so one
// Embed call cannot mix two providers if a Rebind lands mid-call.
type EmbeddingClient struct {
	httpClient *http.Client
	provider   atomic.Pointer[Provider]
	// runtimeVer is the embedder runtime version (ollama) captured at build/rebind
	// time. It feeds the embedding_version fingerprint so stored vectors carry the
	// runtime they were produced under. Empty when unknown / non-ollama.
	runtimeVer atomic.Pointer[string]
	// runtimeFallback records that the MOST RECENT provider embed call actually
	// degraded to the n-gram floor at runtime (provider unreachable / errored /
	// returned an unusable envelope) even though a provider is configured. It is
	// the runtime counterpart to the static UsesFallback() config check: Mode()
	// reads it so status surfaces report the tier actually being served, not the
	// tier merely configured. Self-healing — a later successful provider embed
	// clears it. atomic so the shared client stays concurrency-safe.
	runtimeFallback atomic.Bool
	// runtimeFallbackAt is the unix-nano timestamp of the last runtime fallback,
	// kept for diagnosability (no-silent-failure): the degradation is recorded,
	// not just reflected in a bare bool.
	runtimeFallbackAt atomic.Int64
	// startGate is set only for a bundled-mode client built before its sidecar
	// binds (NewStartingEmbeddingClient); see embedder_start_gate.go.
	startGate
	changeHooks providerHooks
}

// NewEmbeddingClient creates an embedding client using the given provider.
// If provider is nil, the client falls back to local n-gram hashing.
func NewEmbeddingClient(provider *Provider) *EmbeddingClient {
	ec := &EmbeddingClient{httpClient: &http.Client{Timeout: embedTimeout}}
	ec.provider.Store(provider)
	return ec
}

// setProvider swaps the active embedding provider in place. A nil provider drops
// the client to the n-gram floor. Lock-free and safe to call concurrently with
// Embed; in-flight calls keep the snapshot they loaded.
func (ec *EmbeddingClient) setProvider(p *Provider) { ec.provider.Store(p) }

// setRuntimeVersion records the embedder runtime version (probed at build/rebind).
func (ec *EmbeddingClient) setRuntimeVersion(v string) { ec.runtimeVer.Store(&v) }

func (ec *EmbeddingClient) runtimeVersion() string {
	if p := ec.runtimeVer.Load(); p != nil {
		return *p
	}
	return ""
}

// Embedding tier identifiers reported by Mode(). The semantic correction layer
// runs at "semantic" strength only when a real provider is configured; the
// "ngram-fallback" floor is deterministic but misses paraphrases.
const (
	EmbedModeProvider = "semantic"
	EmbedModeFallback = "ngram-fallback"
)

// Mode reports the embedding tier actually being SERVED right now, not merely
// the one configured. It reports the n-gram floor when either (a) no provider is
// configured (the static UsesFallback case) or (b) a provider IS configured but
// the most recent embed call degraded to n-gram at runtime (provider down /
// unreachable / unusable response). Reporting only (a) would claim "semantic"
// while recall silently runs on the floor — the field-confirmed status-honesty
// bug. It lets status, UI, and benchmark surfaces make the active tier visible
// instead of silently degrading.
func (ec *EmbeddingClient) Mode() string {
	if ec.UsesFallback() || ec.RuntimeFallbackActive() {
		return EmbedModeFallback
	}
	return EmbedModeProvider
}

// UsesFallback reports true when the client has no configured embedding
// provider and is running on the deterministic n-gram floor. Note this is a
// CONFIG-level check: a configured provider that fails at runtime still falls
// back to n-gram silently (Embed returns the n-gram vector with a nil error),
// and that is NOT reflected here. Use IsFallbackEmbedding on a returned vector
// to detect a per-call runtime fallback.
func (ec *EmbeddingClient) UsesFallback() bool {
	if ec == nil {
		return true
	}
	p := ec.provider.Load()
	return p == nil || p.EmbeddingPath == ""
}

// IsFallbackEmbedding reports whether a returned vector came from the n-gram
// floor rather than a real semantic provider. The n-gram fallback is the only
// path that produces ngramDim-length vectors (configured providers return their
// own, larger dimensionality), so this detects a SILENT runtime fallback — a
// configured embedder that errored mid-session and degraded per-call — which
// UsesFallback cannot see. Consumers whose decision is only valid on real
// semantic vectors (e.g. topic-divergence judgments) use this to stay inert on
// the floor instead of acting on uninformative n-gram noise.
func (ec *EmbeddingClient) IsFallbackEmbedding(vec []float32) bool {
	return len(vec) == ngramDim
}

// ProviderModel returns the configured embedding model name, or "" on the
// n-gram fallback.
func (ec *EmbeddingClient) ProviderModel() string {
	if ec == nil {
		return ""
	}
	p := ec.provider.Load()
	if p == nil {
		return ""
	}
	return p.EmbeddingModel
}

// Embed generates embeddings for a batch of texts. It snapshots the provider
// once so a concurrent Rebind cannot make a single call mix two providers.
func (ec *EmbeddingClient) Embed(ctx context.Context, texts []string, task EmbedTask) ([][]float32, error) {
	ec.waitForStart(ctx)
	p := ec.provider.Load()
	if p == nil || p.EmbeddingPath == "" {
		// No provider configured: this is the static UsesFallback() floor, not a
		// runtime degradation of a configured provider, so the runtime signal is
		// left untouched (Mode already reports the floor via UsesFallback).
		return ec.fallbackNgram(texts), nil
	}

	var (
		vecs [][]float32
		err  error
	)
	switch p.Format {
	case FormatOpenAI, FormatOllama:
		vecs, err = ec.embedOpenAI(ctx, p, texts, task)
	case FormatAnthropic:
		// Anthropic doesn't have a public embedding endpoint; fall back.
		vecs, err = ec.fallbackNgram(texts), nil
	case FormatGoogle:
		vecs, err = ec.embedGoogle(ctx, p, texts)
	default:
		vecs, err = ec.embedOpenAI(ctx, p, texts, task)
	}
	// A provider was configured for this call: record whether it actually served
	// a semantic vector or silently degraded to the n-gram floor, so Mode()/status
	// reflect the runtime tier. An error (e.g. caller-context cancellation) returns
	// no usable vector and is not a provider-health verdict, so leave the signal as
	// it was rather than misattributing the abandoned call as a degrade.
	if err == nil {
		ec.recordRuntimeTier(vecs)
	}
	return vecs, err
}

// isNomicEmbedModel reports whether the embedding model is a nomic-embed-text
// model, which requires the task-instruction prefixes. The bundled sidecar and
// the Ollama "nomic-embed-text" model match; cloud embedders do not.
func isNomicEmbedModel(model string) bool {
	return strings.Contains(strings.ToLower(model), "nomic-embed")
}

// embeddingVersionFingerprint identifies the scheme that produced a vector:
// model + task-prefix scheme + ollama runtime version. Any change yields a new
// fingerprint so stored vectors are recognized as stale and re-embedded.
func embeddingVersionFingerprint(model, runtimeVersion string) string {
	return model + "|" + EmbeddingPrefixSchemeID + "|" + runtimeVersion
}

// CurrentEmbeddingVersion returns the fingerprint for the active provider using
// the runtime version captured at build/rebind. Stored vectors are tagged with
// this so a model/prefix/runtime change marks them stale for re-embedding.
func (ec *EmbeddingClient) CurrentEmbeddingVersion() string {
	model := "ngram"
	if p := ec.provider.Load(); p != nil && p.EmbeddingModel != "" {
		model = p.EmbeddingModel
	}
	return embeddingVersionFingerprint(model, ec.runtimeVersion())
}

// StorableVersion returns the embedding_version to store vec under. It returns false when a
// configured provider fell back to the n-gram floor for this call (KOP-456): that vector is not in
// the provider's space, and under the provider version no version filter can remove it. The
// caller skips the write, so the row stays unembedded and the backfill retries it.
func (ec *EmbeddingClient) StorableVersion(vec []float32) (string, bool) {
	if !ec.UsesFallback() && ec.IsFallbackEmbedding(vec) {
		return "", false
	}
	return ec.CurrentEmbeddingVersion(), true
}

// EmbedSingle generates an embedding for a single text under the given task.
// When ctx carries a turn-scoped cache (WithEmbedCache), identical (version, task, text)
// lookups within the same turn reuse the first computed vector.
func (ec *EmbeddingClient) EmbedSingle(ctx context.Context, text string, task EmbedTask) ([]float32, error) {
	cache := embedCacheFromContext(ctx)
	var key embedCacheKey
	if cache != nil {
		key = embedCacheKey{version: ec.CurrentEmbeddingVersion(), task: task, text: text}
		if cached, ok := cache.get(key); ok {
			return cached, nil
		}
	}
	results, err := ec.Embed(ctx, []string{text}, task)
	if err != nil {
		return nil, err
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("embedding returned no results")
	}
	if cache != nil {
		cache.set(key, results[0])
	}
	return results[0], nil
}

// Dimensions returns the expected embedding dimensions.
func (ec *EmbeddingClient) Dimensions() int {
	if p := ec.provider.Load(); p != nil && p.EmbeddingModel != "" {
		// Known models and their dimensions — check the EmbeddingPath for clues.
		switch {
		case strings.Contains(p.EmbeddingModel, "text-embedding-3-small"):
			return 1536
		case strings.Contains(p.EmbeddingModel, "text-embedding-004"):
			return 768
		case strings.Contains(p.EmbeddingModel, "nomic-embed"):
			return 768
		}
	}
	return ngramDim
}

// localEmbedMaxInputChars bounds a single input to the bundled local embedder's
// context window (sidecar ctx ≈ 2048 tokens) at a conservative ~3.4 chars/token
// with margin for the task prefix. An input beyond it would exceed the physical
// batch (HTTP 500) and degrade that content to the n-gram floor; truncating here
// keeps a real semantic embedding of the head instead. A chunk + mean-pool path
// that preserves the FULL content of very long inputs is the lossless follow-on
// (scoped as the F4 quality enhancement).
const localEmbedMaxInputChars = 7000

// capLocalEmbedInputs truncates oversize inputs (rune-safe) to the local
// embedder's context budget so they embed instead of 500'ing into a silent
// n-gram degrade. Truncation is logged (never silent). Short inputs are untouched.
func capLocalEmbedInputs(inputs []string) []string {
	out := make([]string, len(inputs))
	truncated := 0
	for i, s := range inputs {
		if len([]rune(s)) > localEmbedMaxInputChars {
			out[i] = string([]rune(s)[:localEmbedMaxInputChars])
			truncated++
			continue
		}
		out[i] = s
	}
	if truncated > 0 {
		log.Warn().Int("truncated_inputs", truncated).Int("cap_chars", localEmbedMaxInputChars).
			Msg("local embedder: truncated oversize input(s) to the context budget (would otherwise exceed the physical batch and degrade to n-gram); chunk+mean-pool is the lossless follow-on")
	}
	return out
}

// fallbackNgram produces a deterministic character n-gram embedding when no provider is available.
func (ec *EmbeddingClient) fallbackNgram(texts []string) [][]float32 {
	results := make([][]float32, len(texts))
	for i, text := range texts {
		results[i] = ngramHash(text, ngramDim)
	}
	return results
}

// ngramHash produces a fixed-length embedding from character trigrams.
// rolling hash acc.wrapping_mul(31).wrapping_add(c as u32), positive accumulation only,
// L2 normalization. No character filtering — all runes participate.
func ngramHash(text string, dim int) []float32 {
	vec := make([]float32, dim)
	lower := strings.ToLower(text)
	chars := []rune(lower)
	if len(chars) < 3 {
		return vec
	}

	// Character trigram windows (rune-level, matching Rust chars.windows(3)).
	for i := 0; i+3 <= len(chars); i++ {
		window := chars[i : i+3]
		var hash uint32
		for _, c := range window {
			hash = hash*31 + uint32(c) // Rust: acc.wrapping_mul(31).wrapping_add(c as u32)
		}
		vec[hash%uint32(dim)] += 1.0 // Rust: positive accumulation only
	}

	// L2 normalize.
	var norm float32
	for _, v := range vec {
		norm += v * v
	}
	norm = float32(math.Sqrt(float64(norm)))
	if norm > 0 {
		for i := range vec {
			vec[i] /= norm
		}
	}
	return vec
}

// rollingHash produces a deterministic hash matching Rust's (acc * 31) + char_as_u32.
func rollingHash(s string) uint32 {
	var acc uint32
	for _, c := range s {
		acc = acc*31 + uint32(c)
	}
	return acc
}

// CosineSimilarity computes the cosine similarity between two vectors.
func CosineSimilarity(a, b []float32) float64 {
	return vecmath.CosineSimilarity(a, b)
}
