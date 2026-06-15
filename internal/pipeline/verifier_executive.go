// Code organization: part of package pipeline, split from verifier.go (~500-line cap).
package pipeline

import (
	"context"
	"roboticus/internal/llm"
	"strings"
)

// upgradeClaimCertaintyWithClassifier runs the embedding-backed semantic
// classifier over every claim still tagged CertaintyModerate (which means
// no lexical marker matched) and upgrades the tag if the classifier
// confidently identifies an absolute / high / hedged paraphrase.
//
// Lexical-tagged claims are intentionally untouched — they are 100%
// precision for their phrases and the classifier's job is to fill the
// paraphrase gap, not to second-guess known matches.
//
// Mutates claims in place to keep the call site one line.
func upgradeClaimCertaintyWithClassifier(claims []VerifiedClaim, classifier *llm.SemanticClassifier) {
	if classifier == nil || len(claims) == 0 {
		return
	}
	ctx := context.Background()
	for i := range claims {
		if claims[i].Certainty != CertaintyModerate {
			continue
		}
		if upgraded, ok := classifyCertaintySemantic(ctx, classifier, claims[i].Sentence); ok {
			claims[i].Certainty = upgraded
			claims[i].CertaintyUpgraded = true
		}
	}
}

// verifyExecutiveState checks that the response honors durable executive-state
// artifacts from prior turns: unresolved questions should not be silently
// dropped when the response is materially related to them, and stopping
// criteria should shape the agent's commitments.
func verifyExecutiveState(lowerContent string, ctx VerificationContext, result *VerificationResult) {
	if len(ctx.UnresolvedQuestions) == 0 && len(ctx.StoppingCriteria) == 0 {
		return
	}

	var abandoned []string
	for _, question := range ctx.UnresolvedQuestions {
		trimmed := strings.TrimSpace(question)
		if trimmed == "" {
			continue
		}
		keywords := verificationKeywords(trimmed)
		if len(keywords) == 0 {
			continue
		}
		// If the response does not even mention the keywords of a still-open
		// question that the prompt is now asking to close, flag it — the agent
		// is drifting away from its own prior task state.
		promptRelated := verificationKeywordsOverlap(keywords, ctx.UserPrompt) > 0
		if !promptRelated {
			continue
		}
		matches := 0
		for _, kw := range keywords {
			if strings.Contains(lowerContent, kw) {
				matches++
			}
		}
		if matches == 0 {
			abandoned = append(abandoned, trimmed)
		}
	}
	if len(abandoned) > 0 {
		result.Passed = false
		result.Issues = append(result.Issues, VerificationIssue{
			Code:   "abandoned_unresolved_question",
			Detail: "the response ignores unresolved executive-state questions that the current prompt is related to: " + strings.Join(abandoned, "; "),
		})
	}

	// Stopping criteria surfaced in executive state should be honored. When a
	// response declares a high-certainty claim to "complete" something while
	// the stopping criterion has not been met, flag it. The check is narrow:
	// only trips when the stopping criterion keywords are absent from the
	// response AND the response claims completion.
	if len(ctx.StoppingCriteria) > 0 && containsAny(lowerContent,
		"task complete", "task completed", "done.", "finished.", "we are done",
		"we're done", "work is complete",
	) {
		var missing []string
		for _, criterion := range ctx.StoppingCriteria {
			crit := strings.TrimSpace(criterion)
			if crit == "" {
				continue
			}
			keywords := verificationKeywords(crit)
			matches := 0
			for _, kw := range keywords {
				if strings.Contains(lowerContent, kw) {
					matches++
				}
			}
			threshold := 1
			if len(keywords) >= 4 {
				threshold = 2
			}
			if matches < threshold {
				missing = append(missing, crit)
			}
		}
		if len(missing) > 0 {
			result.Passed = false
			result.Issues = append(result.Issues, VerificationIssue{
				Code:   "stopping_criteria_unmet",
				Detail: "the response declares the task complete without addressing the stopping criteria: " + strings.Join(missing, "; "),
			})
		}
	}
}

func verificationKeywordsOverlap(keywords []string, text string) int {
	if len(keywords) == 0 || text == "" {
		return 0
	}
	lower := strings.ToLower(text)
	overlap := 0
	for _, kw := range keywords {
		if strings.Contains(lower, kw) {
			overlap++
		}
	}
	return overlap
}

func verificationNeedsSessionContinuity(prompt string) bool {
	lower := strings.ToLower(prompt)
	return containsAny(lower,
		"did i tell you",
		"for the rest of this session",
		"what codename",
		"what did i tell you",
		"earlier in this session",
		"discussing earlier",
		"discussed earlier",
		"what trip were we discussing",
		"what were we discussing",
		"quiet ticker",
		"target docs dir",
	)
}

func verificationSessionHistoryEvidence(session *Session, prompt string) []string {
	if session == nil {
		return nil
	}
	lowerPrompt := strings.ToLower(prompt)
	msgs := session.Messages()
	if len(msgs) == 0 {
		return nil
	}
	start := 0
	if len(msgs) > 8 {
		start = len(msgs) - 8
	}
	var items []string
	for i := start; i < len(msgs); i++ {
		msg := msgs[i]
		if msg.Role != "user" && msg.Role != "assistant" {
			continue
		}
		content := strings.TrimSpace(msg.Content)
		if content == "" {
			continue
		}
		if msg.Role == "user" && strings.Contains(lowerPrompt, "quiet ticker") &&
			strings.Contains(strings.ToLower(content), "quiet ticker") {
			items = append(items, "session continuity: "+content)
			continue
		}
		if msg.Role == "user" && strings.Contains(lowerPrompt, "target docs dir") &&
			strings.Contains(strings.ToLower(content), "target docs dir") {
			items = append(items, "session continuity: "+content)
			continue
		}
		if strings.Contains(lowerPrompt, "what codename") ||
			strings.Contains(lowerPrompt, "did i tell you") ||
			strings.Contains(lowerPrompt, "earlier in this session") ||
			strings.Contains(lowerPrompt, "discussing earlier") ||
			strings.Contains(lowerPrompt, "discussed earlier") ||
			strings.Contains(lowerPrompt, "what trip were we discussing") ||
			strings.Contains(lowerPrompt, "what were we discussing") {
			items = append(items, "session history: "+content)
		}
	}
	return items
}
