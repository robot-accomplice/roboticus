// Code organization: part of package pipeline, split by responsibility (~500-line cap).
//
// DETERMINISTIC SUBGOAL AND EVIDENCE DERIVATION for the post-turn executive-state and
// reflection writers. This is what is LEFT of the verifier after it was deleted.
//
// WHY THIS FILE EXISTS. The verifier used to build a wide VerificationContext (claims,
// certainty classification, artifact conformance, contradiction audits, freshness and policy
// gates) and run a VerifyResponse pass over every shipped answer, then drive retries from its
// verdict. The pass was deleted: it ran AFTER the model had answered, it drove 427 verifier
// retries in the measured corpus, and no part of it met the standing bar that latency is only
// introduced when the value is undeniable and overwhelming.
//
// The post-turn memory writers never needed the verdict. They needed two lists: the turn's
// subgoals and the turn's evidence items. Those are pure string derivation over state the
// session already holds, they cost no round trip, and they run after the answer has shipped.
// Only that much was kept, and the helpers below are the coverage predicates those
// two writers call, lifted unchanged from the deleted verifier_goal.go and verifier_topic.go.

package pipeline

import "strings"

// executiveContext is the narrow replacement for VerificationContext: exactly the two fields
// the post-turn writers read, and nothing a model has to be asked for.
type executiveContext struct {
	Subgoals      []string
	EvidenceItems []string
}

// buildExecutiveContext derives the turn's subgoals and evidence items from session state.
// Subgoals come from the task graph when the planner set them, otherwise they are split out of
// the user's prompt. The semantic typing pass still runs: it keeps conversational and identity
// fragments out of executive state (RCA CC-2), which is a correctness property of what gets
// WRITTEN, not a gate on what gets answered.
func (p *Pipeline) buildExecutiveContext(session *Session) executiveContext {
	ectx := executiveContext{}
	if session == nil {
		return ectx
	}
	if ve := session.VerificationEvidence(); ve != nil {
		ectx.EvidenceItems = append(ectx.EvidenceItems, ve.EvidenceItems...)
	}
	ectx.EvidenceItems = append(ectx.EvidenceItems, toolResultEvidenceItems(currentTurnToolResults(session))...)

	subgoals := normalizeSemanticSubgoals(session.TaskSubgoals())
	if len(subgoals) == 0 {
		subgoals = normalizeSemanticSubgoals(verificationSubgoals(latestUserMessageContentForPipeline(session)))
	}
	ectx.Subgoals = taskSubgoals(classifySubgoals(p.classifiers.Intent, subgoals))
	return ectx
}

// verificationSubgoals splits a prompt into the separate things it asks for.
func verificationSubgoals(prompt string) []string {
	prompt = stripOutputShapeDirectives(prompt)
	var goals []string
	for _, task := range extractSubtasks(prompt) {
		if trimmed := strings.TrimSpace(task); trimmed != "" {
			goals = append(goals, trimmed)
		}
	}
	if len(goals) > 0 {
		return goals
	}
	goals = nil
	for _, part := range strings.FieldsFunc(prompt, func(r rune) bool {
		return r == '?' || r == ';'
	}) {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			goals = append(goals, trimmed)
		}
	}
	if len(goals) > 1 {
		return goals
	}
	if strings.Contains(strings.ToLower(prompt), " and ") {
		goals = nil
		for _, part := range strings.Split(prompt, " and ") {
			trimmed := strings.TrimSpace(part)
			if trimmed != "" {
				goals = append(goals, trimmed)
			}
		}
		if len(goals) > 1 {
			return goals
		}
	}
	return goals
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
	return containsAny(response,
		"recommend", "recommended", "should", "next step", "next steps",
		"plan", "fix", "mitigation", "remediation", "action", "actions",
		"add ", "update ", "change ", "remove ", "invalidate ", "deploy ",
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
