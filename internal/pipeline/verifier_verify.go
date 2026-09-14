// Code organization: part of package pipeline, split from verifier.go (~500-line cap).
package pipeline

import (
	"fmt"
	"regexp"
	"strings"

	sessionpkg "kopos/internal/session"
)

// verifierArithmeticExpr matches a bare "N op M" integer-arithmetic core (spaces optional):
// the trivially-derivable-compute class the verifier must NOT demand retrieved evidence for.
// It is INTENTIONALLY broader than task_synthesis's routing matcher (which recognizes only the
// one "2 + 2" example and gates memory prep, so must stay narrow) — here the goal is that the
// verifier stop failing a trivially-correct answer to "5+5", "10 - 4", etc.
var verifierArithmeticExpr = regexp.MustCompile(`^(?:what\s+is\s+|what's\s+|whats\s+|calculate\s+|compute\s+)?\d+\s*[-+*/x×]\s*\d+\s*[?.!]?$`)

func VerifyResponse(content string, ctx VerificationContext) VerificationResult {
	result := VerificationResult{Passed: true}
	lowerContent := strings.ToLower(content)
	claims := ExtractClaims(content)
	artifactProofPrimary := contradictionChecksSuppressedByArtifactProof(ctx, content)
	artifactClaims := CompareArtifactClaims(content, ctx.ExpectedArtifacts, ctx.SourceArtifacts, ctx.ArtifactProofs, ctx.InspectionProofs, ctx.UserPrompt)
	allowsArtifactBackedCompletion := verificationAllowsArtifactBackedCompletion(ctx)

	// #9 (answer-fidelity): the off_topic_social_turn check was removed. It flagged a
	// "social" turn whose answer "looked like operational status" and drove a verifier
	// RETRY that revised the truthful status back OUT of the answer — revising-out
	// content the model already produced is an answer-fidelity violation. Suppression
	// is now done ONLY at generation (the Conversation Mode directive, itself guarded
	// against direct status questions in PrepareForInference); the framework never
	// strips status the model chose to include.

	if verificationRequiresGapAwareUncertainty(ctx) && !artifactProofPrimary && !containsAny(lowerContent,
		"don't know", "do not know", "unclear", "not enough", "insufficient",
		"need more", "based on the available", "from the available", "available evidence",
		"i'm not certain", "needs verification", "requires verification",
	) {
		if !verificationAcknowledgesUncertainty(lowerContent) {
			result.Passed = false
			result.Issues = append(result.Issues, VerificationIssue{
				Code:   "unsupported_certainty",
				Detail: "the evidence contains explicit gaps, but the response sounds fully certain",
			})
		}
	}

	if verificationRequiresContradictionAcknowledgement(ctx, claims) && !artifactProofPrimary && !containsAny(lowerContent,
		"conflict", "contradict", "inconsistent", "unclear", "mixed evidence", "however",
		"sources disagree", "depending on", "disagree", "differs", "differ ",
	) {
		result.Passed = false
		result.Issues = append(result.Issues, VerificationIssue{
			Code:   "ignored_contradictions",
			Detail: "the evidence contains contradictions, but the response does not acknowledge them",
		})
	}

	verifyArtifactConformance(ctx, artifactClaims, &result)

	verifyCoverageAndPolicy(ctx, lowerContent, allowsArtifactBackedCompletion, &result)

	// Claim-level verification: parse the response into individual claims with
	// certainty metadata and check each absolute claim for evidence support,
	// contradiction reconciliation, and canonical anchoring on high-risk queries.
	upgradeClaimCertaintyWithClassifier(claims, ctx.CertaintyClassifier)
	verifyClaimLevel(content, ctx, claims, &result)
	verifyExecutiveState(lowerContent, ctx, &result)

	return result
}

func verificationRequiresContradictionAcknowledgement(ctx VerificationContext, claims []VerifiedClaim) bool {
	if !ctx.HasContradictions {
		return false
	}
	if len(ctx.Contradictions) == 0 {
		// Legacy callers can only provide a coarse contradiction flag, so keep
		// the old conservative behavior when there is no structured evidence
		// available to prove relevance.
		return true
	}
	if len(claims) == 0 {
		return true
	}
	for _, claim := range claims {
		if len(claimContradictions(claim, ctx.Contradictions)) > 0 {
			return true
		}
	}
	return false
}

func verificationRequiresGapAwareUncertainty(ctx VerificationContext) bool {
	if !ctx.HasGaps {
		return false
	}
	switch ctx.MemoryGapKind {
	case sessionpkg.MemoryGapMissingTiers:
		return false
	case sessionpkg.MemoryGapNoEvidence:
		return !verificationPromptIsDerivable(ctx)
	case sessionpkg.MemoryGapIndexDegraded:
		// A degraded index is NOT proof of absence: retrieval surfaced nothing
		// only because active memory is dark to FTS this turn (RCA CC-3). Require
		// the answer to hedge rather than confidently deny having any memory —
		// unless the prompt is answerable without recall (arithmetic, time, etc.).
		return !verificationPromptIsDerivable(ctx)
	case sessionpkg.MemoryGapLegacy:
		return true
	default:
		return !verificationPromptIsDerivable(ctx)
	}
}

func verificationPromptIsDerivable(ctx VerificationContext) bool {
	if strings.TrimSpace(ctx.PlannedAction) != "" && ctx.PlannedAction != "execute_directly" {
		return false
	}
	if ctx.Intent == "code" {
		return true
	}
	lower := strings.ToLower(ctx.UserPrompt)
	if verificationLooksTimeQuestion(lower) {
		return true
	}
	if verificationLooksSimpleArithmetic(lower) {
		return true
	}
	if verificationLooksLanguageRuntimeFact(lower) {
		return true
	}
	return false
}

func verificationLooksTimeQuestion(lower string) bool {
	return looksLikeTimeQuestion(lower)
}

func verificationLooksSimpleArithmetic(lower string) bool {
	if looksLikeSimpleArithmeticQuestion(lower) {
		return true
	}
	// The WHOLE trimmed prompt (after an optional "what is"-style lead-in) must BE a digit-op-digit
	// expression. Anchoring to ^...$ is what stops a date substring ("2024-01-05") or one clause of
	// a compound question ("what is 5+5 and also our current balance") from qualifying and letting
	// the ungrounded clause skip the evidence gates (ABORT integrity finding).
	return verifierArithmeticExpr.MatchString(strings.TrimSpace(lower))
}

func verificationLooksLanguageRuntimeFact(lower string) bool {
	return looksLikeLanguageRuntimeFactQuestion(lower)
}

func verificationAllowsArtifactBackedCompletion(ctx VerificationContext) bool {
	if len(ctx.ArtifactProofs) == 0 {
		return false
	}
	if len(ctx.ExpectedArtifacts) > 0 && ctx.ArtifactConformance.HasUnsatisfied() {
		return false
	}
	if ctx.SourceConformance.HasUnread() {
		return false
	}
	if strings.TrimSpace(ctx.PlannedAction) != "" && ctx.PlannedAction != "execute_directly" {
		return false
	}
	if !verificationIsArtifactAuthoringPrompt(ctx.UserPrompt) {
		return false
	}
	if !verificationSubgoalsAreArtifactInternal(ctx.Subgoals) {
		return false
	}
	return true
}

func verificationIsArtifactAuthoringPrompt(prompt string) bool {
	lower := strings.ToLower(prompt)
	if !containsAny(lower, "write", "create", "save", "generate", "draft", "capture", "capturing") {
		return false
	}
	return containsAny(lower,
		"report",
		"document",
		"note",
		"file",
		"markdown",
		"md",
		"vault",
	)
}

func verificationSubgoalsAreArtifactInternal(subgoals []string) bool {
	if len(subgoals) == 0 {
		return true
	}
	for _, goal := range subgoals {
		lower := strings.TrimSpace(strings.ToLower(goal))
		if lower == "" {
			return false
		}
		if containsAny(lower,
			"summarize", "summary", "explain", "describe", "recommend", "next step",
			"tell me", "in chat", "here", "why ", "how ",
			"top ", "compare", "analyze", "analysis",
		) {
			return false
		}
		if containsAny(lower,
			"project path", "project name", "project language", "first edit date",
			"last edit date", "remote", "origin repo", "direction", "status",
			"field", "column", "order", "sort", "descending", "ascending",
		) {
			continue
		}
		// Noun-phrase field labels like "path" or "name" are acceptable on their own.
		if !strings.Contains(lower, " ") && containsAny(lower,
			"path", "name", "language", "date", "status", "direction", "repo", "field",
		) {
			continue
		}
		return false
	}
	return true
}

// verifyArtifactConformance records artifact-write/source-read/placeholder/
// topic-drift/overclaim issues. Extracted verbatim from VerifyResponse
// (~120-line function cap).
func verifyArtifactConformance(ctx VerificationContext, artifactClaims ArtifactClaimConformance, result *VerificationResult) {
	if len(ctx.ExpectedArtifacts) > 0 && ctx.ArtifactConformance.HasUnsatisfied() {
		result.Passed = false
		if len(ctx.ArtifactConformance.Unexpected) > 0 {
			result.Issues = append(result.Issues, VerificationIssue{
				Code:   "artifact_unexpected_write",
				Detail: "unexpected artifacts were written outside the requested exact set: " + strings.Join(ctx.ArtifactConformance.Unexpected, ", "),
			})
		}
		if len(ctx.ArtifactConformance.Missing) > 0 {
			var paths []string
			for _, spec := range ctx.ArtifactConformance.Missing {
				paths = append(paths, spec.Path)
			}
			result.Issues = append(result.Issues, VerificationIssue{
				Code:   "artifact_content_mismatch",
				Detail: "exact artifact content could not be proven for: " + strings.Join(paths, ", "),
			})
		} else if len(ctx.ArtifactConformance.Mismatched) > 0 {
			var paths []string
			for _, mismatch := range ctx.ArtifactConformance.Mismatched {
				paths = append(paths, mismatch.Path)
			}
			result.Issues = append(result.Issues, VerificationIssue{
				Code:   "artifact_content_mismatch",
				Detail: "written artifact content did not match the requested exact content for: " + strings.Join(paths, ", "),
			})
		}
	}

	if ctx.SourceConformance.HasUnread() {
		result.Passed = false
		result.Issues = append(result.Issues, VerificationIssue{
			Code:   "source_artifact_unread",
			Detail: "the response depends on source artifacts that were referenced in the prompt but not read through authoritative tool-backed evidence: " + strings.Join(ctx.SourceConformance.Unread, ", "),
		})
	}

	if verificationRequiresPublicDossierArtifact(ctx.UserPrompt) {
		if paths := placeholderHeavyArtifactPaths(ctx.ArtifactProofs); len(paths) > 0 {
			result.Passed = false
			result.Issues = append(result.Issues, VerificationIssue{
				Code:   "artifact_placeholder_content",
				Detail: "the written public-information artifact still contains placeholder scaffolding instead of researched facts: " + strings.Join(paths, ", "),
			})
		}
	}

	if paths := artifactTopicDriftPaths(ctx); len(paths) > 0 {
		result.Passed = false
		result.Issues = append(result.Issues, VerificationIssue{
			Code:   "artifact_topic_drift",
			Detail: "written artifact topic appears unrelated to the active requested objective: " + strings.Join(paths, ", "),
		})
	}

	if artifactClaims.HasUnsupported() {
		result.Passed = false
		result.Issues = append(result.Issues, VerificationIssue{
			Code:   "artifact_set_overclaim",
			Detail: "the response claimed artifacts that were neither requested nor proven by write evidence: " + strings.Join(artifactClaims.UnsupportedClaim, ", "),
		})
	}
}

// isVerbatimReproductionRequest reports whether the prompt asks the agent to
// reproduce previously-given content verbatim ("repeat back exactly", "word for
// word"). Such a request is satisfied by the REPRODUCED VALUES, not by echoing the
// request's label words, so subgoal keyword-coverage (which matches label words a
// correct value-answer legitimately omits) can only false-reject it. v1.4.1 RCA:
// "repeat back ... the access code, the region, and the spend limit" decomposed into
// label subgoals and false-flagged a correct ZULU-4417/ap-south-1/9300 answer 0/2,
// forcing a retry that degraded 9300 to 930. Reproduction fidelity is enforced by
// content preservation through the pipeline, not label coverage.
func isVerbatimReproductionRequest(prompt string) bool {
	l := strings.ToLower(prompt)
	return containsAny(l,
		"repeat back", "repeat them", "repeat all",
		"echo back", "read back", "say them back",
		"word for word", "verbatim",
		"exactly as i gave", "exactly as i provided", "exactly as given",
	)
}

// verifyCoverageAndPolicy records freshness/subgoal-coverage/unsupported-subgoal/
// action-plan/canonical-source issues. Extracted verbatim from VerifyResponse
// (~120-line function cap).
func verifyCoverageAndPolicy(ctx VerificationContext, lowerContent string, allowsArtifactBackedCompletion bool, result *VerificationResult) {
	if ctx.RequiresFreshness && ctx.HasFreshnessRisk && !containsAny(lowerContent,
		"current", "latest", "as of", "may be outdated", "might be stale",
		"verify", "need a fresher", "need current", "available evidence",
		"not certain", "unclear",
	) {
		result.Passed = false
		result.Issues = append(result.Issues, VerificationIssue{
			Code:   "freshness_overclaim",
			Detail: "the request depends on current information, but the supporting evidence is stale and the response does not acknowledge that risk",
		})
	}

	// Size coverage against CONTENT subgoals only: non-content directives
	// (brevity/format, tool-routing, method, conditional fallback) are satisfied
	// by the answer's form/method, not by restating their keywords, so the keyword
	// matcher below can never credit them. Counting them inflates the denominator
	// and fires false subgoal_coverage on complete answers — the trigger that routed
	// correct answers into evidence recovery (issue KOP-11 (#172)). They are enforced by
	// dedicated gates (output-contract, tool-evidence, freshness) instead. The
	// verbatim-reproduction guard (sibling fix on develop) still applies: a
	// repeat-back request is graded by content preservation, not label coverage.
	contentGoals := contentCoverageSubgoals(ctx.Subgoals)
	if len(contentGoals) >= 2 && !allowsArtifactBackedCompletion && !isVerbatimReproductionRequest(ctx.UserPrompt) {
		covered := 0
		var uncovered []string
		for _, goal := range contentGoals {
			if verificationGoalCovered(goal, lowerContent) {
				covered++
			} else {
				uncovered = append(uncovered, goal)
			}
		}
		if covered < len(contentGoals) {
			// Name the uncovered part(s), not just the count: the count alone
			// ("covered 1/2") is non-actionable on retry — the model can't target
			// what it can't see. Naming the unaddressed subgoal makes the bounded
			// verifier retry able to close the gap (continuity_after_blocked_execution
			// RCA: count-only feedback failed both retry attempts).
			detail := fmt.Sprintf("the response appears to cover %d/%d requested parts", covered, len(contentGoals))
			// Name only genuine user-requested parts; framework continuation
			// scaffolds are excluded so the retry feedback never leaks them into
			// the durable/mined transcript (assertNoFrameworkContinuationScaffold).
			if nameable := nameableUncoveredSubgoals(uncovered); len(nameable) > 0 {
				detail += "; the unaddressed part(s): " + strings.Join(nameable, "; ")
			}
			result.Passed = false
			result.Issues = append(result.Issues, VerificationIssue{
				Code:   "subgoal_coverage",
				Detail: detail,
			})
		}
	}

	if len(ctx.Subgoals) > 0 && len(ctx.EvidenceItems) > 0 {
		var unsupported []string
		for _, goal := range ctx.Subgoals {
			if !verificationGoalCovered(goal, lowerContent) {
				continue
			}
			if verificationGoalEvidenceIsOptional(goal, ctx) {
				continue
			}
			if verificationGoalAllowsPlanInference(goal) {
				continue
			}
			if !verificationGoalSupportedByEvidence(goal, lowerContent, ctx.EvidenceItems) {
				unsupported = append(unsupported, goal)
			}
		}
		if len(unsupported) > 0 {
			result.Passed = false
			result.Issues = append(result.Issues, VerificationIssue{
				Code:   "unsupported_subgoal",
				Detail: "the response answers requested parts that are not supported by the retrieved evidence: " + strings.Join(unsupported, "; "),
			})
		}
	}

	if ctx.RequiresActionPlan && !verificationHasActionPlan(lowerContent) {
		result.Passed = false
		result.Issues = append(result.Issues, VerificationIssue{
			Code:   "missing_action_plan",
			Detail: "the request asked for remediation, recommendations, or next steps, but the response does not offer a concrete action plan",
		})
	}

	if ctx.PolicySensitive && ctx.HasCanonicalEvidence &&
		containsAny(lowerContent, "definitely", "always", "never", "guaranteed", "certainly") &&
		!verificationMentionsCanonical(lowerContent) {
		result.Passed = false
		result.Issues = append(result.Issues, VerificationIssue{
			Code:   "canonical_source_omitted",
			Detail: "the response sounds absolute on a policy-sensitive question without anchoring itself to the canonical source",
		})
	}
}
