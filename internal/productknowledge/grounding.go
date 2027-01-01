package productknowledge

import (
	"context"
	"strings"
	"sync"

	"roboticus/internal/vecmath"
)

// WHY THIS EXISTS. The pack answers questions about the product, but the only consumer was the
// search_kopos_product_knowledge tool, and on the bundled 3B that tool is never reached for a
// question that does not name the product: tool pruning does not select it, and the model does not
// ask for it. continuity_benchmark_threshold_recall asks "what default quality threshold should
// count as pass for benchmark rows?". In all 15 recorded attempts across 27 runs (to 2026-10-02) no
// product-knowledge search ran, and every PASS was the model guessing "typically 0.50". The
// 2026-08-18 fix put the fact in the pack; nothing on the answer path read the pack.
//
// Replay of the recorded 15750958 request (turn 37a38163): as recorded 6/8 (all guesses, one
// "0.8"); with the passage this file selects in the prompt, 8/8, each answer stating 0.50.
//
// Lexical scores cannot decide WHEN to ground: over every soak prompt the term-frequency score of
// this question is 12, below dozens of prompts that only share words with the docs (paths, "docs",
// "roboticus"). So the lexical index proposes passages and an embedding gate decides, the pattern of
// the skills activation gate (internal/agent/skills/semantic.go).

// Embedder embeds a retrieval query and a retrieval document. The two sides are embedded with the
// asymmetric task prefixes of the shipped nomic embedder; the daemon injects the implementation so
// this package keeps no dependency on internal/llm.
type Embedder interface {
	EmbedQuery(ctx context.Context, text string) ([]float32, error)
	EmbedDocument(ctx context.Context, text string) ([]float32, error)
}

// Passage is one excerpt window of one source.
type Passage struct {
	Title string
	Path  string
	Text  string
}

// Grounding is the gate's decision for one query, recorded whether or not it grounds.
type Grounding struct {
	// Text is the grounding to put in the prompt, or "" when the gate declined.
	Text string
	// Best is the highest-scoring candidate, set whenever any candidate was scored.
	Best Passage
	// Score is Best's cosine similarity to the query.
	Score float64
	// Threshold is the bar Score was compared against.
	Threshold float64
	// Candidates is how many passages were scored.
	Candidates int
	// Reason says why the gate decided as it did, for the turn's diagnostics.
	Reason string
}

// groundingSources is how many top lexical sources contribute candidate passages.
const groundingSources = 3

// CandidatePassages returns the excerpt windows of the top lexical sources for query, best source
// first. Each window is what the excerpt renderer already selects, so a grounded passage is the
// same text the search tool would have quoted.
func (s *Service) CandidatePassages(query string) []Passage {
	if s == nil || s.index == nil {
		return nil
	}
	i := s.index
	terms := queryTerms(query)
	var out []Passage
	for _, r := range i.Search(query, groundingSources) {
		excerpt := excerptFor(i.rawFor(r.SourceID), query, terms, excerptCharBudget)
		for _, window := range strings.Split(excerpt, ellipsisLine) {
			if text := strings.TrimSpace(window); text != "" {
				out = append(out, Passage{Title: r.Title, Path: r.Path, Text: text})
			}
		}
	}
	return out
}

// Grounder decides, per query, whether one product-knowledge passage is relevant enough to put in
// front of the model. Document vectors are cached by text: the pack is static, so a passage is
// embedded at most once per process however many turns are scored against it.
type Grounder struct {
	svc       *Service
	emb       Embedder
	threshold float64

	mu      sync.Mutex
	docVecs map[string][]float32
}

// NewGrounder returns a grounder, or nil when either dependency is missing. A nil grounder grounds
// nothing; the search tool stays available.
func NewGrounder(svc *Service, emb Embedder, threshold float64) *Grounder {
	if svc == nil || emb == nil {
		return nil
	}
	return &Grounder{svc: svc, emb: emb, threshold: threshold, docVecs: map[string][]float32{}}
}

// Ground scores the query's candidate passages and returns the best one when it clears the
// threshold. Every outcome carries a Reason, because a gate whose declines are invisible cannot be
// calibrated or audited.
func (g *Grounder) Ground(ctx context.Context, query string) Grounding {
	if g == nil {
		return Grounding{Reason: "no grounder"}
	}
	out := Grounding{Threshold: g.threshold}
	query = strings.TrimSpace(query)
	if query == "" {
		out.Reason = "empty query"
		return out
	}
	cands := g.svc.CandidatePassages(query)
	if len(cands) == 0 {
		out.Reason = "no lexical candidate"
		return out
	}
	qv, err := g.emb.EmbedQuery(ctx, query)
	if err != nil || len(qv) == 0 {
		out.Reason = "query embedding failed"
		return out
	}
	best := -1.0
	for _, c := range cands {
		dv, err := g.docVector(ctx, c.Text)
		if err != nil || len(dv) == 0 {
			continue
		}
		out.Candidates++
		if sim := vecmath.CosineSimilarity(qv, dv); sim > best {
			best, out.Best = sim, c
		}
	}
	if out.Candidates == 0 {
		out.Reason = "passage embedding failed"
		return out
	}
	out.Score = best
	if best < g.threshold {
		out.Reason = "best passage below threshold"
		return out
	}
	out.Reason = "best passage at or above threshold"
	out.Text = "[Source-backed Roboticus documentation, " + out.Best.Path + "]\n" + out.Best.Text +
		"\nUse this as authority for what it states. Live state still requires runtime evidence."
	return out
}

func (g *Grounder) docVector(ctx context.Context, text string) ([]float32, error) {
	g.mu.Lock()
	v, ok := g.docVecs[text]
	g.mu.Unlock()
	if ok {
		return v, nil
	}
	v, err := g.emb.EmbedDocument(ctx, text)
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	g.docVecs[text] = v
	g.mu.Unlock()
	return v, nil
}

// GroundingSimilarityThreshold is the cosine similarity a passage needs to ground a turn.
//
// MEASURED 2026-10-03 on the bundled nomic embedder (TestProductKnowledgeGroundingCalibrationSoak):
// the benchmark pass-floor questions score 0.845 and 0.862. Over the 82 other agent-behavior soak
// prompts the maximum is 0.794 (a cron creation request against the Scheduler page), then 0.735;
// over the 42 adversarial probes the maximum is 0.716. 0.82 grounds only near-exact matches. Recall
// is deliberately low: a product question that scores below the bar still has the search tool,
// while documentation pushed into a turn that did not ask for it changes that turn's answer.
const GroundingSimilarityThreshold = 0.82
