// Code organization: part of package posturn, split by responsibility (~500-line cap).
//
// The coverage predicates that the post-turn executive-state writer calls, and the
// ExecutiveContext type that buildExecutiveContext in package pipeline fills. They were
// lifted unchanged from the deleted verifier_goal.go and verifier_topic.go. See
// executive_subgoals.go in package pipeline for why only this much of the verifier is kept.

package posturn

import (
	"strings"

	"kopos/internal/pipeline/turntext"
)

// ExecutiveContext is the narrow replacement for VerificationContext: exactly the two fields
// the post-turn writers read, and nothing a model has to be asked for.
type ExecutiveContext struct {
	Subgoals      []string
	EvidenceItems []string
}

func verificationGoalCovered(goal, response string) bool {
	if verificationGoalAllowsPlanInference(goal) && verificationHasActionPlan(response) {
		return true
	}
	if verificationOutputRulesGoalCovered(goal, response) {
		return true
	}
	if verificationGoalNeedsEntitySupport(goal) {
		if turntext.ContainsAny(response,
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
	if !turntext.ContainsAny(lowerGoal,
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

func verificationGoalAllowsPlanInference(goal string) bool {
	lower := strings.ToLower(goal)
	return turntext.ContainsAny(lower,
		"remediation", "fix", "mitigation", "next step", "next steps",
		"recommend", "recommendation", "plan", "propose", "action", "actions",
	)
}

func verificationGoalNeedsEntitySupport(goal string) bool {
	lower := strings.ToLower(goal)
	return turntext.ContainsAny(lower,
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

func verificationHasActionPlan(response string) bool {
	return turntext.ContainsAny(response,
		"recommend", "recommended", "should", "next step", "next steps",
		"plan", "fix", "mitigation", "remediation", "action", "actions",
		"add ", "update ", "change ", "remove ", "invalidate ", "deploy ",
	)
}
