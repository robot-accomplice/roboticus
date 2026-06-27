package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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

// EmbedSingle generates an embedding for a single text under the given task.
func (ec *EmbeddingClient) EmbedSingle(ctx context.Context, text string, task EmbedTask) ([]float32, error) {
	results, err := ec.Embed(ctx, []string{text}, task)
	if err != nil {
		return nil, err
	}
	if len(results) == 0 {
		return nil, fmt.Errorf("embedding returned no results")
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

// embedOpenAI calls the OpenAI-compatible /v1/embeddings endpoint using the
// provider snapshot taken by Embed.
func (ec *EmbeddingClient) embedOpenAI(ctx context.Context, p *Provider, texts []string, task EmbedTask) ([][]float32, error) {
	// The task prefixes ("search_document: " …) are a nomic-embed-text training
	// convention; prepending them to non-nomic models (OpenAI, Voyage, Mistral,
	// Jina, …) is out-of-distribution and corrupts their embeddings. Apply them
	// only for nomic models.
	input := texts
	if isNomicEmbedModel(p.EmbeddingModel) {
		input = applyTaskPrefix(task, texts)
	}
	// The bundled LOCAL embedder pools each input in one physical batch sized to its
	// context window (the sidecar's ubatch = ctx); an input past that is rejected
	// (HTTP 500) and would silently degrade THAT content to the n-gram floor (F4).
	// Cap local inputs to the context budget so they embed (truncated + logged)
	// instead of failing — far better recall than n-gram on the whole entry. Cloud
	// embedders (8k+ token windows) manage their own length, so they are not capped.
	if p.IsLocal {
		input = capLocalEmbedInputs(input)
	}
	body := map[string]any{
		"input": input,
		"model": p.EmbeddingModel,
	}
	rawBody, _ := json.Marshal(body)

	url := strings.TrimRight(p.URL, "/") + p.EmbeddingPath
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	ec.setAuth(req, p)

	resp, err := ec.httpClient.Do(req)
	if err != nil {
		// A canceled/expired CALLER context is not an embedder failure: the caller's
		// operation was abandoned, so substituting an n-gram result and returning it as
		// success would be a degraded answer for work nobody is waiting on — and it
		// misreports as "embedding request failed" when the embedder is healthy (the
		// 2026-06-26 status=semantic-but-correction-prints-n-gram contradiction, item
		// #5). Return the context error instead; every caller checks it. Only a genuine
		// embedder failure (transport error, connection refused) degrades to n-gram.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		log.Warn().Err(err).Msg("embedding request failed, using n-gram fallback")
		return ec.fallbackNgram(texts), nil
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		log.Warn().Int("status", resp.StatusCode).Msg("embedding API error, using n-gram fallback")
		return ec.fallbackNgram(texts), nil
	}

	var result embeddingResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decoding embedding response: %w", err)
	}
	return result.vectors(), nil
}

// embeddingResponse covers the two response envelopes the OpenAI-compatible
// embedding request can elicit: OpenAI-style providers return data[].embedding,
// while Ollama's /api/embed returns a top-level embeddings[][]. The bundled
// local Ollama embedder (the default) uses /api/embed, so supporting both is
// required for the semantic tier to actually produce vectors rather than
// silently degrading to empty embeddings.
type embeddingResponse struct {
	Data []struct {
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Embeddings [][]float32 `json:"embeddings"`
}

func (r embeddingResponse) vectors() [][]float32 {
	if len(r.Data) > 0 {
		out := make([][]float32, len(r.Data))
		for i, d := range r.Data {
			out[i] = d.Embedding
		}
		return out
	}
	return r.Embeddings
}

// embedGoogle calls the Google Generative AI batch embed endpoint using the
// provider snapshot taken by Embed.
func (ec *EmbeddingClient) embedGoogle(ctx context.Context, p *Provider, texts []string) ([][]float32, error) {
	apiKey := ""
	if KeyResolver != nil {
		apiKey = KeyResolver(p.Name + "_api_key")
	}

	// Build batch request.
	type part struct {
		Text string `json:"text"`
	}
	type content struct {
		Parts []part `json:"parts"`
	}
	type embedReq struct {
		Model   string  `json:"model"`
		Content content `json:"content"`
	}
	requests := make([]embedReq, len(texts))
	model := "models/" + p.EmbeddingModel
	for i, t := range texts {
		requests[i] = embedReq{
			Model:   model,
			Content: content{Parts: []part{{Text: t}}},
		}
	}

	body, _ := json.Marshal(map[string]any{"requests": requests})
	url := fmt.Sprintf("%s/v1beta/%s:batchEmbedContents?key=%s",
		strings.TrimRight(p.URL, "/"), model, apiKey)

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := ec.httpClient.Do(req)
	if err != nil {
		log.Warn().Err(err).Msg("google embedding request failed, using n-gram fallback")
		return ec.fallbackNgram(texts), nil
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		log.Warn().Int("status", resp.StatusCode).Msg("google embedding API error, using n-gram fallback")
		return ec.fallbackNgram(texts), nil
	}

	var result struct {
		Embeddings []struct {
			Values []float32 `json:"values"`
		} `json:"embeddings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("decoding google embedding response: %w", err)
	}

	embeddings := make([][]float32, len(result.Embeddings))
	for i, e := range result.Embeddings {
		embeddings[i] = e.Values
	}
	return embeddings, nil
}

// setAuth adds authentication headers to the request for the given provider
// snapshot.
func (ec *EmbeddingClient) setAuth(req *http.Request, p *Provider) {
	if p == nil {
		return
	}
	apiKey := ""
	if KeyResolver != nil {
		apiKey = KeyResolver(p.Name + "_api_key")
	}
	if apiKey == "" {
		return
	}

	if p.AuthHeader != "" {
		req.Header.Set(p.AuthHeader, apiKey)
	} else {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}

	for k, v := range p.ExtraHeaders {
		req.Header.Set(k, v)
	}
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
// Rust parity: embedding.rs fallback_ngram() — lowercase, rune-level char windows(3),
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
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, normA, normB float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		normA += float64(a[i]) * float64(a[i])
		normB += float64(b[i]) * float64(b[i])
	}
	denom := math.Sqrt(normA) * math.Sqrt(normB)
	if denom == 0 {
		return 0
	}
	return dot / denom
}
