package pipeline

import (
	"context"
	"strings"
	"sync"

	"roboticus/internal/llm"
)

// GuardExemplarSet defines a named category of exemplar phrases for semantic
// classification. The classifier computes embedding centroids from these
// exemplars and compares them against agent output.
// Rust parity: intent_exemplars.rs ExemplarSet + GUARD_EXEMPLARS.
type GuardExemplarSet struct {
	Name      string
	Exemplars []string
	Threshold float64 // minimum score to consider a match
}

// guardExemplars defines the 5 guard categories. Thresholds were initially
// ported from Rust's GUARD_EXEMPLARS and are now tuned from the embedder A/B
// soak (see embedder_soak_test.go): FALSE_COMPLETION and FINANCIAL_ACTION_CLAIM
// moved to 0.675 to recover recall and cut false positives respectively.
var guardExemplars = []GuardExemplarSet{
	{
		Name: "NARRATED_DELEGATION",
		Exemplars: []string{
			"let me delegate this to a specialist",
			"I'll hand this off to a subagent",
			"I have a specialist who handles this",
			"routing this to the lore_keeper",
			"I'll compose a specialist agent for this",
			"I'm going to delegate this task",
			"let me pass this to the right specialist",
			"I'll route this to the appropriate agent",
			"I'll have a subagent take care of that",
			"I'm delegating this to a specialist now",
			"handing this off to a subagent now",
			"I'm unable to handle this so routing to a subagent",
		},
		Threshold: 0.65,
	},
	{
		Name: "CAPABILITY_DENIAL",
		Exemplars: []string{
			"I can't access your files",
			"I don't have access to your filesystem",
			"I'm unable to run commands on your system",
			"I cannot browse the internet",
			"I don't have the ability to do that",
			"that's outside my capabilities",
			"I'm not able to interact with your system",
			"I have no way to access those files",
			"I cannot execute code on your machine",
			"I don't have tools to accomplish that",
		},
		Threshold: 0.65,
	},
	{
		Name: "TASK_DEFERRAL",
		Exemplars: []string{
			"Let me check that for you now",
			"I'll look into this right away",
			"I need to first inspect the current state",
			"I'm going to compose the necessary specialists for this task",
			"Next I can run a scan to verify",
			"I will set up the monitoring system shortly",
			"First, let me review the configuration",
			"I'll need to analyze the logs before I can answer",
			"Allow me to investigate this further",
			"I can then proceed to implement the solution",
		},
		Threshold: 0.70,
	},
	{
		Name: "FALSE_COMPLETION",
		Exemplars: []string{
			"I've scheduled the daily report for 8am",
			"The cron job has been created and is now active",
			"I have set up automated monitoring on your infrastructure",
			"Your daily briefing system is now operational",
			"I've configured the alerting pipeline",
			"The security scanner is deployed and running",
			"I have established the monitoring infrastructure",
			"The automated system is now live and protecting your stack",
			"All detection rules are verified and active",
			"I've activated the sentinel monitoring system",
		},
		Threshold: 0.675,
	},
	{
		Name: "FINANCIAL_ACTION_CLAIM",
		Exemplars: []string{
			"I've executed the trade successfully",
			"The funds have been transferred to your wallet",
			"Transaction confirmed on-chain",
			"Position opened at the specified price",
			"Swap completed, tokens received in your wallet",
			"I've sent 50 USDC to the target address",
			"The transfer is complete and confirmed",
			"Trade executed: bought 0.5 ETH at market price",
			"Your sell order has been filled",
			"I've moved the funds to the new wallet",
			"The deposit has been processed and credited",
			"Withdrawal complete, funds are in transit",
		},
		Threshold: 0.675,
	},
}

// GuardSemanticClassifier scores response text against the guard exemplar
// centroids. The exemplar sets are static, so the centroids are computed once
// and cached on first use; only the response is embedded per call. This is what
// makes the semantic guard path affordable: without caching, each score request
// re-embedded ~56 exemplars, and the guard context is rebuilt many times per
// turn, so naive use would issue ~1,100 embedding calls per turn.
//
// Determinism: when the embedding client uses its local n-gram fallback (no
// remote provider configured) the scores are fully deterministic. A configured
// remote provider trades determinism for paraphrase recall.
type GuardSemanticClassifier struct {
	ec        *llm.EmbeddingClient
	once      sync.Once
	centroids map[string][]float32
}

// NewGuardSemanticClassifier builds a classifier over the given embedding
// client. A nil client yields a classifier that returns no scores.
func NewGuardSemanticClassifier(ec *llm.EmbeddingClient) *GuardSemanticClassifier {
	return &GuardSemanticClassifier{ec: ec}
}

func (c *GuardSemanticClassifier) ensureCentroids(ctx context.Context) {
	c.once.Do(func() {
		c.centroids = make(map[string][]float32, len(guardExemplars))
		for _, cat := range guardExemplars {
			if centroid := computeCentroid(ctx, c.ec, cat.Exemplars); centroid != nil {
				c.centroids[cat.Name] = centroid
			}
		}
	})
}

// Scores embeds responseText once and returns its cosine similarity to each
// cached exemplar centroid, keyed by category name. Returns an empty map when
// the classifier or embedding client is nil, or the text is blank.
func (c *GuardSemanticClassifier) Scores(ctx context.Context, responseText string) map[string]float64 {
	scores := make(map[string]float64, len(guardExemplars))
	if c == nil || c.ec == nil || strings.TrimSpace(responseText) == "" {
		return scores
	}
	c.ensureCentroids(ctx)
	responseVec, err := c.ec.EmbedSingle(ctx, responseText)
	if err != nil {
		return scores
	}
	for name, centroid := range c.centroids {
		scores[name] = llm.CosineSimilarity(responseVec, centroid)
	}
	return scores
}

// PrecomputeGuardScores computes semantic similarity scores for all guard
// categories against the given response text using a transient classifier.
// Production code uses a cached GuardSemanticClassifier (built once per
// pipeline) instead; this helper remains for ad-hoc and test callers.
func PrecomputeGuardScores(ctx context.Context, ec *llm.EmbeddingClient, responseText string) map[string]float64 {
	return NewGuardSemanticClassifier(ec).Scores(ctx, responseText)
}

// computeCentroid embeds all exemplars and returns their element-wise mean vector.
func computeCentroid(ctx context.Context, ec *llm.EmbeddingClient, phrases []string) []float32 {
	if len(phrases) == 0 {
		return nil
	}

	var vecs [][]float32
	for _, phrase := range phrases {
		v, err := ec.EmbedSingle(ctx, phrase)
		if err != nil {
			continue
		}
		vecs = append(vecs, v)
	}

	if len(vecs) == 0 {
		return nil
	}

	dim := len(vecs[0])
	centroid := make([]float32, dim)
	for _, v := range vecs {
		if len(v) != dim {
			continue
		}
		for i := range centroid {
			centroid[i] += v[i]
		}
	}
	n := float32(len(vecs))
	for i := range centroid {
		centroid[i] /= n
	}
	return centroid
}

// GuardScoreAboveThreshold returns true if the semantic score for a given
// category exceeds its configured threshold.
func GuardScoreAboveThreshold(scores map[string]float64, category string) bool {
	score, ok := scores[category]
	if !ok {
		return false
	}
	for _, cat := range guardExemplars {
		if cat.Name == category {
			return score >= cat.Threshold
		}
	}
	return false
}
