// Command factproto extracts facts from a COPY of a Kopos store, for the fact extraction model
// bake-off (docs/decisions/2026-12-09-fact-extraction-model.md, decision A of the dreaming plan).
//
// WHY one harness for every candidate. The bake-off compares models, not prompts: every model
// candidate gets the same prompt, the same input units and the same writer. Only the endpoint
// changes. Mode "sentences" is the no-model control (C1): it writes the principal's sentences as
// they are, so the record shows how much of a gain comes from the model and how much from
// indexing the principal's words at all.
//
// A unit is one principal message, with the assistant message before it and the reply after it
// as context. Facts are written as active semantic_memory rows (category "fact") with an
// embedding, dated at the message, so both search legs and the age ranking see them as a
// curation write would. Every request, response, parse result and time goes to -log as JSON
// lines (exact bytes), so a score can be traced to the model output that produced it.
//
// Run it only on a copy: it writes to the store.
//
//	go run ./scripts/factproto -config ~/.kopos/eval/factproto/c4/kopos.toml \
//	  -endpoint http://127.0.0.1:8092/v1/chat/completions -candidate c4 -log c4/extract.jsonl
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"kopos/internal/core"
	"kopos/internal/daemon"
	"kopos/internal/db"
	"kopos/internal/llm"
)

const (
	factCategory   = "fact"
	factConfidence = 0.8
	contextRunes   = 600 // assistant context kept on each side of the principal message
	minWords       = 3   // a C1 sentence shorter than this is not a fact
	maxTokens      = 1024
	requestTimeout = 5 * time.Minute
	previewRunes   = 200 // content_preview length, as the embedder writes it
)

const systemPrompt = `You extract facts for the long-term memory of a personal assistant.
Read the exchange. List each fact that the PRINCIPAL states: about people, places, plans, travel,
dates, preferences, arrangements, accounts, or the world. Do not list a fact that only the
assistant says. Do not list questions, greetings, thanks, or requests to do something.
Make each fact stand alone: resolve pronouns, and turn relative dates into calendar dates with the
message date.
Return only JSON, with no other text:
{"facts":[{"subject":"...","predicate":"...","object":"...","valid_until":"YYYY-MM-DD or null","sentence":"one self-contained sentence"}]}
Return {"facts":[]} when the principal states no fact.`

type unit struct {
	msgID, sessionID, text, before, after string
	at                                    time.Time
}

type fact struct {
	Subject    string  `json:"subject"`
	Predicate  string  `json:"predicate"`
	Object     string  `json:"object"`
	ValidUntil *string `json:"valid_until"`
	Sentence   string  `json:"sentence"`
}

type logLine struct {
	Candidate   string          `json:"candidate"`
	MessageID   string          `json:"message_id"`
	Request     json.RawMessage `json:"request,omitempty"`
	Response    string          `json:"response,omitempty"`
	StrictParse bool            `json:"strict_parse"`
	Parsed      bool            `json:"parsed"`
	Facts       []fact          `json:"facts"`
	Written     []string        `json:"written_ids"`
	Millis      int64           `json:"ms"`
	Err         string          `json:"error,omitempty"`
}

func main() {
	cfgPath := flag.String("config", "", "kopos.toml of the store copy")
	endpoint := flag.String("endpoint", "", "OpenAI-compatible chat completions URL; empty with -mode sentences")
	mode := flag.String("mode", "model", "model | sentences")
	candidate := flag.String("candidate", "", "candidate id, recorded on every log line")
	logPath := flag.String("log", "", "JSON lines log of every request and result")
	flag.Parse()
	if *cfgPath == "" || *candidate == "" || *logPath == "" || (*mode == "model" && *endpoint == "") {
		fail(errors.New("-config, -candidate, -log and (for mode model) -endpoint are required"))
	}
	cfg, err := core.LoadConfigFromFile(*cfgPath)
	if err != nil {
		fail(err)
	}
	live, _ := filepath.Abs(filepath.Join(os.Getenv("HOME"), ".kopos", "state.db"))
	if p, _ := filepath.Abs(cfg.Database.Path); p == live {
		fail(fmt.Errorf("refusing to write to the live store: %s", p))
	}
	ctx := context.Background()
	store, err := db.Open(cfg.Database.Path)
	if err != nil {
		fail(err)
	}
	defer func() { _ = store.Close() }()
	ec, stopEmbedder, err := daemon.LocalEmbedder(ctx, &cfg)
	if err != nil {
		fail(fmt.Errorf("embedder: %w", err))
	}
	defer stopEmbedder()

	units, err := loadUnits(ctx, store)
	if err != nil {
		fail(err)
	}
	logFile, err := os.Create(*logPath)
	if err != nil {
		fail(err)
	}
	defer func() { _ = logFile.Close() }()
	enc := json.NewEncoder(logFile)

	start := time.Now()
	var written, strict, parsed int
	for _, u := range units {
		line := logLine{Candidate: *candidate, MessageID: u.msgID}
		t0 := time.Now()
		switch *mode {
		case "sentences":
			line.Facts, line.Parsed, line.StrictParse = sentenceFacts(u.text), true, true
		case "model":
			line.Request, line.Response, line.Facts, line.StrictParse, line.Parsed, err = extract(ctx, *endpoint, u)
			if err != nil {
				line.Err = err.Error()
			}
		default:
			fail(fmt.Errorf("unknown -mode %q", *mode))
		}
		line.Millis = time.Since(t0).Milliseconds()
		for _, f := range line.Facts {
			id, werr := writeFact(ctx, store, ec, u, f)
			if werr != nil {
				line.Err = strings.TrimSpace(line.Err + "; write: " + werr.Error())
				continue
			}
			line.Written = append(line.Written, id)
		}
		written += len(line.Written)
		if line.StrictParse {
			strict++
		}
		if line.Parsed {
			parsed++
		}
		if err := enc.Encode(line); err != nil {
			fail(err)
		}
	}
	summary := map[string]any{
		"candidate": *candidate, "units": len(units), "facts_written": written,
		"strict_parse": strict, "parsed": parsed, "seconds": time.Since(start).Seconds(),
		"units_per_minute": float64(len(units)) / time.Since(start).Minutes(),
	}
	out, _ := json.Marshal(summary)
	fmt.Println(string(out))
}

// loadUnits returns every principal message in session order, with its assistant neighbours.
func loadUnits(ctx context.Context, store *db.Store) ([]unit, error) {
	rows, err := store.QueryContext(ctx,
		`SELECT id, session_id, role, content, created_at FROM session_messages
		  WHERE role IN ('user', 'assistant') ORDER BY session_id, created_at, id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	type msg struct {
		id, session, role, content string
		at                         int64
	}
	var all []msg
	for rows.Next() {
		var m msg
		if err := rows.Scan(&m.id, &m.session, &m.role, &m.content, &m.at); err != nil {
			return nil, err
		}
		all = append(all, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var units []unit
	for i, m := range all {
		if m.role != "user" || strings.TrimSpace(m.content) == "" {
			continue
		}
		u := unit{msgID: m.id, sessionID: m.session, text: m.content, at: time.UnixMilli(m.at).UTC()}
		if i > 0 && all[i-1].session == m.session && all[i-1].role == "assistant" {
			u.before = truncate(all[i-1].content, contextRunes)
		}
		if i+1 < len(all) && all[i+1].session == m.session && all[i+1].role == "assistant" {
			u.after = truncate(all[i+1].content, contextRunes)
		}
		units = append(units, u)
	}
	return units, nil
}

// extract sends one unit to the model. strict is true when the reply is the JSON object and
// nothing else; parsed is true when a JSON object could be found in it (the facts written).
func extract(ctx context.Context, endpoint string, u unit) (req json.RawMessage, resp string, facts []fact, strict, parsed bool, err error) {
	userMsg := fmt.Sprintf("Message date: %s\nAssistant before: %s\nPrincipal: %s\nAssistant after: %s",
		u.at.Format("2006-01-02 (Monday)"), orNone(u.before), u.text, orNone(u.after))
	body := map[string]any{
		"messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userMsg},
		},
		"temperature":          0,
		"max_tokens":           maxTokens,
		"chat_template_kwargs": map[string]any{"enable_thinking": false},
	}
	req, _ = json.Marshal(body)
	cctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	hreq, err := http.NewRequestWithContext(cctx, http.MethodPost, endpoint, bytes.NewReader(req))
	if err != nil {
		return req, "", nil, false, false, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	hresp, err := http.DefaultClient.Do(hreq)
	if err != nil {
		return req, "", nil, false, false, err
	}
	defer func() { _ = hresp.Body.Close() }()
	raw, err := io.ReadAll(hresp.Body)
	resp = string(raw)
	if err != nil {
		return req, resp, nil, false, false, err
	}
	if hresp.StatusCode != http.StatusOK {
		return req, resp, nil, false, false, fmt.Errorf("status %d", hresp.StatusCode)
	}
	var cr struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &cr); err != nil || len(cr.Choices) == 0 {
		return req, resp, nil, false, false, fmt.Errorf("no completion in response")
	}
	facts, strict, parsed = parseFacts(cr.Choices[0].Message.Content)
	return req, resp, facts, strict, parsed, nil
}

var jsonObject = regexp.MustCompile(`(?s)\{.*\}`)

// parseFacts reads the model's reply. Strict: the whole reply is the object. Otherwise the
// outermost {...} is tried (fences or prose around it), which counts as parsed, not strict.
func parseFacts(content string) (facts []fact, strict, parsed bool) {
	var out struct {
		Facts []fact `json:"facts"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(content)), &out) == nil {
		return usable(out.Facts), true, true
	}
	if m := jsonObject.FindString(content); m != "" && json.Unmarshal([]byte(m), &out) == nil {
		return usable(out.Facts), false, true
	}
	return nil, false, false
}

func usable(in []fact) []fact {
	var out []fact
	for _, f := range in {
		if strings.TrimSpace(f.Sentence) != "" {
			out = append(out, f)
		}
	}
	return out
}

var sentenceEnd = regexp.MustCompile(`[.!?\n]+\s*`)

// sentenceFacts is the no-model control: every sentence of the principal's message with at
// least minWords words, as it is.
func sentenceFacts(text string) []fact {
	var out []fact
	for _, s := range sentenceEnd.Split(text, -1) {
		s = strings.TrimSpace(s)
		if len(strings.Fields(s)) >= minWords {
			out = append(out, fact{Sentence: s})
		}
	}
	return out
}

// writeFact stores one fact as an active semantic row dated at its message, with an embedding.
// The key is a hash of the sentence, so the same fact stated twice is one row (UNIQUE(category,
// key)); the later statement updates its date.
func writeFact(ctx context.Context, store *db.Store, ec *llm.EmbeddingClient, u unit, f fact) (string, error) {
	sentence := strings.TrimSpace(f.Sentence)
	if f.ValidUntil != nil && *f.ValidUntil != "" && *f.ValidUntil != "null" {
		sentence += " (until " + *f.ValidUntil + ")"
	}
	sum := sha256.Sum256([]byte(strings.ToLower(sentence)))
	key := "fact:" + hex.EncodeToString(sum[:8])
	at := u.at.Format("2006-01-02 15:04:05")
	id := db.NewID()
	_, err := store.ExecContext(ctx,
		`INSERT INTO semantic_memory (id, category, key, value, confidence, provenance, created_at, updated_at, effective_date)
		 VALUES (?, ?, ?, ?, ?, 'asserted', ?, ?, ?)
		 ON CONFLICT(category, key) DO UPDATE SET updated_at = excluded.updated_at`,
		id, factCategory, key, sentence, factConfidence, at, at, at)
	if err != nil {
		return "", err
	}
	if err := store.QueryRowContext(ctx,
		`SELECT id FROM semantic_memory WHERE category = ? AND key = ?`, factCategory, key).Scan(&id); err != nil {
		return "", err
	}
	var have int
	if err := store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM embeddings WHERE source_table = 'semantic_memory' AND source_id = ?`, id).Scan(&have); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if have > 0 {
		return id, nil
	}
	vecs, err := ec.Embed(ctx, []string{sentence}, llm.TaskSearchDocument)
	if err != nil || len(vecs) == 0 {
		return id, fmt.Errorf("embed: %v", err)
	}
	version, ok := ec.StorableVersion(vecs[0])
	if !ok {
		return id, errors.New("embedder fell back to n-gram; vector not stored")
	}
	_, err = store.ExecContext(ctx,
		`INSERT INTO embeddings (id, source_table, source_id, content_preview, embedding_blob, dimensions, embedding_version)
		 VALUES (?, 'semantic_memory', ?, ?, ?, ?, ?)`,
		db.NewID(), id, truncate(sentence, previewRunes), db.EmbeddingToBlob(vecs[0]), len(vecs[0]), version)
	return id, err
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "factproto:", err)
	os.Exit(1)
}
