package memory

import (
	"context"
	"strings"
	"time"

	"roboticus/internal/llm"
)

// C7 of the memory search bake-off (docs/decisions/2026-12-09-memory-search.md): a model rewrites
// the question into keywords and aliases before the keyword search, so "where are we on holiday"
// also searches "trip, hotel, travel". It costs one model call per retrieval, which the bake-off
// measures as model server load (QueryExpansion: wall time and tokens, on the trace).

// queryExpansionTimeout bounds the model call. A retrieval without expansion still runs (the C2
// keyword leg on the question alone), so a slow model costs recall, never the turn.
const queryExpansionTimeout = 8 * time.Second

// queryExpansionMaxTerms bounds the terms taken from the model's answer, so a rambling answer
// cannot turn the any-term keyword query into a match on everything.
const queryExpansionMaxTerms = 12

// QueryExpansion is what the expansion stage did for one retrieval, annotated on the trace as
// retrieval.query_expansion.
type QueryExpansion struct {
	Terms        []string `json:"terms"`
	Model        string   `json:"model,omitempty"`
	Micros       int64    `json:"model_us"`
	InputTokens  int      `json:"input_tokens"`
	OutputTokens int      `json:"output_tokens"`
	Status       string   `json:"status"` // succeeded, no_completer, provider_error, empty
}

// QueryExpansionKey is the trace key of the expansion record.
const QueryExpansionKey = "retrieval.query_expansion"

type queryExpansionKey struct{}

// expandQuery asks the model for the question's search terms and returns them on the context.
func (mr *Retriever) expandQuery(ctx context.Context, query string) context.Context {
	exp := QueryExpansion{Status: "no_completer"}
	defer func() {
		if tracer := retrievalTracerFromContext(ctx); tracer != nil {
			tracer.Annotate(QueryExpansionKey, exp)
		}
	}()
	if mr.completer == nil {
		return ctx
	}
	req := &llm.Request{
		Messages: []llm.Message{
			{Role: "system", Content: "You turn a question into search keywords for a personal memory store. Output one line of comma-separated words only."},
			{Role: "user", Content: "Question: " + query + "\n\nList up to 12 single words that a stored note answering this question would likely contain: the question's own key words, their synonyms and aliases, and the kind of fact asked for (for example a place, a person, a time). No explanations."},
		},
		MaxTokens:      80,
		NoReasoning:    true,
		Temperature:    ptrFloat(llm.DeterministicTemperature),
		NoEscalate:     true,
		AgentRole:      "subagent",
		TurnWeight:     "light",
		TaskIntent:     "question",
		TaskComplexity: "simple",
		IntentClass:    "question",
	}
	llmCtx, cancel := context.WithTimeout(ctx, queryExpansionTimeout)
	defer cancel()
	start := time.Now()
	// APPROVED OFF-PIPELINE LLM CALLER: an optional retrieval-quality stage (bake-off candidate
	// C7) that rewrites the question into search terms. It produces no agent output and runs
	// off the behavioral guard chain. See the off-pipeline LLM caller registry in ARCHITECTURE.md.
	resp, err := mr.completer.Complete(llmCtx, req)
	exp.Micros = time.Since(start).Microseconds()
	if err != nil || resp == nil {
		exp.Status = "provider_error"
		return ctx
	}
	exp.Model = resp.Model
	exp.InputTokens, exp.OutputTokens = resp.Usage.InputTokens, resp.Usage.OutputTokens
	exp.Terms = parseExpansionTerms(resp.Content)
	if len(exp.Terms) == 0 {
		exp.Status = "empty"
		return ctx
	}
	exp.Status = "succeeded"
	return context.WithValue(ctx, queryExpansionKey{}, exp.Terms)
}

// parseExpansionTerms takes the words of the model's answer, split on commas and new lines.
func parseExpansionTerms(content string) []string {
	var terms []string
	for _, part := range strings.FieldsFunc(content, func(r rune) bool { return r == ',' || r == '\n' || r == ';' }) {
		part = strings.Trim(strings.TrimSpace(part), "-*.\"'0123456789) ")
		if part != "" {
			terms = append(terms, part)
		}
		if len(terms) == queryExpansionMaxTerms {
			break
		}
	}
	return terms
}

// expandedQueryText is the question with the expansion terms of this retrieval, if any.
func expandedQueryText(ctx context.Context, query string) string {
	terms, _ := ctx.Value(queryExpansionKey{}).([]string)
	if len(terms) == 0 {
		return query
	}
	return query + " " + strings.Join(terms, " ")
}
