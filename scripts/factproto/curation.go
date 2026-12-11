package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"kopos/internal/agent/memory"
	"kopos/internal/core"
	"kopos/internal/daemon"
	"kopos/internal/db"
	"kopos/internal/llm"
)

// Mode "curation" runs the production fact extraction step (memory.ConsolidationPipeline) on the
// store copy, against -endpoint, until no principal message waits. It measures the production
// writer, which the model modes do not: photo descriptions, typed rows in knowledge_facts and the curation embedding
// backfill. The step records each request in fact_extraction_log of the copy.

// httpExtractor sends extraction and photo description requests straight to an OpenAI-compatible
// endpoint, with the request shape the LLM service sends on the maintenance route.
type httpExtractor struct{ endpoint string }

func (h httpExtractor) ExtractFacts(ctx context.Context, req memory.FactRequest) (memory.FactCall, error) {
	return h.post(ctx, map[string]any{
		"messages": []map[string]string{{"role": "system", "content": req.System}, {"role": "user", "content": req.User}},
	}, req.MaxTokens, "")
}

// Model reports the endpoint as able to read images: the chat server of the store has a vision
// projector. A server without one answers each request with an error, which the copy records.
func (h httpExtractor) Model(context.Context) (string, bool, string) { return h.endpoint, true, "" }

func (h httpExtractor) DescribeImage(ctx context.Context, req memory.ImageRequest) (memory.FactCall, error) {
	content := []map[string]any{{"type": "text", "text": memory.ImageRequestText(req)}}
	var hashes string
	for _, img := range req.Images {
		url := img.URL
		if img.Data != "" {
			url = "data:" + img.MediaType + ";base64," + img.Data
			sum := sha256.Sum256([]byte(img.Data))
			hashes += " sha256:" + hex.EncodeToString(sum[:])
		}
		content = append(content, map[string]any{"type": "image_url", "image_url": map[string]string{"url": url}})
	}
	return h.post(ctx, map[string]any{"messages": []map[string]any{{"role": "user", "content": content}}},
		req.MaxTokens, "images:"+hashes)
}

// post sends body with the shared request settings. The recorded request is the body, or record
// when it is set (an image request is not copied with its bytes).
func (h httpExtractor) post(ctx context.Context, body map[string]any, maxTokens int, record string) (memory.FactCall, error) {
	body["temperature"] = 0
	body["max_tokens"] = maxTokens
	body["chat_template_kwargs"] = map[string]any{"enable_thinking": false}
	raw, _ := json.Marshal(body)
	call := memory.FactCall{Model: h.endpoint, Request: string(raw)}
	if record != "" {
		call.Request = record
	}
	cctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	hreq, err := http.NewRequestWithContext(cctx, http.MethodPost, h.endpoint, bytes.NewReader(raw))
	if err != nil {
		return call, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(hreq)
	if err != nil {
		return call, err
	}
	defer func() { _ = resp.Body.Close() }()
	reply, err := io.ReadAll(resp.Body)
	if err != nil {
		return call, err
	}
	if resp.StatusCode != http.StatusOK {
		return call, fmt.Errorf("status %d: %s", resp.StatusCode, reply)
	}
	var cr struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(reply, &cr); err != nil || len(cr.Choices) == 0 {
		return call, fmt.Errorf("no completion in response")
	}
	call.Response = cr.Choices[0].Message.Content
	return call, nil
}

func runCuration(ctx context.Context, store *db.Store, ec *llm.EmbeddingClient, mem core.MemoryConfig, endpoint, candidate string) {
	p := memory.NewConsolidationPipeline()
	p.FactExtractor = httpExtractor{endpoint: endpoint}
	p.ImageDescriber = httpExtractor{endpoint: endpoint}
	p.FactExtraction = mem.FactExtraction.Settings()
	p.PrincipalNames = mem.PrincipalNames
	p.EpisodeSummary = mem.EpisodeSummary.Settings()
	p.FactDurability = mem.FactDurability.Settings()
	p.EmbedClient = ec
	start := time.Now()
	var images, facts, entities, summaries, retired, embedded, lastAttempts int
	for {
		r := p.RunFactExtraction(ctx, store)
		e := r.Embedded
		images, facts, entities, summaries, retired, embedded = images+r.Images, facts+r.Facts, entities+r.Entities, summaries+r.Summaries, retired+r.RepliesRetired, embedded+e
		// Stop when a pass changed nothing. Counting messages with no record would never reach zero:
		// extraction skips, on purpose, a message in an active session that has no reply yet.
		var attempts int
		if err := store.QueryRowContext(ctx,
			`SELECT (SELECT COALESCE(SUM(attempts), 0) FROM fact_extraction_log) + (SELECT COALESCE(SUM(attempts), 0) FROM image_description_log) + (SELECT COALESCE(SUM(attempts), 0) FROM entity_typing_log) + (SELECT COALESCE(SUM(attempts), 0) FROM episode_summary_log)`).Scan(&attempts); err != nil {
			fail(err)
		}
		if attempts == lastAttempts && e == 0 {
			break
		}
		lastAttempts = attempts
	}
	var units, strict, parsedOK int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(strict_parse), 0), COALESCE(SUM(status = 'ok'), 0) FROM fact_extraction_log`).
		Scan(&units, &strict, &parsedOK); err != nil {
		fail(err)
	}
	out, _ := json.Marshal(map[string]any{
		"candidate": candidate, "units": units, "images_described": images, "facts_written": facts, "entities_typed": entities, "episodes_summarized": summaries, "replies_retired": retired, "embedded": embedded,
		"strict_parse": strict, "parsed": parsedOK, "seconds": time.Since(start).Seconds(),
		"units_per_minute": float64(units) / time.Since(start).Minutes(),
	})
	fmt.Println(string(out))
}

// runDurability runs the fact_durability step until it decides nothing more, and prints a summary.
// Facts of older messages are judged by their session scope with the daemon's own rules.
func runDurability(ctx context.Context, store *db.Store, cfg *core.Config, endpoint, candidate string) {
	p := memory.NewConsolidationPipeline()
	p.FactExtractor = httpExtractor{endpoint: endpoint}
	p.FactExtraction = cfg.Memory.FactExtraction.Settings()
	p.FactDurability = cfg.Memory.FactDurability.Settings()
	p.PrincipalScope = daemon.ScopeResolver(cfg, store)
	start := time.Now()
	decided := 0
	for {
		n := p.RunFactDurability(ctx, store)
		if n == 0 {
			break
		}
		decided += n
	}
	var durable, decaying, superseded int
	if err := store.QueryRowContext(ctx,
		`SELECT COALESCE(SUM(durability = 'durable'), 0), COALESCE(SUM(durability = 'decaying'), 0),
		        COALESCE(SUM(state_reason = ?), 0)
		   FROM semantic_memory WHERE category = 'fact'`, db.DurableSupersededReason).Scan(&durable, &decaying, &superseded); err != nil {
		fail(err)
	}
	out, _ := json.Marshal(map[string]any{"candidate": candidate, "decided": decided, "durable": durable,
		"decaying": decaying, "superseded": superseded, "seconds": time.Since(start).Seconds()})
	fmt.Println(string(out))
}
