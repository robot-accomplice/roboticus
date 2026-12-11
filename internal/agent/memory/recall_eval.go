package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// WHY. The dreaming plan judges memory work by a learning curve: does the agent recall more of
// what it was told, week over week (docs/design/dreaming-plan.md, phase 0). A recall evaluation
// asks retrieval a set of questions whose answers the principal stated earlier, and counts how
// many answers reach the memory band. Retrieval only reads, so it can run against a live store.

// RecallCase is one question and the text that shows its answer reached the band. Any one of
// Expect is enough; the match ignores case.
//
// Outranks holds stale values: an older value the answer replaced, or a record whose validity
// ended. Record age is part of pertinence (docs/decisions/2026-12-09-memory-search.md), so when
// the band shows a stale value before the answer, the case is a miss.
type RecallCase struct {
	ID       string   `json:"id"`
	Query    string   `json:"query"`
	Expect   []string `json:"expect"`
	Outranks []string `json:"outranks,omitempty"`
}

// RecallResult is the outcome of one case. Tier is the tier of the first band item that holds
// the answer, when the item preview shows it.
type RecallResult struct {
	ID     string `json:"id"`
	Hit    bool   `json:"hit"`
	Tier   string `json:"tier,omitempty"`
	Tokens int    `json:"band_tokens"`
	// AnswerTokens are the band tokens of items that hold an expected value: the useful share of
	// the band. 0 for a miss.
	AnswerTokens int `json:"answer_tokens"`
	// Micros is the retrieval time of the case, the latency criterion of the bake-off.
	Micros int64 `json:"retrieval_us"`
	// EmbedFailed is true when the query embedding failed and retrieval fell back without it.
	EmbedFailed bool `json:"embed_failed,omitempty"`
	// Expansion is the model call of a query-expansion candidate (C7): its terms and its load on the
	// model server. Nil for candidates that call no model.
	Expansion *QueryExpansion `json:"expansion,omitempty"`
	// VectorBackend is the store that answered the vector leg (C3, C4); nil when none ran.
	VectorBackend *VectorBackend `json:"vector_backend,omitempty"`
	// Outranked is the stale value the band showed before the answer, when it did.
	Outranked string `json:"outranked_by,omitempty"`
	// Band is the memory text retrieval returned, when the run asked for it (WithRecallBand): the
	// evidence to find why a case missed.
	Band string `json:"band,omitempty"`
}

// RecallScore is one point on the learning curve. Leg is the search candidate that produced it
// (RetrievalConfig.Search), so the bake-off can tell its runs apart on one curve.
type RecallScore struct {
	At        time.Time `json:"at"`
	Leg       string    `json:"leg"`
	Embedder  string    `json:"embedder"` // query embedder version; "" = none
	Cases     int       `json:"cases"`
	Hits      int       `json:"hits"`
	Recall    float64   `json:"recall"`
	Budget    int       `json:"budget_tokens"`
	P95Micros int64     `json:"p95_retrieval_us"`
	// Precision is the share of all band tokens, over all cases, spent on items that answer: the
	// bake-off precision criterion. The rest of the band is context the model reads for nothing.
	Precision float64        `json:"precision"`
	Results   []RecallResult `json:"results"`
}

// LoadRecallCases reads a JSON array of cases.
func LoadRecallCases(path string) ([]RecallCase, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cases []RecallCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		return nil, fmt.Errorf("recall cases %s: %w", path, err)
	}
	return cases, nil
}

// EvaluateRecall runs each case through the same retrieval a turn uses, with the given budget.
// RecallRetriever is the retrieval a turn calls (pipeline.MemoryRetriever has the same shape).
type RecallRetriever interface {
	Retrieve(ctx context.Context, sessionID, query string, budget int) string
}

// RecallEvalSession is the session id the evaluation asks from. It has no working memory, so the
// band holds only what a new session would get.
const RecallEvalSession = "recall-eval"

// EvaluateRecallLegs runs the cases through several retrievers, case by case: each case is asked of
// every retriever before the next case. WHY: record age is a sliding score over elapsed seconds,
// so a row near the edge of the band can drop out between runs minutes apart (2026-12-09: one live
// case flipped between two runs of the same build). Asked within milliseconds, every candidate
// sees the same ages. It returns one score per retriever, in order.
func EvaluateRecallLegs(ctx context.Context, mrs []RecallRetriever, sessionID string, cases []RecallCase, budget int) []RecallScore {
	scores := make([]RecallScore, len(mrs))
	for i, mr := range mrs {
		scores[i] = RecallScore{At: time.Now().UTC(), Cases: len(cases), Budget: budget}
		if sr, ok := mr.(interface{ SearchCandidate() SearchCandidate }); ok {
			scores[i].Leg = string(sr.SearchCandidate())
		}
		if er, ok := mr.(interface{ EmbeddingVersion() string }); ok {
			scores[i].Embedder = er.EmbeddingVersion()
		}
	}
	for _, c := range cases {
		for i, mr := range mrs {
			tracer := &bandCapture{}
			start := time.Now()
			band := mr.Retrieve(WithRetrievalTracer(ctx, tracer), sessionID, c.Query, budget)
			res := scoreRecallCase(c, strings.ToLower(band), tracer.band)
			if keepsRecallBand(ctx) {
				res.Band = band
			}
			res.Micros = time.Since(start).Microseconds()
			res.EmbedFailed = tracer.embedFailed
			res.Expansion = tracer.expansion
			res.VectorBackend = tracer.vector
			if res.Hit {
				scores[i].Hits++
			}
			scores[i].Results = append(scores[i].Results, res)
		}
	}
	for i := range scores {
		if scores[i].Cases > 0 {
			scores[i].Recall = float64(scores[i].Hits) / float64(scores[i].Cases)
			scores[i].P95Micros = p95Micros(scores[i].Results)
			scores[i].Precision = bandPrecision(scores[i].Results)
		}
	}
	return scores
}

// scoreRecallCase finds the earliest answer in the band text, then checks that no stale value
// comes before it.
func scoreRecallCase(c RecallCase, text string, band RetrievalBand) RecallResult {
	res := RecallResult{ID: c.ID, Tokens: band.Tokens}
	answerAt, answer := -1, ""
	for _, want := range c.Expect {
		w := strings.ToLower(want)
		if w == "" {
			continue
		}
		if i := strings.Index(text, w); i >= 0 && (answerAt < 0 || i < answerAt) {
			answerAt, answer = i, w
		}
	}
	if answerAt < 0 {
		return res
	}
	for _, stale := range c.Outranks {
		s := strings.ToLower(stale)
		if i := strings.Index(text, s); s != "" && i >= 0 && i < answerAt {
			res.Outranked = stale
			return res
		}
	}
	res.Hit = true
	for _, it := range band.Items {
		item := strings.ToLower(it.text)
		if res.Tier == "" && strings.Contains(item, answer) {
			res.Tier = it.Tier
		}
		for _, want := range c.Expect {
			if w := strings.ToLower(want); w != "" && strings.Contains(item, w) {
				res.AnswerTokens += it.Tokens
				break
			}
		}
	}
	return res
}

// bandCapture keeps the band annotation and the query-embedding failure, and drops the others.
type bandCapture struct {
	band        RetrievalBand
	embedFailed bool
	expansion   *QueryExpansion
	vector      *VectorBackend
}

func (b *bandCapture) Annotate(key string, value any) {
	if key == "retrieval.query_embed_failed" {
		b.embedFailed = true
	}
	if exp, ok := value.(QueryExpansion); ok && key == QueryExpansionKey {
		b.expansion = &exp
	}
	if vb, ok := value.(VectorBackend); ok && key == VectorBackendKey {
		b.vector = &vb
	}
	if band, ok := value.(RetrievalBand); ok && key == RetrievalBandKey {
		b.band = band
	}
}

// p95Micros is the nearest-rank 95th percentile of the case retrieval times.
func p95Micros(results []RecallResult) int64 {
	us := make([]int64, len(results))
	for i, r := range results {
		us[i] = r.Micros
	}
	sort.Slice(us, func(i, j int) bool { return us[i] < us[j] })
	return us[(len(us)*95+99)/100-1]
}

// bandPrecision is the answering share of all band tokens across the cases.
func bandPrecision(results []RecallResult) float64 {
	var answer, total int
	for _, r := range results {
		answer += r.AnswerTokens
		total += r.Tokens
	}
	if total == 0 {
		return 0
	}
	return float64(answer) / float64(total)
}

type recallBandKey struct{}

// WithRecallBand makes EvaluateRecallLegs keep the memory text of each case in its result.
func WithRecallBand(ctx context.Context) context.Context {
	return context.WithValue(ctx, recallBandKey{}, true)
}

func keepsRecallBand(ctx context.Context) bool {
	v, _ := ctx.Value(recallBandKey{}).(bool)
	return v
}
