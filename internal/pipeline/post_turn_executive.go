// Code organization: part of package pipeline, split from post_turn.go (~500-line cap).
package pipeline

import (
	"context"
	agentmemory "roboticus/internal/agent/memory"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

// ExecutiveGrowthResult reports what the auto-grow pass wrote for a turn.
type ExecutiveGrowthResult struct {
	TaskID              string
	VerifiedRecorded    int
	QuestionsOpened     int
	QuestionsResolved   int
	AssumptionsRecorded int
}

// growExecutiveState converts the outcome of the current turn into structured
// executive-state entries on the active task. Verified conclusions record the
// subgoals that were both covered in the response and supported by retrieved
// evidence. Unresolved questions record the subgoals the turn could not close.
// Existing unresolved questions whose keywords now appear in the response are
// resolved so the task graph stays current.
//
// Returns an ExecutiveGrowthResult so callers and tests can see what was
// written. All writes are also surfaced via structured logs with the
// "executive_write" category so operators can audit growth decisions even
// though post-turn runs after the trace is closed.
func (p *Pipeline) growExecutiveState(ctx context.Context, session *Session, assistantContent string) ExecutiveGrowthResult {
	result := ExecutiveGrowthResult{}
	if p.store == nil || session == nil {
		return result
	}
	content := strings.TrimSpace(assistantContent)
	if content == "" {
		return result
	}

	vctx := p.buildVerificationContext(session)
	if len(vctx.Subgoals) == 0 {
		return result
	}
	verifyResult := VerifyResponse(content, vctx)
	executiveClosureBlocked := verificationBlocksExecutiveClosure(verifyResult)

	mm := agentmemory.NewManager(agentmemory.DefaultConfig(), p.store)
	state, err := mm.LoadExecutiveState(ctx, session.ID, "")
	if err != nil {
		log.Debug().Err(err).Msg("executive: load state for growth failed")
		return result
	}
	if state == nil || state.TaskID == "" {
		return result
	}
	taskID := state.TaskID
	result.TaskID = taskID
	lowerResponse := strings.ToLower(content)

	uncertaintyPresent := containsAny(lowerResponse,
		"don't know", "do not know", "unclear", "not enough", "insufficient",
		"need more", "i'm not certain", "we're not certain", "cannot confirm",
	)

	result.VerifiedRecorded += p.recordVerifiedConclusions(ctx, session, mm, taskID, vctx, lowerResponse, executiveClosureBlocked)
	result.QuestionsOpened += p.recordUnresolvedQuestions(ctx, session, mm, taskID, vctx, lowerResponse, uncertaintyPresent)
	result.QuestionsResolved += p.resolvePriorQuestions(ctx, session, mm, taskID, state, lowerResponse, uncertaintyPresent, executiveClosureBlocked)
	result.AssumptionsRecorded += p.recordNamedAssumptions(ctx, session, mm, taskID, content)
	result.AssumptionsRecorded += p.recordToolFactAssumptions(ctx, session, mm, taskID, content)

	if result.VerifiedRecorded+result.QuestionsOpened+result.QuestionsResolved+result.AssumptionsRecorded > 0 {
		log.Info().
			Str("session", session.ID).
			Str("task", taskID).
			Int("verified", result.VerifiedRecorded).
			Int("questions_opened", result.QuestionsOpened).
			Int("questions_resolved", result.QuestionsResolved).
			Int("assumptions", result.AssumptionsRecorded).
			Str("category", "executive_growth").
			Msg("executive state grown after turn")
	}
	return result
}

func verificationBlocksExecutiveClosure(result VerificationResult) bool {
	if result.Passed {
		return false
	}
	for _, issue := range result.Issues {
		switch issue.Code {
		case "unsupported_certainty",
			"ignored_contradictions",
			"freshness_overclaim",
			"unsupported_subgoal",
			"canonical_source_omitted",
			"unresolved_contradicted_claim",
			"weak_provenance_coverage",
			"unsupported_absolute_claim",
			"proof_obligation_unmet":
			return true
		}
	}
	return false
}

// recordVerifiedConclusions records verified-conclusion entries for subgoals
// the response covers with supporting evidence. Returns the count recorded.
// Extracted verbatim from growExecutiveState (~120-line function cap).
func (p *Pipeline) recordVerifiedConclusions(ctx context.Context, session *Session, mm *agentmemory.Manager, taskID string, vctx VerificationContext, lowerResponse string, executiveClosureBlocked bool) int {
	recorded := 0
	for _, goal := range vctx.Subgoals {
		trimmed := strings.TrimSpace(goal)
		if trimmed == "" {
			continue
		}
		if executiveClosureBlocked {
			continue
		}
		if !verificationGoalCovered(trimmed, lowerResponse) {
			continue
		}
		if len(vctx.EvidenceItems) == 0 {
			continue
		}
		if verificationGoalAllowsPlanInference(trimmed) {
			// Remediation / plan subgoals get their own check — do not record
			// them as verified conclusions unless tool-grounded.
			continue
		}
		if !verificationGoalSupportedByEvidence(trimmed, lowerResponse, vctx.EvidenceItems) {
			continue
		}
		contentEntry := "subgoal verified: " + truncate(trimmed, 120)
		exists, err := mm.HasExecutiveEntry(ctx, session.ID, taskID, agentmemory.EntryVerifiedConclusion, contentEntry)
		if err != nil {
			log.Debug().Err(err).Msg("executive: duplicate check failed")
			continue
		}
		if exists {
			continue
		}
		payload := agentmemory.VerifiedConclusionPayload{
			SupportingEvidence: vctx.EvidenceItems,
			VerifiedAt:         time.Now().UTC().Format(time.RFC3339),
		}
		if err := mm.RecordVerifiedConclusion(ctx, session.ID, taskID, contentEntry, payload); err != nil {
			log.Debug().Err(err).Msg("executive: record verified conclusion failed")
			continue
		}
		recorded++
		log.Debug().
			Str("session", session.ID).
			Str("task", taskID).
			Str("subgoal", trimmed).
			Str("category", "executive_write").
			Msg("executive verified_conclusion recorded")
	}
	return recorded
}

// recordUnresolvedQuestions opens unresolved-question entries for subgoals the
// response does not cover or explicitly punts on. Returns the count opened.
// Extracted verbatim from growExecutiveState (~120-line function cap).
func (p *Pipeline) recordUnresolvedQuestions(ctx context.Context, session *Session, mm *agentmemory.Manager, taskID string, vctx VerificationContext, lowerResponse string, uncertaintyPresent bool) int {
	opened := 0
	for _, goal := range vctx.Subgoals {
		trimmed := strings.TrimSpace(goal)
		if trimmed == "" {
			continue
		}
		// Do not record declines, acknowledgments, or bare internal IDs as
		// unresolved questions for the autonomy loop to inspect (P2).
		if !isCapturableUnresolvedQuestion(trimmed) {
			continue
		}
		covered := verificationGoalCovered(trimmed, lowerResponse)
		if covered && !uncertaintyPresent {
			continue
		}
		contentEntry := "unresolved: " + truncate(trimmed, 120)
		exists, err := mm.HasExecutiveEntry(ctx, session.ID, taskID, agentmemory.EntryUnresolvedQuestion, contentEntry)
		if err != nil {
			log.Debug().Err(err).Msg("executive: duplicate check failed")
			continue
		}
		if exists {
			continue
		}
		payload := agentmemory.UnresolvedQuestionPayload{
			BlockingSubgoal: truncate(trimmed, 120),
		}
		if err := mm.RecordUnresolvedQuestion(ctx, session.ID, taskID, contentEntry, payload); err != nil {
			log.Debug().Err(err).Msg("executive: record unresolved question failed")
			continue
		}
		opened++
		log.Debug().
			Str("session", session.ID).
			Str("task", taskID).
			Str("subgoal", trimmed).
			Str("category", "executive_write").
			Msg("executive unresolved_question opened")
	}
	return opened
}

// resolvePriorQuestions resolves prior unresolved questions whose keywords now
// appear in the response with enough confidence. Returns the count resolved.
// Extracted verbatim from growExecutiveState (~120-line function cap).
func (p *Pipeline) resolvePriorQuestions(ctx context.Context, session *Session, mm *agentmemory.Manager, taskID string, state *agentmemory.ExecutiveState, lowerResponse string, uncertaintyPresent, executiveClosureBlocked bool) int {
	resolved := 0
	for _, q := range state.UnresolvedQuestions {
		if executiveClosureBlocked {
			continue
		}
		keywords := verificationKeywords(q.Content)
		if len(keywords) == 0 {
			continue
		}
		matches := 0
		for _, kw := range keywords {
			if strings.Contains(lowerResponse, kw) {
				matches++
			}
		}
		threshold := 1
		if len(keywords) >= 4 {
			threshold = 2
		}
		if matches < threshold {
			continue
		}
		// Only resolve if the response is not itself uncertain about this item.
		if uncertaintyPresent {
			continue
		}
		if err := mm.ResolveQuestion(ctx, session.ID, taskID, q.ID); err != nil {
			log.Debug().Err(err).Msg("executive: resolve question failed")
			continue
		}
		resolved++
		log.Debug().
			Str("session", session.ID).
			Str("task", taskID).
			Str("question", q.Content).
			Str("category", "executive_write").
			Msg("executive unresolved_question resolved")
	}
	return resolved
}

// recordNamedAssumptions records assumptions the agent named explicitly in the
// response. Returns the count recorded. Extracted verbatim from
// growExecutiveState (~120-line function cap).
func (p *Pipeline) recordNamedAssumptions(ctx context.Context, session *Session, mm *agentmemory.Manager, taskID, content string) int {
	recorded := 0
	for _, assumption := range extractAssumptions(content) {
		trimmed := strings.TrimSpace(assumption)
		if trimmed == "" {
			continue
		}
		entryContent := "assumption: " + truncate(trimmed, 160)
		exists, err := mm.HasExecutiveEntry(ctx, session.ID, taskID, agentmemory.EntryAssumption, entryContent)
		if err != nil {
			log.Debug().Err(err).Msg("executive: duplicate check failed for assumption")
			continue
		}
		if exists {
			continue
		}
		payload := agentmemory.AssumptionPayload{
			Source:     "response",
			Confidence: 0.5,
		}
		if err := mm.RecordAssumption(ctx, session.ID, taskID, entryContent, payload); err != nil {
			log.Debug().Err(err).Msg("executive: record assumption failed")
			continue
		}
		recorded++
		log.Debug().
			Str("session", session.ID).
			Str("task", taskID).
			Str("assumption", trimmed).
			Str("category", "executive_write").
			Msg("executive assumption recorded")
	}
	return recorded
}

// recordToolFactAssumptions records tool-output assumptions via the narrow
// allowlist harvester, gated on facts referenced by the response. Returns the
// count recorded. Extracted verbatim from growExecutiveState (~120-line cap).
func (p *Pipeline) recordToolFactAssumptions(ctx context.Context, session *Session, mm *agentmemory.Manager, taskID, content string) int {
	recorded := 0
	for _, fact := range FilterFactsReferencedByResponse(ExtractToolFacts(session), content) {
		entryContent := "tool-fact: " + truncate(fact.Value, 160)
		exists, err := mm.HasExecutiveEntry(ctx, session.ID, taskID, agentmemory.EntryAssumption, entryContent)
		if err != nil {
			log.Debug().Err(err).Msg("executive: duplicate check failed for tool fact")
			continue
		}
		if exists {
			continue
		}
		payload := agentmemory.AssumptionPayload{
			Source:     string(fact.Source),
			Confidence: fact.Confidence,
		}
		if err := mm.RecordAssumption(ctx, session.ID, taskID, entryContent, payload); err != nil {
			log.Debug().Err(err).Msg("executive: record tool fact failed")
			continue
		}
		recorded++
		log.Debug().
			Str("session", session.ID).
			Str("task", taskID).
			Str("tool", fact.ToolName).
			Str("source", string(fact.Source)).
			Float64("confidence", fact.Confidence).
			Str("category", "executive_write").
			Msg("executive tool-fact recorded")
	}
	return recorded
}
