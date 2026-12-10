package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"kopos/internal/agent/memory"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
)

// Mode "curation" runs the production fact extraction step (memory.ConsolidationPipeline) on the
// store copy, against -endpoint, until no principal message waits. It measures the production
// writer, which the model modes do not: typed rows in knowledge_facts and the curation embedding
// backfill. The step records each request in fact_extraction_log of the copy.

// httpExtractor sends extraction requests straight to an OpenAI-compatible endpoint, with the
// request shape the LLM service sends on the maintenance route.
type httpExtractor struct{ endpoint string }

func (h httpExtractor) ExtractFacts(ctx context.Context, req memory.FactRequest) (memory.FactCall, error) {
	body, _ := json.Marshal(map[string]any{
		"messages":             []map[string]string{{"role": "system", "content": req.System}, {"role": "user", "content": req.User}},
		"temperature":          0,
		"max_tokens":           req.MaxTokens,
		"chat_template_kwargs": map[string]any{"enable_thinking": false},
	})
	call := memory.FactCall{Model: h.endpoint, Request: string(body)}
	cctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	hreq, err := http.NewRequestWithContext(cctx, http.MethodPost, h.endpoint, bytes.NewReader(body))
	if err != nil {
		return call, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(hreq)
	if err != nil {
		return call, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return call, err
	}
	if resp.StatusCode != http.StatusOK {
		return call, fmt.Errorf("status %d: %s", resp.StatusCode, raw)
	}
	var cr struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &cr); err != nil || len(cr.Choices) == 0 {
		return call, fmt.Errorf("no completion in response")
	}
	call.Response = cr.Choices[0].Message.Content
	return call, nil
}

func runCuration(ctx context.Context, store *db.Store, ec *llm.EmbeddingClient, endpoint, candidate string) {
	p := memory.NewConsolidationPipeline()
	p.FactExtractor = httpExtractor{endpoint: endpoint}
	p.FactExtraction = core.MemoryFactExtractionConfig{}.Settings()
	p.EmbedClient = ec
	start := time.Now()
	var facts, embedded, lastAttempts int
	for {
		f, e := p.RunFactExtraction(ctx, store)
		facts, embedded = facts+f, embedded+e
		// Stop when a pass changed nothing. Counting messages with no record would never reach zero:
		// extraction skips, on purpose, a message in an active session that has no reply yet.
		var attempts int
		if err := store.QueryRowContext(ctx,
			`SELECT COALESCE(SUM(attempts), 0) FROM fact_extraction_log`).Scan(&attempts); err != nil {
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
		"candidate": candidate, "units": units, "facts_written": facts, "embedded": embedded,
		"strict_parse": strict, "parsed": parsedOK, "seconds": time.Since(start).Seconds(),
		"units_per_minute": float64(units) / time.Since(start).Minutes(),
	})
	fmt.Println(string(out))
}
