// Code organization: part of package pipeline, split from verifier.go (~500-line cap).
package pipeline

import (
	"path/filepath"
	agenttools "roboticus/internal/agent/tools"
	"strings"
)

func verificationPolicySensitive(prompt, intent string) bool {
	lower := strings.ToLower(prompt + " " + intent)
	return containsAny(lower,
		"policy", "refund", "compliance", "rule", "rules", "permission",
		"permissions", "security", "procedure", "sop", "approved", "allowed",
	)
}

func verificationRequiresFreshness(prompt, intent string) bool {
	lower := strings.ToLower(prompt + " " + intent)
	return containsAny(lower,
		"latest", "current", "today", "now", "recent", "recently",
		"up-to-date", "updated", "newest", "version",
	)
}

func verificationRequiresActionPlan(prompt string, subgoals []string) bool {
	lowerPrompt := strings.ToLower(prompt)
	if containsAny(lowerPrompt,
		"remediation", "fix", "mitigation", "next step", "next steps",
		"recommend", "recommendation", "plan", "propose", "action", "actions",
	) {
		return true
	}
	for _, goal := range subgoals {
		lowerGoal := strings.ToLower(goal)
		if containsAny(lowerGoal,
			"remediation", "fix", "mitigation", "next step", "next steps",
			"recommend", "recommendation", "plan", "propose", "action", "actions",
		) {
			return true
		}
	}
	return false
}

func verificationHasActionPlan(response string) bool {
	return containsAny(response,
		"recommend", "recommended", "should", "next step", "next steps",
		"plan", "fix", "mitigation", "remediation", "action", "actions",
		"add ", "update ", "change ", "remove ", "invalidate ", "deploy ",
	)
}

func verificationMentionsCanonical(response string) bool {
	return containsAny(response,
		"according to", "current policy", "current rule", "policy says",
		"canonical", "documented", "source", "official", "current documentation",
	)
}

func verificationIsSocialTurn(prompt, intent string) bool {
	if intent == "conversational" && isSocialConversationalTurn(strings.ToLower(prompt)) {
		return true
	}
	return false
}

func verificationLooksOperationalStatus(response string) bool {
	return containsAny(response,
		"sandbox", "sandboxed", "allow-list", "allow list",
		"workspace", "vault", "runtime status", "still locked",
		"tool access", "access yet", "memory that tells me",
	)
}

func verificationRequiresPublicDossierArtifact(prompt string) bool {
	lower := strings.ToLower(prompt)
	if !containsAny(lower, "publicly available", "publically available", "public information", "public info", "public sources") {
		return false
	}
	return containsAny(lower, "dossier", "profile", "report", "wiki", "write", "create", "produce")
}

func placeholderHeavyArtifactPaths(proofs []agenttools.ArtifactProof) []string {
	var paths []string
	for _, proof := range proofs {
		content := proof.Content
		if strings.TrimSpace(content) == "" {
			content = proof.ContentPreview
		}
		if !artifactContentHasPlaceholderScaffolding(content) {
			continue
		}
		path := proof.ResolvedPath
		if strings.TrimSpace(path) == "" {
			path = proof.Path
		}
		paths = append(paths, path)
	}
	return paths
}

func artifactContentHasPlaceholderScaffolding(content string) bool {
	lower := strings.ToLower(content)
	return containsAny(lower,
		"[your ", "[current ", "[list ", "[any ", "[hobbies", "[your degree", "[your university",
		"(if publicly available)", "(if applicable)", "placeholder", "fill in based on your knowledge",
	)
}

func artifactTopicDriftPaths(ctx VerificationContext) []string {
	if len(ctx.ArtifactProofs) == 0 || len(ctx.ExpectedArtifacts) > 0 {
		return nil
	}
	if !verificationIsArtifactAuthoringPrompt(ctx.UserPrompt) {
		return nil
	}
	promptTokens := artifactTopicTokens(ctx.UserPrompt)
	if len(promptTokens) < 2 {
		return nil
	}
	var drifted []string
	for _, proof := range ctx.ArtifactProofs {
		evidence := artifactProofTopicEvidence(proof)
		proofTokens := artifactTopicTokens(evidence)
		if len(proofTokens) < 2 || topicTokenOverlap(promptTokens, proofTokens) > 0 {
			continue
		}
		path := strings.TrimSpace(proof.ResolvedPath)
		if path == "" {
			path = strings.TrimSpace(proof.Path)
		}
		if path == "" {
			path = "(unknown artifact)"
		}
		drifted = append(drifted, path)
	}
	return drifted
}

func artifactProofTopicEvidence(proof agenttools.ArtifactProof) string {
	var parts []string
	parts = append(parts, proof.Path, proof.ResolvedPath, filepath.Base(proof.Path), filepath.Base(proof.ResolvedPath))
	content := strings.TrimSpace(proof.Content)
	if content == "" {
		content = strings.TrimSpace(proof.ContentPreview)
	}
	if content != "" {
		parts = append(parts, firstArtifactTopicLines(content, 4))
	}
	return strings.Join(parts, " ")
}

func firstArtifactTopicLines(content string, maxLines int) string {
	var lines []string
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(strings.TrimPrefix(line, "#"))
		if trimmed == "" {
			continue
		}
		lines = append(lines, trimmed)
		if len(lines) >= maxLines {
			break
		}
	}
	return strings.Join(lines, " ")
}

func artifactTopicTokens(s string) map[string]struct{} {
	tokens := map[string]struct{}{}
	for _, token := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	}) {
		token = strings.TrimSpace(token)
		if len(token) < 4 || artifactTopicStopword(token) {
			continue
		}
		tokens[token] = struct{}{}
	}
	return tokens
}

func artifactTopicStopword(token string) bool {
	switch token {
	case "about", "above", "action", "again", "assistant", "based", "capture", "capturing",
		"content", "create", "created", "directory", "document", "draft", "everything",
		"explicit", "file", "folder", "from", "markdown", "note", "output", "path",
		"please", "report", "retry", "same", "said", "save", "saved", "that", "this",
		"using", "vault", "with", "write", "written", "your":
		return true
	default:
		return false
	}
}

func topicTokenOverlap(a, b map[string]struct{}) int {
	var count int
	for token := range a {
		if _, ok := b[token]; ok {
			count++
		}
	}
	return count
}

func (vr VerificationResult) RetryMessage() string {
	if vr.Passed || len(vr.Issues) == 0 {
		return ""
	}
	var parts []string
	summary := SummarizeVerification(vr)
	for _, issue := range vr.Issues {
		parts = append(parts, issue.Detail)
	}
	if vr.HasIssue("off_topic_social_turn") {
		return "Your previous response failed verification: " + strings.Join(parts, "; ") +
			". Revise the answer so it directly answers the user's greeting in a brief, natural way. Do not mention sandbox state, workspace paths, vault access, memory state, or runtime status unless the user explicitly asked about them."
	}
	if vr.HasAnyIssue("proof_obligation_unmet", "unresolved_contradicted_claim", "unsupported_absolute_claim") {
		var requirements []string
		if summary.ContestedCount > 0 {
			requirements = append(requirements, "explicitly reconcile contested evidence before making definite claims")
		}
		if summary.ProofGapCount > 0 {
			requirements = append(requirements, "anchor each high-risk claim to retrieved or canonical evidence, or clearly lower certainty")
		}
		if len(requirements) > 0 {
			return "Your previous response failed verification: " + strings.Join(parts, "; ") +
				". Revise the answer so it matches the available evidence, covers each requested part, and " + strings.Join(requirements, "; ") + "."
		}
	}
	if vr.HasIssue("artifact_placeholder_content") {
		return "Your previous response failed verification: " + strings.Join(parts, "; ") +
			". Continue the research or clearly report the blocking evidence; do not finalize a public-information artifact that still contains placeholders."
	}
	if vr.HasIssue("artifact_topic_drift") {
		return "Your previous response failed verification: " + strings.Join(parts, "; ") +
			". Revise by preserving the active user objective and using artifact-write proof for an artifact whose title and content match that objective. Do not substitute a stale or unrelated topic."
	}
	return "Your previous response failed verification: " + strings.Join(parts, "; ") +
		". Revise the answer so it matches the available evidence, covers each requested part, and acknowledges uncertainty where needed."
}
