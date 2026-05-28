package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// EmbeddingTier reports the embedding strength resolved for a config. Status,
// CLI, UI, and benchmark surfaces use it so the active behavioral-correction
// tier is visible instead of silently degrading. BuildEmbedder constructs the
// live client and this tier together, so the two cannot drift.
type EmbeddingTier struct {
	Mode     string `json:"mode"`             // EmbedModeProvider | EmbedModeFallback
	Provider string `json:"provider"`         // selected provider name, "" on fallback
	Model    string `json:"model"`            // embedding model, "" on fallback
	Detail   string `json:"detail,omitempty"` // why a configured embedder fell back (e.g. unreachable)
}

// SelectEmbeddingProvider returns the provider name used for embeddings:
// memory.embedding_provider when set, else a local provider with embedding
// config (preferred so the offline, key-free embedder wins over a cloud one),
// else any provider with embedding config. Names are scanned in sorted order
// for determinism. Returns "" when no provider qualifies (n-gram fallback).
func SelectEmbeddingProvider(cfg *core.Config) string {
	if cfg == nil {
		return ""
	}
	if name := strings.TrimSpace(cfg.Memory.EmbeddingProvider); name != "" {
		return name
	}
	names := make([]string, 0, len(cfg.Providers))
	for name := range cfg.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	// Prefer a local embedding provider over a cloud one: local is offline and
	// needs no API key, and shipping memory text to a cloud embedder when a
	// local option exists is a privacy/cost regression.
	for _, name := range names {
		pc := cfg.Providers[name]
		if pc.IsLocal && (pc.EmbeddingModel != "" || pc.EmbeddingPath != "") {
			return name
		}
	}
	for _, name := range names {
		pc := cfg.Providers[name]
		if pc.EmbeddingModel != "" || pc.EmbeddingPath != "" {
			return name
		}
	}
	return ""
}

// ResolveEmbeddingTier reports the configured embedding tier for cfg without
// probing reachability. "semantic" only when the selected provider declares an
// embedding endpoint path (what Embed requires to call out); otherwise the
// n-gram fallback. BuildEmbedder layers a reachability probe on top of this.
func ResolveEmbeddingTier(cfg *core.Config) EmbeddingTier {
	name := SelectEmbeddingProvider(cfg)
	if name == "" {
		return EmbeddingTier{Mode: EmbedModeFallback}
	}
	pc, ok := cfg.Providers[name]
	if !ok || pc.EmbeddingPath == "" {
		return EmbeddingTier{Mode: EmbedModeFallback}
	}
	return EmbeddingTier{
		Mode:     EmbedModeProvider,
		Provider: name,
		Model:    pc.EmbeddingModel,
	}
}

// newEmbeddingClientForProvider builds a client from the named provider's
// config, mirroring the daemon's construction. Returns the n-gram client when
// the name is empty or the provider is unknown.
func newEmbeddingClientForProvider(cfg *core.Config, name string) *EmbeddingClient {
	if cfg == nil || name == "" {
		return NewEmbeddingClient(nil)
	}
	pc, ok := cfg.Providers[name]
	if !ok {
		return NewEmbeddingClient(nil)
	}
	return NewEmbeddingClient(&Provider{
		Name:           name,
		URL:            pc.URL,
		Format:         APIFormat(pc.Format),
		EmbeddingPath:  pc.EmbeddingPath,
		EmbeddingModel: pc.EmbeddingModel,
		IsLocal:        pc.IsLocal,
	})
}

// IsLocal reports whether the client targets a local (offline) provider.
func (ec *EmbeddingClient) IsLocal() bool {
	return ec != nil && ec.provider != nil && ec.provider.IsLocal
}

// Probe verifies the configured provider can actually produce an embedding,
// returning the underlying error instead of masking it with the n-gram
// fallback the way Embed does. It is the basis for honest tier reporting: a
// local embedder that is unreachable or whose model is not pulled must report
// (and run on) the fallback floor rather than claim semantic strength. Probe
// uses the OpenAI-compatible embedding shape, which is what local embedders
// (e.g. Ollama at /api/embed) speak.
func (ec *EmbeddingClient) Probe(ctx context.Context) error {
	if ec == nil || ec.provider == nil || ec.provider.EmbeddingPath == "" {
		return errors.New("no embedding provider configured")
	}
	rawBody, _ := json.Marshal(map[string]any{
		"input": []string{"probe"},
		"model": ec.provider.EmbeddingModel,
	})
	url := strings.TrimRight(ec.provider.URL, "/") + ec.provider.EmbeddingPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(rawBody))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	ec.setAuth(req)

	resp, err := ec.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("embedding provider returned status %d", resp.StatusCode)
	}
	// A 200 is not enough: a response whose envelope we cannot parse (e.g. a
	// shape mismatch) yields empty vectors and a silently dead semantic tier.
	// Require a real vector so the reachability probe reflects usability.
	var parsed embeddingResponse
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return fmt.Errorf("decoding embedding response: %w", err)
	}
	vecs := parsed.vectors()
	if len(vecs) == 0 || len(vecs[0]) == 0 {
		return errors.New("embedding provider returned no usable vectors")
	}
	return nil
}

// BuildEmbedder resolves the embedding provider (local-first), constructs the
// client, and — for a local provider — probes reachability within timeout. On
// probe failure it returns the n-gram client and a fallback tier whose Detail
// explains why, so callers never report or run a tier the embedder cannot
// deliver. Cloud providers are trusted as configured (no boot-time external
// call); their transient failures are handled by Embed's per-call fallback.
func BuildEmbedder(ctx context.Context, cfg *core.Config, timeout time.Duration) (*EmbeddingClient, EmbeddingTier) {
	tier := ResolveEmbeddingTier(cfg)
	if tier.Mode == EmbedModeFallback {
		return NewEmbeddingClient(nil), tier
	}
	client := newEmbeddingClientForProvider(cfg, tier.Provider)
	if !client.IsLocal() {
		return client, tier
	}
	probeCtx := ctx
	if timeout > 0 {
		var cancel context.CancelFunc
		probeCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if err := client.Probe(probeCtx); err != nil {
		log.Warn().Str("provider", tier.Provider).Str("model", tier.Model).Err(err).
			Msg("local embedder unreachable; running on n-gram fallback (run `roboticus models provision-embedder`)")
		return NewEmbeddingClient(nil), EmbeddingTier{
			Mode:   EmbedModeFallback,
			Detail: fmt.Sprintf("%s unreachable: %v", tier.Provider, err),
		}
	}
	return client, tier
}
