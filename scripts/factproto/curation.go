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
	"os"
	"time"

	"roboticus/internal/agent/memory"
	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/daemon"
	"roboticus/internal/db"
	"roboticus/internal/llm"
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

// runCorrections runs the correction_capture step until no message waits, writes one JSON line per
// checked message to logPath (the format of the detector measurement, scored against the hand
// labels), and prints a summary. Messages stored before message authority are judged by their
// session scope with the daemon's own rules.
func runCorrections(ctx context.Context, store *db.Store, cfg *core.Config, endpoint, candidate, logPath string) {
	p := memory.NewConsolidationPipeline()
	p.FactExtractor = httpExtractor{endpoint: endpoint}
	p.FactExtraction = cfg.Memory.FactExtraction.Settings()
	p.CorrectionCapture = cfg.Memory.CorrectionCapture.Settings()
	p.PrincipalScope = daemon.ScopeResolver(cfg, store)
	start := time.Now()
	lessons, lastAttempts := 0, -1
	for {
		lessons += p.RunCorrectionCapture(ctx, store)
		var attempts int
		if err := store.QueryRowContext(ctx, `SELECT COUNT(*) + COALESCE(SUM(attempts), 0) FROM correction_log`).Scan(&attempts); err != nil {
			fail(err)
		}
		if attempts == lastAttempts {
			break
		}
		lastAttempts = attempts
	}
	rows, err := store.QueryContext(ctx,
		`SELECT substr(c.message_id, 1, 8), c.status, COALESCE(c.act, ''), COALESCE(c.reason, ''),
		        c.lesson_id IS NOT NULL, COALESCE(l.group_id, ''), COALESCE(l.quote, ''), COALESCE(l.mistake, ''), COALESCE(l.lesson, '')
		   FROM correction_log c
		   JOIN session_messages m ON m.id = c.message_id
		   LEFT JOIN lesson_memory l ON l.id = c.lesson_id
		  ORDER BY m.created_at, m.id`)
	if err != nil {
		fail(err)
	}
	defer func() { _ = rows.Close() }()
	f, err := os.Create(logPath)
	if err != nil {
		fail(err)
	}
	defer func() { _ = f.Close() }()
	enc := json.NewEncoder(f)
	statuses := map[string]int{}
	for rows.Next() {
		var id, status, act, reason, group, quote, mistake, lesson string
		var correction bool
		if err := rows.Scan(&id, &status, &act, &reason, &correction, &group, &quote, &mistake, &lesson); err != nil {
			fail(err)
		}
		statuses[status]++
		_ = enc.Encode(map[string]any{"id": id, "status": status, "act": act, "reason": reason, "correction": correction,
			"group": group, "quote": quote, "mistake": mistake, "lesson": lesson})
	}
	if err := rows.Err(); err != nil {
		fail(err)
	}
	out, _ := json.Marshal(map[string]any{"candidate": candidate, "lessons": lessons, "statuses": statuses,
		"seconds": time.Since(start).Seconds()})
	fmt.Println(string(out))
}

// runSources runs the source_extraction step (dreaming plan F6) with the daemon's outside-author
// classification until a pass changes nothing, and prints a summary of source_extraction_log.
func runSources(ctx context.Context, store *db.Store, ec *llm.EmbeddingClient, mem core.MemoryConfig, endpoint, candidate string) {
	p := memory.NewConsolidationPipeline()
	p.FactExtractor = httpExtractor{endpoint: endpoint}
	p.FactExtraction = mem.FactExtraction.Settings()
	p.SourceExtraction = mem.SourceExtraction.Settings()
	p.OutsideSource = tools.TaintsTurn
	p.EmbedClient = ec
	start := time.Now()
	facts, embedded, last := 0, 0, -1
	for {
		f, e := p.RunSourceExtraction(ctx, store)
		facts, embedded = facts+f, embedded+e
		var attempts int
		if err := store.QueryRowContext(ctx, `SELECT COUNT(*) + COALESCE(SUM(attempts), 0) FROM source_extraction_log`).Scan(&attempts); err != nil {
			fail(err)
		}
		if attempts == last && e == 0 {
			break
		}
		last = attempts
	}
	statuses := map[string]int{}
	rows, err := store.QueryContext(ctx, `SELECT status, COUNT(*) FROM source_extraction_log GROUP BY status`)
	if err != nil {
		fail(err)
	}
	for rows.Next() {
		var s string
		var n int
		if err := rows.Scan(&s, &n); err != nil {
			fail(err)
		}
		statuses[s] = n
	}
	_ = rows.Close()
	var sentMillis int64
	_ = store.QueryRowContext(ctx, `SELECT COALESCE(SUM(duration_ms), 0) FROM source_extraction_log`).Scan(&sentMillis)
	out, _ := json.Marshal(map[string]any{"candidate": candidate, "facts_written": facts, "embedded": embedded,
		"statuses": statuses, "model_seconds": float64(sentMillis) / 1000, "seconds": time.Since(start).Seconds()})
	fmt.Println(string(out))
}
