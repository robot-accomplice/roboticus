package pipeline

import (
	"context"
	"strings"

	"roboticus/internal/llm"
)

// affirmationExemplars define a generic "keep going / yes do it" confirmation —
// a continuation signal that carries no topic of its own. They protect bare
// confirmations from being mistaken for a topic shift: such messages are
// semantically far from ANY task subject (including the pending one), so a naive
// message-vs-subject similarity would wrongly displace them. Keep these free of
// any task wording so the centroid captures the speech act, not a domain.
var affirmationExemplars = []string{
	"yes please do that",
	"go ahead",
	"sounds good, continue",
	"ok do it",
	"please proceed",
	"yes continue",
	"that works, keep going",
	"sure, go for it",
	"fine, carry on",
	"yep, do that",
}

// PendingActionAffirmationFloor is the minimum affirmation margin (cos to the
// affirmation centroid minus cos to neutral) for a short message to count as a
// generic confirmation rather than a topic-bearing message. At or above it, the
// message resumes the pending action regardless of subject similarity.
//
// PendingActionDivergenceMargin is how far BELOW neutral a non-affirmation
// message's similarity to the pending subject must fall before it is treated as
// a confident topic shift.
//
// Both are conservative and calibrated against the real nomic embedder by
// TestPendingActionTopicDivergenceSoak (the n-gram floor never displaces — see
// IsFallbackEmbedding). The floor is deliberately slightly negative: contentless
// confirmations ("sounds good") embed FAR from everything, landing near zero
// affirmation margin and very negative subject margin — indistinguishable from a
// shift by subject similarity alone — so the floor must sit just below them
// (observed affirmations >= -0.008, observed shifts <= -0.031). The remaining
// error mode is a SAFE false-negative (an affirmation-phrased shift like "let's
// do X instead" is protected and merely resumes as before), never a dropped
// continuation. Recalibrate on a larger held-out corpus; bias any adjustment
// toward protecting continuations (lower floor) over catching every shift.
const (
	PendingActionAffirmationFloor = -0.02
	PendingActionDivergenceMargin = 0.04
)

// pendingActionTopicDivergesFn builds the divergence checker the short-followup
// stage injects into contextualizeShortFollowup. Returns nil when no semantic
// classifier is available, so the gate fails safe to the original resume path.
func (p *Pipeline) pendingActionTopicDivergesFn(ctx context.Context) func(content, pendingSubject string) bool {
	if p == nil || p.guardSemantic == nil {
		return nil
	}
	return func(content, pendingSubject string) bool {
		return p.guardSemantic.PendingActionTopicDiverges(ctx, content, pendingSubject)
	}
}

// PendingActionTopicDiverges reports whether a short follow-up message has
// shifted topic away from the pending action's subject. It fails safe: a nil
// classifier, missing embedder, blank inputs, any embedding error, or a missing
// baseline all return false (do not displace), so the worst case is the prior
// over-persistence, never a wrongly dropped continuation.
//
// Decision (margin-based to cancel the embedder's high baseline cosine):
//  1. If the message reads as a generic confirmation (affirmation margin >=
//     PendingActionAffirmationFloor) it is a continuation — never displace.
//  2. Otherwise the message carries its own content; displace only when it is
//     confidently unrelated to the pending subject (related margin <=
//     -PendingActionDivergenceMargin).
func (c *GuardSemanticClassifier) PendingActionTopicDiverges(ctx context.Context, message, pendingSubject string) bool {
	if c == nil || c.ec == nil {
		return false
	}
	message = strings.TrimSpace(message)
	pendingSubject = strings.TrimSpace(pendingSubject)
	if message == "" || pendingSubject == "" {
		return false
	}

	c.ensureCentroids(ctx)
	if c.neutral == nil || c.affirmation == nil {
		return false
	}

	messageVec, err := c.ec.EmbedSingle(ctx, message, llm.TaskClassification)
	if err != nil || len(messageVec) == 0 {
		return false
	}
	subjectVec, err := c.ec.EmbedSingle(ctx, pendingSubject, llm.TaskClassification)
	if err != nil || len(subjectVec) == 0 {
		return false
	}
	// Stay inert on the n-gram floor (configured fallback OR a configured
	// provider that silently fell back at runtime). n-gram cannot separate
	// topics, so any divergence verdict from it is noise that would spuriously
	// displace genuine continuations.
	if c.ec.UsesFallback() || c.ec.IsFallbackEmbedding(messageVec) || c.ec.IsFallbackEmbedding(subjectVec) {
		return false
	}

	neutralSim := llm.CosineSimilarity(messageVec, c.neutral)
	affirmationMargin := llm.CosineSimilarity(messageVec, c.affirmation) - neutralSim
	if affirmationMargin >= PendingActionAffirmationFloor {
		return false // a generic confirmation — resume the pending action
	}
	relatedMargin := llm.CosineSimilarity(messageVec, subjectVec) - neutralSim
	return relatedMargin <= -PendingActionDivergenceMargin
}
