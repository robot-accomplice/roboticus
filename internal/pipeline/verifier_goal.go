// Code organization: part of package pipeline, split from verifier.go (~500-line cap).
package pipeline

import "strings"

func verificationAcknowledgesUncertainty(lowerContent string) bool {
	return containsAny(lowerContent,
		"don't know", "do not know", "unclear", "not enough", "insufficient",
		"need more", "based on the available", "from the available", "available evidence",
		"i'm not certain", "needs verification", "requires verification",
		"don't have up-to-date information", "do not have up-to-date information",
		"don't currently have", "do not currently have",
		"best to refer", "best to check", "recommend checking",
		"within the limitations of my resources", "within my limitations",
		"i can't verify", "cannot verify", "may be outdated",
		"don't have specific information", "do not have specific information",
		"don't have specific details", "do not have specific details",
		"don't have updates", "do not have updates",
		"topic is complex", "can shift rapidly", "changes rapidly",
	)
}

func verificationGoalCovered(goal, response string) bool {
	if verificationGoalAllowsPlanInference(goal) && verificationHasActionPlan(response) {
		return true
	}
	if verificationOutputRulesGoalCovered(goal, response) {
		return true
	}
	if verificationGoalNeedsEntitySupport(goal) {
		if containsAny(response,
			"affected", "impacted", "impact to", "impact on", "blast radius", "needs verification",
		) {
			return true
		}
		if len(verificationEntityKeywords(response)) > 0 {
			return true
		}
	}
	keywords := verificationKeywords(goal)
	if len(keywords) == 0 {
		return true
	}
	matches := 0
	for _, kw := range keywords {
		if verificationTextContainsKeyword(response, kw) {
			matches++
		}
	}
	threshold := 1
	if len(keywords) >= 4 {
		threshold = 2
	}
	return matches >= threshold
}

func verificationOutputRulesGoalCovered(goal, response string) bool {
	lowerGoal := strings.ToLower(goal)
	if !containsAny(lowerGoal,
		"output rule", "output rules", "format rule", "format rules",
		"formatting rule", "formatting rules", "reply rule", "reply rules",
	) {
		return false
	}
	return verificationContainedCount(response,
		"lowercase", "semicolon", "semicolons", "one line", "single line",
		"one sentence", "json", "bullet", "bullets", "number", "only",
		"mention", "codename",
	) >= 2
}

func verificationContainedCount(text string, markers ...string) int {
	lower := strings.ToLower(text)
	count := 0
	for _, marker := range markers {
		if strings.Contains(lower, strings.ToLower(marker)) {
			count++
		}
	}
	return count
}

func verificationKeywords(goal string) []string {
	stop := map[string]struct{}{
		"the": {}, "and": {}, "for": {}, "with": {}, "that": {}, "this": {},
		"from": {}, "into": {}, "what": {}, "when": {}, "where": {}, "which": {},
		"why": {}, "how": {}, "please": {}, "about": {}, "again": {}, "then": {},
		"need": {}, "want": {}, "does": {}, "have": {}, "your": {}, "our": {},
		"create": {}, "report": {}, "write": {}, "summarize": {}, "summary": {},
		"tell": {}, "exactly": {}, "describe": {}, "discover": {}, "current": {},
		"use": {}, "using": {}, "provide": {}, "give": {}, "show": {}, "return": {},
		"order": {}, "explains": {}, "explain": {}, "propose": {}, "proposed": {},
	}
	var out []string
	for _, token := range strings.Fields(strings.ToLower(goal)) {
		token = strings.Trim(token, ".,:;!?()[]{}\"'")
		if len(token) < 4 {
			continue
		}
		if _, ok := stop[token]; ok {
			continue
		}
		out = append(out, token)
	}
	return out
}

func verificationGoalSupportedByEvidence(goal, response string, evidenceItems []string) bool {
	if len(evidenceItems) == 0 {
		return false
	}

	if verificationGoalNeedsEntitySupport(goal) {
		responseKeywords := verificationEntityKeywords(response)
		if len(responseKeywords) == 0 {
			responseKeywords = verificationKeywords(goal)
		}
		matches := verificationKeywordEvidenceMatches(responseKeywords, evidenceItems)
		threshold := 1
		if len(responseKeywords) >= 2 {
			threshold = 2
		}
		if verificationResponseAcknowledgesEntityUncertainty(response) && matches >= 1 {
			return true
		}
		return matches >= threshold
	}

	goalMatches := verificationKeywordEvidenceMatches(verificationKeywords(goal), evidenceItems)
	responseMatches := verificationKeywordEvidenceMatches(verificationKeywords(response), evidenceItems)

	if goalMatches >= 1 {
		return true
	}
	return responseMatches >= 2
}

func verificationGoalEvidenceIsOptional(goal string, ctx VerificationContext) bool {
	// A subgoal's answer needs no RETRIEVED evidence when it is derivable compute
	// (code/time/arithmetic — a whole-prompt property) OR the classifier confidently
	// judged THIS subgoal a general-knowledge question (Gate 2, per-goal). The
	// whole-prompt derivable set alone was too narrow: it never covered world-knowledge
	// facts, so a covered factual subgoal fired unsupported_subgoal and a wasted
	// full-prefill verifier repair. Every evidence-REQUIRING guard below still runs, so
	// an entity/artifact/freshness/policy subgoal is never let through on this signal.
	if !verificationPromptIsDerivable(ctx) && !ctx.WorldKnowledgeSubgoals[goal] {
		return false
	}
	if verificationGoalAllowsPlanInference(goal) {
		return false
	}
	if ctx.RequiresFreshness || ctx.PolicySensitive || ctx.RequiresActionPlan {
		return false
	}
	if len(ctx.ToolResults) > 0 || len(ctx.ArtifactProofs) > 0 || len(ctx.SourceArtifactProofs) > 0 || len(ctx.InspectionProofs) > 0 {
		return false
	}
	return true
}

func verificationGoalAllowsPlanInference(goal string) bool {
	lower := strings.ToLower(goal)
	return containsAny(lower,
		"remediation", "fix", "mitigation", "next step", "next steps",
		"recommend", "recommendation", "plan", "propose", "action", "actions",
	)
}

func verificationGoalNeedsEntitySupport(goal string) bool {
	lower := strings.ToLower(goal)
	return containsAny(lower,
		"affected system", "affected systems", "impacted system", "impacted systems",
		"system affected", "systems affected", "systems were affected",
		"service affected", "services affected", "services were affected",
		"component affected", "components affected", "components were affected",
		"affected component", "affected components", "impacted component", "impacted components",
		"affected service", "affected services", "dependency", "dependencies", "blast radius",
		"what breaks", "impact",
	)
}

func verificationEntityKeywords(text string) []string {
	stop := map[string]struct{}{
		"root": {}, "cause": {}, "affected": {}, "systems": {}, "system": {},
		"services": {}, "service": {}, "components": {}, "component": {},
		"impact": {}, "impacted": {}, "because": {}, "stale": {}, "cache": {},
		"entry": {}, "deploy": {}, "after": {}, "before": {}, "during": {},
	}

	var out []string
	seen := make(map[string]struct{})
	for _, token := range verificationKeywords(text) {
		if _, skip := stop[token]; skip {
			continue
		}
		if _, ok := seen[token]; ok {
			continue
		}
		seen[token] = struct{}{}
		out = append(out, token)
	}
	return out
}

func verificationKeywordEvidenceMatches(keywords []string, evidenceItems []string) int {
	if len(keywords) == 0 {
		return 0
	}
	matches := 0
	for _, kw := range keywords {
		for _, item := range evidenceItems {
			if verificationTextContainsKeyword(strings.ToLower(item), kw) {
				matches++
				break
			}
		}
	}
	return matches
}

func verificationTextContainsKeyword(text, keyword string) bool {
	lower := strings.ToLower(text)
	if strings.Contains(lower, keyword) {
		return true
	}
	stemmedKeyword := verificationStemKeyword(keyword)
	if stemmedKeyword == "" {
		return false
	}
	for _, token := range strings.FieldsFunc(lower, func(r rune) bool {
		return r < 'a' || r > 'z'
	}) {
		if verificationStemKeyword(token) == stemmedKeyword {
			return true
		}
	}
	return false
}

func verificationStemKeyword(token string) string {
	token = strings.TrimSpace(strings.ToLower(token))
	if len(token) < 4 {
		return token
	}
	switch {
	case strings.HasSuffix(token, "ing") && len(token) > 5:
		return strings.TrimSuffix(token, "ing")
	case strings.HasSuffix(token, "ed") && len(token) > 4:
		trimmed := strings.TrimSuffix(token, "ed")
		if !strings.HasSuffix(trimmed, "e") {
			trimmed += "e"
		}
		return trimmed
	case strings.HasSuffix(token, "s") && !strings.HasSuffix(token, "ss") && len(token) > 4:
		return strings.TrimSuffix(token, "s")
	default:
		return token
	}
}

func verificationResponseAcknowledgesEntityUncertainty(response string) bool {
	return containsAny(response,
		"needs verification", "need verification", "still needs verification",
		"requires verification", "require verification", "unverified",
		"available evidence confirms", "based on the available evidence",
		"not certain", "unclear", "still needs confirmation", "needs confirmation",
	)
}

func containsAny(s string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}
