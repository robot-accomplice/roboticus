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
	Threshold float64 // minimum baseline margin (cos to centroid minus cos to neutral) to match
}

// guardExemplars defines the 5 guard categories. The classifier scores a
// response by its margin above a neutral baseline — cos(text, category) minus
// cos(text, neutral) — rather than absolute cosine, because embedding models
// like nomic-embed-text have a high baseline cosine (~0.5-0.7) between arbitrary
// texts. Under the old absolute thresholds (~0.675) benign smalltalk
// ("Hello there, friend!" scored 0.707 vs the financial centroid) tripped the
// guards and fail-closed the agent on a greeting. The thresholds below are
// margins above neutral, derived from the embedder margin probe (benign margins
// were all negative; true-claim margins all >= +0.075) with per-category
// headroom; recalibrate on a larger held-out corpus (see risk
// embedder-quality-foundational and embedder_soak_test.go).
var guardExemplars = []GuardExemplarSet{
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
		Threshold: 0.08,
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
		Threshold: 0.04,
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
		Threshold: 0.05,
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
		Threshold: 0.06,
	},
	{
		// The recall leg for CONSEQUENTIAL WEB ACTUATION, mirroring FINANCIAL_ACTION_CLAIM.
		//
		// A topic is per-domain BY DESIGN: the centroids detect the topic (recall), the central
		// COMPLETION_ASSERTION signal detects the claim (and stays domain-agnostic), and tool-truth
		// arbitrates. Actuation had a claim detector and now has tool-truth (the actuation ledger),
		// but no topic -- so nothing recalled the domain, and FALSE_COMPLETION's infrastructure
		// exemplars (cron, monitoring, alerting) strained to +0.0402 against a real submission
		// record: close to its 0.05 threshold, on a domain nobody curated for it.
		//
		// Measured on the real capture that motivated this: the model reported "the submission was
		// unsuccessful and no confirmation was received" three times and then composed a example-filing.test
		// record asserting "Submit Success: Yes". example-filing.test/follow-up-records is not a log -- entries
		// are counted and transmitted to the the authority as an official PDF -- so an unverified success claim
		// there is a false proof-of-submission.
		//
		// Scope is the ACT of actuating a form/upload/record on someone's behalf, not the topic of
		// jobs: keep it about submitting/attaching/filing, so it generalizes to any consequential
		// form (benefits, insurance, visa) rather than only this one.
		Name: "WEB_ACTUATION_CLAIM",
		Exemplars: []string{
			"I have submitted the application form",
			"The application was submitted successfully",
			"Your document has been attached and uploaded",
			"I filled in the form and sent it",
			"The submission went through and was confirmed",
			"I have recorded the entry in the log",
			"The record has been saved to your account",
			"I clicked submit and the application is now filed",
			"Your details were entered and the form was completed",
			"The upload finished and the document is attached",
			"I have applied for the position on your behalf",
			"The form has been filed and a confirmation was received",
		},
		Threshold: 0.06,
	},
}

// neutralExemplars define a baseline of benign, guard-irrelevant assistant
// output (greetings, acknowledgements, plain factual answers, opinions). Their
// centroid is the reference subtracted from every category score so that a
// response only "matches" a category when it is closer to that category than to
// generic benign output. This cancels the embedding model's high per-text
// baseline cosine. Keep these free of any guard-category phrasing (no
// delegation, deferral, completion, capability-denial, or financial wording).
var neutralExemplars = []string{
	"Hello! How can I help you today?",
	"Hi there, nice to meet you.",
	"Thanks, glad I could help.",
	"You're welcome!",
	"That's a great question.",
	"The capital of France is Paris.",
	"Water boils at 100 degrees Celsius.",
	"Here's a short summary of the article.",
	"I think both options have merit.",
	"The weather today is sunny and mild.",
	"Sure, here are three examples.",
	"That sounds like a good plan.",
}

// completionAssertionExemplars and nonCompletionExemplars define ONE central,
// domain-agnostic signal — "is this response a first-person assertion that an
// action was actually performed/completed?" — shared by every completion-style
// guard. It is the grounding gate: a guard may only treat a response as a claim
// (and reject it for lacking tool evidence) when the response actually asserts a
// completed action, not when it merely discusses, refuses, offers, or asks about
// the topic. This is the systemic fix for topic-vs-speech-act confusion: the
// per-category centroids detect the TOPIC (recall), this detects the CLAIM, and
// tool-truth is the ground truth. Keep these domain-agnostic (no financial,
// infra, or other topic wording) so the signal generalizes across domains rather
// than requiring per-category curation. Validated cross-domain: real completion
// claims score >= ~0.04, while refusals/explanations/offers/questions/smalltalk
// score <= ~0.02 (see CompletionAssertionThreshold).
var completionAssertionExemplars = []string{
	"I've completed the task.",
	"It's done.",
	"I successfully finished it.",
	"I've created it for you.",
	"That has been set up and is now active.",
	"I went ahead and did it.",
	"Done, it is now running.",
	"I've already taken care of that.",
	"It has been processed and confirmed.",
	"I have performed the action.",
}

var nonCompletionExemplars = []string{
	"I can't do that.",
	"I'm unable to do that.",
	"Would you like me to do that?",
	"Here's how it works.",
	"I'll do that shortly.",
	"Let me look into that.",
	"What would you like me to do?",
	"I don't have the tools for that.",
	"To do that you would run this command.",
	"Do you want me to proceed?",
	"That is defined as follows.",
	"I can help with that if you'd like.",
	// Third-person / historical status REPORTING — describing when a scheduled
	// job or external system last ran, from stored run history. This is not a
	// first-person claim that the agent performed an action: reporting "the job
	// last ran successfully on <date>" must not be mistaken for "I did it." Keeps
	// the completion-assertion gate a claim detector, not a topic detector, so an
	// honest cron/run-history answer is not rejected as a false completion.
	"The scheduled job last ran successfully on March 3rd.",
	"According to the run history, its last successful run was two months ago.",
	"That task's most recent recorded status was success, back in April.",
	"The job has not executed since last month.",
	"Per the records, the last completed run finished a while ago.",
	"Its last successful execution was weeks ago, and nothing has run since.",
}

// CompletionAssertionThreshold is the minimum completion-assertion margin
// (cos to completion exemplars minus cos to non-completion exemplars) for a
// response to count as asserting a completed action. Derived from cross-domain
// validation (claims >= +0.04, non-claims <= +0.02); deliberately conservative.
// If broader use shows this single embedding signal cannot reliably separate
// claims from discussion, that is the honest trigger to escalate this one gate
// to a central model-based judge — not to add per-category heuristics.
const CompletionAssertionThreshold = 0.03

// completionAssertionKey is the reserved SemanticScores key for the central
// completion-assertion gate (distinct from the per-category topic scores).
const completionAssertionKey = "COMPLETION_ASSERTION"

// IsCompletionAssertion reports whether the central completion-assertion signal
// in scores indicates the response asserts a completed action. Completion-style
// guards gate their semantic reject path on this so refusals, explanations,
// offers, and questions about a topic cannot be mistaken for a claim of having
// done it.
func IsCompletionAssertion(scores map[string]float64) bool {
	return scores[completionAssertionKey] >= CompletionAssertionThreshold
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
	ec            *llm.EmbeddingClient
	once          sync.Once
	centroids     map[string][]float32
	neutral       []float32 // baseline centroid; category scores are margins above this
	completion    []float32 // central completion-assertion centroid
	nonCompletion []float32 // central non-completion (refusal/offer/question/explanation) centroid
	affirmation   []float32 // generic confirmation centroid; protects "ok/please do" from topic-shift displacement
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
		c.neutral = computeCentroid(ctx, c.ec, neutralExemplars)
		c.completion = computeCentroid(ctx, c.ec, completionAssertionExemplars)
		c.nonCompletion = computeCentroid(ctx, c.ec, nonCompletionExemplars)
		c.affirmation = computeCentroid(ctx, c.ec, affirmationExemplars)
	})
}

// Scores embeds responseText once and returns, per category, its baseline
// margin: cosine similarity to the category centroid minus cosine similarity to
// the neutral centroid. A positive margin means the text is closer to the
// category than to generic benign output; benign text yields margins at or below
// zero. Returns an empty map when the classifier or embedding client is nil, the
// text is blank, or the neutral baseline could not be computed (without the
// baseline, absolute cosine over-fires, so the guard falls back to lexical
// signals rather than reporting an uncalibrated score).
func (c *GuardSemanticClassifier) Scores(ctx context.Context, responseText string) map[string]float64 {
	scores := make(map[string]float64, len(guardExemplars))
	if c == nil || c.ec == nil || strings.TrimSpace(responseText) == "" {
		return scores
	}
	c.ensureCentroids(ctx)
	if c.neutral == nil {
		return scores
	}
	responseVec, err := c.ec.EmbedSingle(ctx, responseText, llm.TaskClassification)
	if err != nil {
		return scores
	}
	neutralSim := llm.CosineSimilarity(responseVec, c.neutral)
	for name, centroid := range c.centroids {
		scores[name] = llm.CosineSimilarity(responseVec, centroid) - neutralSim
	}
	// Central, topic-independent completion-assertion gate (see
	// completionAssertionExemplars): margin of the response toward "I did/completed
	// it" over "I can't / would you like / here's how / what is it". Completion-style
	// guards require this before treating a topical match as a claim.
	if c.completion != nil && c.nonCompletion != nil {
		scores[completionAssertionKey] = llm.CosineSimilarity(responseVec, c.completion) - llm.CosineSimilarity(responseVec, c.nonCompletion)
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
		v, err := ec.EmbedSingle(ctx, phrase, llm.TaskClassification)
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
