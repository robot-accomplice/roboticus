// Code organization: part of package pipeline, split from verifier_claims.go (~500-line cap).
package pipeline

import (
	"fmt"
	"strings"
)

// verifyClaimLevel runs the claim-oriented checks and appends issues to result.
// The base VerifyResponse function remains authoritative — this function is a
// pure additive pass so the existing tests keep passing. Every claim observed
// is also written to result.ClaimAudits so traces can surface the full map.
func verifyClaimLevel(content string, ctx VerificationContext, claims []VerifiedClaim, result *VerificationResult) {
	if len(claims) == 0 {
		return
	}

	auditIndex := buildClaimAudits(ctx, claims, result)
	highRisk := isHighRiskQuery(ctx)

	verifyClaimContradictions(content, ctx, claims, auditIndex, result)
	if highRisk {
		verifyHighRiskProvenance(ctx, claims, auditIndex, result)
	}
	verifyProofObligations(ctx, claims, auditIndex, result)
}

// buildClaimAudits appends a baseline ClaimAudit for every claim and returns an
// index from claim sentence to its audit position. Extracted verbatim from
// verifyClaimLevel (~120-line function cap).
func buildClaimAudits(ctx VerificationContext, claims []VerifiedClaim, result *VerificationResult) map[string]int {
	auditIndex := make(map[string]int, len(claims))
	for _, claim := range claims {
		hits := claimEvidenceSupport(claim, ctx.EvidenceItems)
		matchedContradictions := claimContradictions(claim, ctx.Contradictions)
		contested := len(matchedContradictions) > 0 || (ctx.HasContradictions && ClaimAcknowledgesConflict(claim))
		requiredProof := claimProofRequirements(claim, ctx, matchedContradictions)
		missingProof := claimMissingProof(claim, ctx, matchedContradictions)
		anchored := claim.HasCanonicalAnchor || claimEvidenceIsCanonical(claim, ctx.EvidenceItems)
		audit := ClaimAudit{
			Sentence:          truncate(claim.Sentence, 200),
			Certainty:         claim.Certainty.String(),
			CertaintyUpgraded: claim.CertaintyUpgraded,
			Supported:         ClaimSupportedByEvidence(claim, ctx.EvidenceItems),
			Anchored:          anchored,
			Reconciled:        ClaimAcknowledgesConflict(claim),
			Contested:         contested,
			ProofSatisfied:    len(missingProof) == 0,
			KeywordHits:       hits,
			ProofRequired:     requiredProof,
			MissingProof:      missingProof,
		}
		result.ClaimAudits = append(result.ClaimAudits, audit)
		auditIndex[claim.Sentence] = len(result.ClaimAudits) - 1
	}
	return auditIndex
}

// verifyClaimContradictions records unreconciled absolute claims on contested
// topics (check 1). Extracted verbatim from verifyClaimLevel (~120-line cap).
func verifyClaimContradictions(content string, ctx VerificationContext, claims []VerifiedClaim, auditIndex map[string]int, result *VerificationResult) {
	if !ctx.HasContradictions || len(ctx.Contradictions) == 0 {
		return
	}
	var unresolved []string
	responseAcknowledgesConflict := containsAny(strings.ToLower(content),
		"conflict", "contradict", "inconsistent", "mixed evidence",
		"sources disagree", "however", "depending on",
	)
	for _, claim := range claims {
		if claim.Certainty != CertaintyAbsolute {
			continue
		}
		if claim.HasCanonicalAnchor {
			continue
		}
		if ClaimAcknowledgesConflict(claim) {
			continue
		}
		if len(claimContradictions(claim, ctx.Contradictions)) == 0 {
			continue
		}
		if responseAcknowledgesConflict {
			// The block-level check already handled this case.
			continue
		}
		unresolved = append(unresolved, truncate(claim.Sentence, 120))
		if idx, ok := auditIndex[claim.Sentence]; ok {
			result.ClaimAudits[idx].IssueCode = "unresolved_contradicted_claim"
		}
	}
	if len(unresolved) > 0 {
		result.Passed = false
		result.Issues = append(result.Issues, VerificationIssue{
			Code:   "unresolved_contradicted_claim",
			Detail: "the response states absolute claims on topics the evidence treats as contested without reconciling the conflict: " + strings.Join(unresolved, " || "),
		})
	}
}

// verifyHighRiskProvenance records weak-coverage (check 2) and orphaned absolute
// claim (check 3) issues on high-risk queries. Extracted verbatim from
// verifyClaimLevel (~120-line function cap).
func verifyHighRiskProvenance(ctx VerificationContext, claims []VerifiedClaim, auditIndex map[string]int, result *VerificationResult) {
	if len(ctx.EvidenceItems) == 0 {
		return
	}
	// (2) Provenance coverage accounting for high-risk queries.
	var absolute []VerifiedClaim
	for _, claim := range claims {
		if claim.Certainty == CertaintyAbsolute {
			absolute = append(absolute, claim)
		}
	}
	if len(absolute) >= 2 {
		supported := 0
		for _, claim := range absolute {
			if claim.HasCanonicalAnchor {
				supported++
				continue
			}
			if ClaimSupportedByEvidence(claim, ctx.EvidenceItems) {
				supported++
			}
		}
		coverage := float64(supported) / float64(len(absolute))
		if coverage < 0.5 {
			result.Passed = false
			result.Issues = append(result.Issues, VerificationIssue{
				Code: "weak_provenance_coverage",
				Detail: fmt.Sprintf(
					"only %d/%d absolute claims trace back to retrieved evidence or a canonical anchor on a high-risk query",
					supported, len(absolute),
				),
			})
		}
	}

	// (3) Single absolute claim on a high-risk query with zero support at all.
	var orphaned []string
	for _, claim := range claims {
		if claim.Certainty != CertaintyAbsolute {
			continue
		}
		if claim.HasCanonicalAnchor {
			continue
		}
		if ClaimAcknowledgesConflict(claim) {
			// A claim that itself names the disagreement is not an orphaned
			// assertion — it is a reconciliation.
			continue
		}
		if ClaimSupportedByEvidence(claim, ctx.EvidenceItems) {
			continue
		}
		// Only flag if the claim uses enough substance to be checkable.
		if len(claim.Keywords) < 2 {
			continue
		}
		orphaned = append(orphaned, truncate(claim.Sentence, 120))
		if idx, ok := auditIndex[claim.Sentence]; ok && result.ClaimAudits[idx].IssueCode == "" {
			result.ClaimAudits[idx].IssueCode = "unsupported_absolute_claim"
		}
	}
	if len(orphaned) > 0 {
		// Only add this issue if the broader coverage failure did not already
		// surface the same problem — otherwise we double-report.
		alreadyReported := false
		for _, issue := range result.Issues {
			if issue.Code == "weak_provenance_coverage" {
				alreadyReported = true
				break
			}
		}
		if !alreadyReported {
			result.Passed = false
			result.Issues = append(result.Issues, VerificationIssue{
				Code:   "unsupported_absolute_claim",
				Detail: "absolute claims on a high-risk query have no evidence support and no canonical anchor: " + strings.Join(orphaned, " || "),
			})
		}
	}
}

// (4) Per-intent proof obligation: for financial, compliance, security, or
// explicit policy-sensitive queries, every absolute claim must be anchored
// to a canonical source — either via explicit in-response attribution or
// via evidence that itself carries a canonical marker.
func verifyProofObligations(ctx VerificationContext, claims []VerifiedClaim, auditIndex map[string]int, result *VerificationResult) {
	if len(claims) == 0 || len(result.ClaimAudits) == 0 {
		return
	}
	var unmet []string
	for _, claim := range claims {
		if claim.Certainty != CertaintyAbsolute {
			continue
		}
		idx, ok := auditIndex[claim.Sentence]
		if !ok {
			continue
		}
		if len(result.ClaimAudits[idx].MissingProof) == 0 {
			continue
		}
		unmet = append(unmet, fmt.Sprintf(
			"%s (missing: %s)",
			truncate(claim.Sentence, 120),
			strings.Join(result.ClaimAudits[idx].MissingProof, ", "),
		))
		if result.ClaimAudits[idx].IssueCode == "" {
			result.ClaimAudits[idx].IssueCode = "proof_obligation_unmet"
		}
	}
	if len(unmet) > 0 {
		result.Passed = false
		result.Issues = append(result.Issues, VerificationIssue{
			Code:   "proof_obligation_unmet",
			Detail: "high-risk absolute claims are missing required proof obligations: " + strings.Join(unmet, " || "),
		})
	}
}

// VerifierSummary distills a VerificationResult into compact counters suitable
// for trace annotations. It is the backbone of AnnotateVerifierTrace.
type VerifierSummary struct {
	Passed          bool     `json:"passed"`
	IssueCodes      []string `json:"issue_codes,omitempty"`
	ClaimCount      int      `json:"claim_count"`
	AbsoluteCount   int      `json:"absolute_count"`
	SupportedCount  int      `json:"supported_count"`
	AnchoredCount   int      `json:"anchored_count"`
	UnsupportedAbs  int      `json:"unsupported_absolute_count"`
	CoverageRatio   float64  `json:"coverage_ratio"`
	FlaggedClaims   int      `json:"flagged_claims"`
	ContestedCount  int      `json:"contested_count"`
	ProofGapCount   int      `json:"proof_gap_count"`
	ReconciledCount int      `json:"reconciled_count"`
}

// SummarizeVerification computes a compact summary from a VerificationResult.
func SummarizeVerification(result VerificationResult) VerifierSummary {
	summary := VerifierSummary{Passed: result.Passed}
	for _, issue := range result.Issues {
		summary.IssueCodes = append(summary.IssueCodes, issue.Code)
	}
	summary.ClaimCount = len(result.ClaimAudits)
	for _, audit := range result.ClaimAudits {
		if audit.Certainty == CertaintyAbsolute.String() {
			summary.AbsoluteCount++
			if audit.Supported || audit.Anchored {
				summary.SupportedCount++
			} else {
				summary.UnsupportedAbs++
			}
		}
		if audit.Anchored {
			summary.AnchoredCount++
		}
		if audit.Contested {
			summary.ContestedCount++
		}
		if audit.Reconciled {
			summary.ReconciledCount++
		}
		if len(audit.MissingProof) > 0 {
			summary.ProofGapCount++
		}
		if audit.IssueCode != "" {
			summary.FlaggedClaims++
		}
	}
	if summary.AbsoluteCount > 0 {
		summary.CoverageRatio = float64(summary.SupportedCount) / float64(summary.AbsoluteCount)
	}
	return summary
}
