package pipeline

import (
	"fmt"
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

type verifierRetryPlan struct {
	Message          string
	ToolDefs         []llm.ToolDef
	CorrectionReason string
}

// anchorVerifierRetryToCurrentRequest prepends the user's CURRENT request to the
// retry correction message so the revision re-answers THAT question. The retry
// re-runs the loop over the full session; without this anchor the model can drift
// to a confusable adjacent earlier question and overwrite a correct answer with a
// non-responsive one (RCA: continuity_benchmark_threshold_recall — a retry of a
// correct "0.50" answered a prior "by the way" question with "No." instead of the
// current one). This is additive — it constrains the retry's TARGET, never
// rejects an answer, so it cannot itself degrade a correct response (answer
// fidelity / north star).
func anchorVerifierRetryToCurrentRequest(userPrompt, retryMessage string) string {
	q := strings.TrimSpace(userPrompt)
	if q == "" {
		return retryMessage
	}
	if r := []rune(q); len(r) > 300 {
		q = string(r[:300]) + "…"
	}
	return "Revise your answer to the user's CURRENT request — answer THIS exact request, not any earlier question in the conversation: \"" + q + "\"\n\n" + retryMessage
}

func buildVerifierRetryPlan(result VerificationResult, ctx VerificationContext, selected []llm.ToolDef) verifierRetryPlan {
	plan := verifierRetryPlan{
		Message:          result.RetryMessage(),
		ToolDefs:         []llm.ToolDef{},
		CorrectionReason: "generic verifier retry revises against existing evidence without structured tools",
	}

	if !result.HasIssue("source_artifact_unread") || len(ctx.SourceArtifacts) == 0 {
		return plan
	}

	plan.Message = buildSourceArtifactRetryMessage(result, ctx)
	plan.ToolDefs = selected
	plan.CorrectionReason = ""

	filtered := prioritizeSourceReadRetryTools(selected)
	if len(filtered) != len(selected) {
		plan.ToolDefs = filtered
		plan.CorrectionReason = "source_artifact_unread requires authoritative source-read correction before further memory hydration"
	}

	return plan
}

func buildSourceArtifactRetryMessage(result VerificationResult, ctx VerificationContext) string {
	base := result.RetryMessage()
	if len(ctx.SourceArtifacts) == 0 {
		return base
	}

	artifactList := strings.Join(ctx.SourceArtifacts, ", ")
	return base + " Before revising the answer, gather authoritative source proof by reading the prompt-named source artifact(s) with the file-read tool: " +
		artifactList + ". Do not treat memory recall or memory search as a substitute for reading those source artifacts."
}

func prioritizeSourceReadRetryTools(selected []llm.ToolDef) []llm.ToolDef {
	if len(selected) == 0 {
		return selected
	}

	filtered := make([]llm.ToolDef, 0, len(selected))
	for _, def := range selected {
		switch agenttools.OperationClassForName(def.Function.Name) {
		case agenttools.OperationArtifactRead,
			agenttools.OperationArtifactWrite,
			agenttools.OperationRuntimeContextRead,
			agenttools.OperationWorkspaceInspect:
			filtered = append(filtered, def)
		}
	}

	if !hasOperationClass(filtered, agenttools.OperationArtifactRead) {
		return selected
	}

	return filtered
}

func hasOperationClass(defs []llm.ToolDef, class agenttools.OperationClass) bool {
	for _, def := range defs {
		if agenttools.OperationClassForName(def.Function.Name) == class {
			return true
		}
	}
	return false
}

func formatVerifierRetryCorrectionSummary(plan verifierRetryPlan) string {
	if plan.CorrectionReason == "" {
		return ""
	}
	names := make([]string, 0, len(plan.ToolDefs))
	for _, def := range plan.ToolDefs {
		names = append(names, def.Function.Name)
	}
	return fmt.Sprintf("%s; retry tools now constrained to: %s", plan.CorrectionReason, strings.Join(names, ", "))
}
