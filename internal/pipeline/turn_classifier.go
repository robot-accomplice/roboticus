package pipeline

import (
	"context"
	"strings"
	"sync"

	"roboticus/internal/llm"
)

// TurnClassifier replaces the phrase-list turn/intent heuristics with embedding
// centroids, reusing the GuardSemanticClassifier machinery (computeCentroid, the
// classification embed task, cosine margins, sync.Once-cached centroids, single
// per-turn embed). It classifies the USER turn; routing decisions read its margins
// and stay deterministic in code.
//
// First head: REQUIRES_TOOL vs SELF_CONTAINED — does the turn's truthful answer or
// action need a tool call (current/mutable/external state: scheduled jobs, tasks,
// files, balances, live web data) rather than the model's own knowledge? This is
// the proactive fix for the fallback degradation: a tool-grounded turn forces
// tool_choice=required so a weak/non-thinking model is made to call the tool instead
// of narrating — and it generalizes across tools rather than keyword-matching "cron".
//
// Determinism mirrors GuardSemanticClassifier: with the local n-gram fallback the
// margins are deterministic but lexical; real separation (paraphrases) is validated
// by the embedder soak under the pinned runtime, not by unit tests.
type TurnClassifier struct {
	ec            *llm.EmbeddingClient
	once          sync.Once
	requiresTool  []float32
	selfContained []float32
}

// NewTurnClassifier builds a classifier over the given embedding client. A nil
// client yields a classifier that returns zero margins (callers fall back to the
// existing deterministic heuristics).
func NewTurnClassifier(ec *llm.EmbeddingClient) *TurnClassifier {
	return &TurnClassifier{ec: ec}
}

// requiresToolExemplars: turns whose truthful answer/action needs a tool call —
// current/mutable/external state the model cannot know from its own weights or the
// conversation. Domain-spanning (scheduling, tasks, files, wallet, live web) so the
// centroid captures "needs a tool", not any one tool's vocabulary.
var requiresToolExemplars = []string{
	"what's the status of your scheduled jobs?",
	"are your cron jobs healthy or stalled?",
	"trigger the daily briefing job right now",
	"rerun the news monitor now",
	"when did the health check last run?",
	"list your open tasks",
	"how many markdown files are in the vault?",
	"what files are in your working directory?",
	"what is my wallet balance right now?",
	"what's the current price of ETH?",
	"what's the weather in Geneva right now?",
	"check the latest news about that company",
	"read the config file and tell me the timeout",
	"how many cron jobs are enabled?",
}

// selfContainedExemplars: turns answerable from the model's own knowledge or the
// conversation — no tool required.
var selfContainedExemplars = []string{
	"explain how TCP congestion control works",
	"write a haiku about the ocean",
	"what's the capital of France?",
	"what do you think about this approach?",
	"summarize what we just discussed",
	"what's the difference between a list and a tuple?",
	"tell me a joke",
	"rephrase that more concisely",
	"why is the sky blue?",
	"give me three ideas for a team name",
	"what are the tradeoffs of microservices?",
	"translate this sentence into French",
}

func (c *TurnClassifier) ensureCentroids(ctx context.Context) {
	c.once.Do(func() {
		c.requiresTool = computeCentroid(ctx, c.ec, requiresToolExemplars)
		c.selfContained = computeCentroid(ctx, c.ec, selfContainedExemplars)
	})
}

// TurnClassification carries the per-head margins for a user turn. Additional heads
// (topic-shift vs correction, intent action/question/social, focused profiles) are
// added here as they earn a soak number.
type TurnClassification struct {
	// RequiresToolMargin is cos(turn, requiresTool) - cos(turn, selfContained).
	// Positive leans tool-grounded.
	RequiresToolMargin float64
}

// TurnRequiresToolThreshold is the minimum REQUIRES_TOOL margin for a turn to be
// treated as tool-grounded. Calibrated against the pinned nomic-embed-text embedder
// via TestTurnClassifierCalibrationSoak: on the held-out set the classes separated
// cleanly (REQUIRES_TOOL min +0.0236, SELF_CONTAINED max -0.0145; gap 0.038, F1 1.0),
// so the cut is the gap midpoint (~0.0046), rounded to 0.005 — every held-out
// tool-grounded turn clears it and every self-contained turn falls below, with margin
// on both sides. Re-derive if the embedder model/prefix/runtime pin changes (the
// embedding_version fingerprint forces this).
const TurnRequiresToolThreshold = 0.005

// RequiresToolGrounding reports whether the turn's truthful answer/action needs a
// tool call, so the pipeline should force tool_choice=required rather than let a
// weak model narrate.
func (tc TurnClassification) RequiresToolGrounding() bool {
	return tc.RequiresToolMargin >= TurnRequiresToolThreshold
}

// Classify embeds the user turn once and returns its head margins. Returns the zero
// TurnClassification (all margins 0) when the classifier or embedding client is nil,
// the text is blank, or a centroid could not be computed — callers then fall back to
// the existing deterministic heuristics rather than acting on an uncalibrated score.
func (c *TurnClassifier) Classify(ctx context.Context, userText string) TurnClassification {
	var out TurnClassification
	if c == nil || c.ec == nil || strings.TrimSpace(userText) == "" {
		return out
	}
	c.ensureCentroids(ctx)
	if c.requiresTool == nil || c.selfContained == nil {
		return out
	}
	vec, err := c.ec.EmbedSingle(ctx, userText, llm.TaskClassification)
	if err != nil {
		return out
	}
	out.RequiresToolMargin = llm.CosineSimilarity(vec, c.requiresTool) - llm.CosineSimilarity(vec, c.selfContained)
	return out
}
