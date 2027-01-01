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

import (
	"strings"

	"roboticus/internal/pipeline/posturn"
	"roboticus/internal/pipeline/turntext"
)

// buildExecutiveContext derives the turn's subgoals and evidence items from session state.
// Subgoals come from the task graph when the planner set them, otherwise they are split out of
// the user's prompt. The semantic typing pass still runs: it keeps conversational and identity
// fragments out of executive state (RCA CC-2), which is a correctness property of what gets
// WRITTEN, not a gate on what gets answered.
func (p *Pipeline) buildExecutiveContext(session *Session) posturn.ExecutiveContext {
	ectx := posturn.ExecutiveContext{}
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
	for _, task := range turntext.ExtractSubtasks(prompt) {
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
