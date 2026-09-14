// embedding_transports.go — the per-provider HTTP transports for embeddings.
//
// Split out of embedding.go, which had reached the ~500-line cap: that file now holds the client's
// state, mode reporting and the deterministic n-gram floor, while the wire formats live here. The
// division is by RESPONSIBILITY rather than by size -- everything in this file knows what a specific
// vendor's endpoint looks like, and nothing outside it does.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/rs/zerolog/log"
)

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
	apiKey := keyResolverFor(p)(p.Name + "_api_key")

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
	// The key travels in a HEADER, not `?key=`: the failure path below logs the error, and Go wraps
	// transport failures in *url.Error, which embeds the full URL. See core/logging_redact.go.
	url := fmt.Sprintf("%s/v1beta/%s:batchEmbedContents",
		strings.TrimRight(p.URL, "/"), model)

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", apiKey)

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
	apiKey := keyResolverFor(p)(p.Name + "_api_key")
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
