// verifier_claims.go adds claim-level verification on top of the block-level
// checks in verifier.go. Where the base verifier asks broad questions such as
// "does the response acknowledge gaps or contradictions?", this file parses the
// response into individual claims, classifies their certainty, and checks each
// one against retrieved evidence and contradicted-evidence signals.
//
// Scope of the new checks:
//   - unresolved_contradicted_claim: an absolute claim echoes evidence that is
//     known to be contested, but the response does not reconcile the conflict.
//   - weak_provenance_coverage: on high-risk queries (policy, freshness,
//     contradictions, action-plan), fewer than half of the absolute claims
//     trace back to retrieved evidence or a canonical anchor.
//   - unsupported_absolute_claim: an absolute claim on a high-risk query has
//     no evidence support and no canonical anchor at all.
//
// These checks complement, not replace, the block-level checks: a response can
// pass the old checks and still fail here because it asserts specifics that
// the evidence cannot back up.

package pipeline

import (
	"strings"

	"roboticus/internal/session"
)

// ClaimCertainty classifies how strongly a claim is asserted.
type ClaimCertainty int

const (
	// CertaintyHedged includes explicit hedges ("maybe", "might", "could").
	CertaintyHedged ClaimCertainty = iota
	// CertaintyModerate is the default for assertive sentences without hedges.
	CertaintyModerate
	// CertaintyHigh marks sentences with direct "is/was/will" assertions.
	CertaintyHigh
	// CertaintyAbsolute flags universal quantifiers or unconditional language.
	CertaintyAbsolute
)

// String returns a human-readable label for logs and issue details.
func (c ClaimCertainty) String() string {
	switch c {
	case CertaintyHedged:
		return "hedged"
	case CertaintyModerate:
		return "moderate"
	case CertaintyHigh:
		return "high"
	case CertaintyAbsolute:
		return "absolute"
	default:
		return "unknown"
	}
}

// VerifiedClaim is a single sentence-level assertion extracted from a response.
type VerifiedClaim struct {
	Sentence           string
	Lower              string
	Certainty          ClaimCertainty
	HasCanonicalAnchor bool
	Keywords           []string
	// CertaintyUpgraded is true when the semantic classifier raised the
	// claim's certainty above the lexical-only default (CertaintyModerate).
	// Surfaced on the trace claim map so operators can see when the
	// embedding-backed pass added value beyond lexical markers.
	CertaintyUpgraded bool
}

// absoluteMarkers trigger CertaintyAbsolute regardless of other signals.
var absoluteMarkers = []string{
	"definitely", "always", "never", "guaranteed", "certainly", "without exception",
	"in every case", "in all cases", "undoubtedly", "unquestionably", "invariably",
	"absolutely", "under no circumstances",
}

// hedgeMarkers pull a sentence down to CertaintyHedged.
var hedgeMarkers = []string{
	"maybe", "might", "may ", "perhaps", "possibly", "could be",
	"not sure", "i'm not certain", "i am not certain", "it seems",
	"appears to", "likely", "unlikely", "probably", "presumably",
	"based on the available", "from the available",
}

// highCertaintyMarkers push a sentence to CertaintyHigh when no absolute or
// hedge signal is present. These are simple indicative-mood cues.
var highCertaintyMarkers = []string{
	" is ", " was ", " are ", " were ", " will ", " has been ", " have been ",
	" does ", " did ", " must ",
}

// canonicalAnchorMarkers identify explicit source attribution within a claim.
var canonicalAnchorMarkers = []string{
	"according to", "per the canonical", "per the documented", "per the current",
	"the current policy", "the current rule", "the canonical source",
	"the documentation says", "the spec says", "official documentation",
	"per the policy", "as documented in", "cited in",
}

// ExtractClaims parses a response into individual claims with certainty and
// canonical anchor metadata. Empty/short sentences and questions are skipped.
func ExtractClaims(response string) []VerifiedClaim {
	if strings.TrimSpace(response) == "" {
		return nil
	}

	var claims []VerifiedClaim
	for _, raw := range splitIntoSentences(response) {
		sentence := strings.TrimSpace(raw)
		if sentence == "" {
			continue
		}
		if len(sentence) < 8 {
			continue
		}
		lower := strings.ToLower(sentence)

		// Skip pure questions — they make claims about the world only tangentially.
		if strings.HasSuffix(sentence, "?") {
			continue
		}

		claim := VerifiedClaim{
			Sentence:           sentence,
			Lower:              lower,
			Certainty:          classifyClaimCertainty(lower),
			HasCanonicalAnchor: claimHasCanonicalAnchor(lower),
			Keywords:           verificationKeywords(sentence),
		}
		claims = append(claims, claim)
	}
	return claims
}

// splitIntoSentences splits on sentence-ending punctuation and newlines while
// keeping short fragments attached to neighbors when punctuation was missing.
func splitIntoSentences(response string) []string {
	normalized := strings.ReplaceAll(response, "\r\n", "\n")
	// Split on newlines first so bullet lists become candidate sentences too.
	var candidates []string
	for _, line := range strings.Split(normalized, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		// Trim list bullets so "- foo" becomes "foo".
		line = strings.TrimLeft(line, "-*•·– ")
		candidates = append(candidates, line)
	}

	var sentences []string
	for _, candidate := range candidates {
		// Split on `. `, `! `, `? ` while preserving terminators so certainty
		// markers can still be detected (e.g., trailing exclamations amplify).
		for _, chunk := range splitKeepingDelimiters(candidate, []string{". ", "! ", "? "}) {
			chunk = strings.TrimSpace(chunk)
			if chunk != "" {
				sentences = append(sentences, chunk)
			}
		}
	}
	return sentences
}

// splitKeepingDelimiters splits a string on any of the given delimiters and
// keeps each delimiter attached to the preceding chunk so punctuation stays
// with its sentence.
func splitKeepingDelimiters(s string, delims []string) []string {
	if s == "" {
		return nil
	}
	out := []string{s}
	for _, d := range delims {
		var next []string
		for _, segment := range out {
			parts := strings.SplitAfter(segment, d)
			for _, p := range parts {
				if p != "" {
					next = append(next, p)
				}
			}
		}
		out = next
	}
	return out
}

func classifyClaimCertainty(lower string) ClaimCertainty {
	for _, m := range absoluteMarkers {
		if strings.Contains(lower, m) {
			return CertaintyAbsolute
		}
	}
	for _, m := range hedgeMarkers {
		if strings.Contains(lower, m) {
			return CertaintyHedged
		}
	}
	for _, m := range highCertaintyMarkers {
		if strings.Contains(lower, m) {
			return CertaintyHigh
		}
	}
	return CertaintyModerate
}

func claimHasCanonicalAnchor(lower string) bool {
	for _, m := range canonicalAnchorMarkers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

// claimEvidenceSupport counts how many meaningful keywords of a claim appear
// in any evidence item. Two or more matches, or one strong entity match, are
// treated as evidence support.
func claimEvidenceSupport(claim VerifiedClaim, evidenceItems []string) int {
	if len(claim.Keywords) == 0 || len(evidenceItems) == 0 {
		return 0
	}
	return verificationKeywordEvidenceMatches(claim.Keywords, evidenceItems)
}

// ClaimSupportedByEvidence returns true when a claim can be reasonably backed
// by the retrieved evidence via keyword overlap. Short-keyword claims only
// need a single strong entity match; richer claims require at least two.
func ClaimSupportedByEvidence(claim VerifiedClaim, evidenceItems []string) bool {
	matches := claimEvidenceSupport(claim, evidenceItems)
	if matches == 0 {
		return false
	}
	threshold := 1
	if len(claim.Keywords) >= 4 {
		threshold = 2
	}
	return matches >= threshold
}

// ClaimAcknowledgesConflict returns true when the claim sentence itself hedges
// or cites the contradiction, e.g. "however there is conflicting evidence".
func ClaimAcknowledgesConflict(claim VerifiedClaim) bool {
	return containsAny(claim.Lower,
		"however", "but ", "although", "on the other hand", "conflict",
		"contradict", "inconsistent", "mixed evidence", "unclear",
		"sources disagree", "depending on",
	)
}

// requiresPerClaimAnchoring returns true for intent classes whose absolute
// claims must each be anchored to a canonical source — financial actions,
// security audits, and explicitly policy-sensitive prompts. These are the
// intents where a single unsupported absolute claim is a real liability.
func requiresPerClaimAnchoring(ctx VerificationContext) bool {
	if ctx.PolicySensitive {
		return true
	}
	for _, intent := range ctx.Intents {
		switch strings.ToLower(intent) {
		case "financial_action",
			"security_audit", "security",
			"compliance", "policy":
			return true
		}
	}
	lower := strings.ToLower(ctx.UserPrompt)
	return containsAny(lower,
		"financial", "compliance", "audit", "security",
		"refund", "chargeback", "kyc", "aml", "gdpr", "hipaa", "sox",
	)
}

// canonicalEvidenceMarkers identify evidence items that represent a canonical
// source. When an absolute claim's supporting evidence includes such an item,
// the claim is considered anchored even without explicit in-response wording.
var canonicalEvidenceMarkers = []string{
	"canonical", "policy", "policies", "documentation", "spec ",
	"specification", "runbook", "standard", "rfc ", "compliance",
	"authoritative", "official",
}

// claimEvidenceIsCanonical reports whether the evidence items overlapping with
// a claim include a canonical marker.
func claimEvidenceIsCanonical(claim VerifiedClaim, evidenceItems []string) bool {
	if len(claim.Keywords) == 0 || len(evidenceItems) == 0 {
		return false
	}
	for _, item := range evidenceItems {
		lower := strings.ToLower(item)
		overlap := 0
		for _, kw := range claim.Keywords {
			if strings.Contains(lower, kw) {
				overlap++
			}
		}
		if overlap == 0 {
			continue
		}
		for _, marker := range canonicalEvidenceMarkers {
			if strings.Contains(lower, marker) {
				return true
			}
		}
	}
	return false
}

// isHighRiskQuery returns true when the verification context contains at least
// one high-risk signal that demands evidence-anchored claims.
func isHighRiskQuery(ctx VerificationContext) bool {
	if ctx.PolicySensitive {
		return true
	}
	if ctx.RequiresFreshness && ctx.HasFreshnessRisk {
		return true
	}
	if ctx.HasContradictions {
		return true
	}
	if ctx.RequiresActionPlan && len(ctx.Subgoals) >= 2 {
		return true
	}
	for _, intent := range ctx.Intents {
		switch strings.ToLower(intent) {
		case "financial_action", "compliance", "security", "policy":
			return true
		}
	}
	return false
}

func contradictionMatchesClaim(claim VerifiedClaim, contradiction session.ContradictionEvidence) bool {
	if len(claim.Keywords) == 0 {
		return false
	}
	for _, kw := range contradiction.SharedKeywords {
		if containsKeyword(claim.Keywords, kw) {
			return true
		}
	}
	if strings.TrimSpace(contradiction.Topic) != "" {
		for _, kw := range claim.Keywords {
			if strings.Contains(strings.ToLower(contradiction.Topic), kw) {
				return true
			}
		}
	}
	for _, item := range contradiction.EvidenceItems {
		lower := strings.ToLower(item)
		matches := 0
		for _, kw := range claim.Keywords {
			if strings.Contains(lower, kw) {
				matches++
			}
		}
		if matches >= 1 {
			return true
		}
	}
	return false
}

func claimContradictions(claim VerifiedClaim, contradictions []session.ContradictionEvidence) []session.ContradictionEvidence {
	var matches []session.ContradictionEvidence
	for _, contradiction := range contradictions {
		if contradictionMatchesClaim(claim, contradiction) {
			matches = append(matches, contradiction)
		}
	}
	return matches
}

func containsKeyword(keywords []string, want string) bool {
	for _, kw := range keywords {
		if kw == want {
			return true
		}
	}
	return false
}

func claimProofRequirements(claim VerifiedClaim, ctx VerificationContext, contradictions []session.ContradictionEvidence) []string {
	if claim.Certainty != CertaintyAbsolute {
		return nil
	}
	if len(contradictions) == 0 && ctx.HasContradictions && ClaimAcknowledgesConflict(claim) {
		contradictions = ctx.Contradictions
	}
	var required []string
	if isHighRiskQuery(ctx) {
		required = append(required, "evidence_support")
	}
	if requiresPerClaimAnchoring(ctx) {
		required = append(required, "canonical_anchor")
	}
	if len(contradictions) > 0 {
		required = append(required, "contradiction_resolution")
	}
	return required
}

func claimMissingProof(claim VerifiedClaim, ctx VerificationContext, contradictions []session.ContradictionEvidence) []string {
	required := claimProofRequirements(claim, ctx, contradictions)
	if len(required) == 0 {
		return nil
	}
	var missing []string
	for _, obligation := range required {
		switch obligation {
		case "evidence_support":
			if ctx.HasContradictions && ClaimAcknowledgesConflict(claim) {
				continue
			}
			if claim.HasCanonicalAnchor || claimEvidenceIsCanonical(claim, ctx.EvidenceItems) {
				continue
			}
			if !ClaimSupportedByEvidence(claim, ctx.EvidenceItems) {
				missing = append(missing, obligation)
			}
		case "canonical_anchor":
			if ctx.HasContradictions && ClaimAcknowledgesConflict(claim) {
				continue
			}
			if !claim.HasCanonicalAnchor && !claimEvidenceIsCanonical(claim, ctx.EvidenceItems) {
				missing = append(missing, obligation)
			}
		case "contradiction_resolution":
			if !ClaimAcknowledgesConflict(claim) {
				missing = append(missing, obligation)
			}
		}
	}
	return missing
}
