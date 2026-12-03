// Code organization: part of package pipeline, split from post_turn.go (~500-line cap).
package posturn

import (
	"context"
	"strings"

	agentmemory "kopos/internal/agent/memory"
	"kopos/internal/pipeline/turntext"
	"kopos/internal/session"

	"github.com/rs/zerolog/log"
)

// ExecutiveGrowthResult reports what the auto-grow pass wrote for a turn.
type ExecutiveGrowthResult struct {
	TaskID              string
	QuestionsOpened     int
	QuestionsResolved   int
	AssumptionsRecorded int
}

// growExecutiveState converts the outcome of the current turn into structured
// executive-state entries on the active task. Unresolved questions record the
// subgoals the turn could not close.
// Existing unresolved questions whose keywords now appear in the response are
// resolved so the task graph stays current.
//
// Returns an ExecutiveGrowthResult so callers and tests can see what was
// written. All writes are also surfaced via structured logs with the
// "executive_write" category so operators can audit growth decisions even
// though post-turn runs after the trace is closed.
func (in Ingestor) GrowExecutiveState(ctx context.Context, session *session.Session, assistantContent string) ExecutiveGrowthResult {
	result := ExecutiveGrowthResult{}
	if in.Store == nil || session == nil {
		return result
	}
	content := strings.TrimSpace(assistantContent)
	if content == "" {
		return result
	}

	// Subgoals and evidence are derived deterministically from session state. The verifier
	// pass that used to run here was deleted: its verdict only ever SUPPRESSED executive
	// writes, and it cost a post-answer analysis pass plus the retries it drove.
	ectx := in.ExecutiveContext(session)
	if len(ectx.Subgoals) == 0 {
		return result
	}

	mm := agentmemory.NewManager(agentmemory.DefaultConfig(), in.Store)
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

	uncertaintyPresent := turntext.ContainsAny(lowerResponse,
		"don't know", "do not know", "unclear", "not enough", "insufficient",
		"need more", "i'm not certain", "we're not certain", "cannot confirm",
	)

	result.QuestionsOpened += in.recordUnresolvedQuestions(ctx, session, mm, taskID, ectx, lowerResponse, uncertaintyPresent)
	result.QuestionsResolved += in.resolvePriorQuestions(ctx, session, mm, taskID, state, lowerResponse, uncertaintyPresent)
	result.AssumptionsRecorded += in.recordNamedAssumptions(ctx, session, mm, taskID, content)
	result.AssumptionsRecorded += in.recordToolFactAssumptions(ctx, session, mm, taskID, content)

	if result.QuestionsOpened+result.QuestionsResolved+result.AssumptionsRecorded > 0 {
		log.Info().
			Str("session", session.ID).
			Str("task", taskID).
			Int("questions_opened", result.QuestionsOpened).
			Int("questions_resolved", result.QuestionsResolved).
			Int("assumptions", result.AssumptionsRecorded).
			Str("category", "executive_growth").
			Msg("executive state grown after turn")
	}
	return result
}

// recordUnresolvedQuestions opens unresolved-question entries for subgoals the
// response does not cover or explicitly punts on. Returns the count opened.
// Extracted verbatim from growExecutiveState (~120-line function cap).
func (in Ingestor) recordUnresolvedQuestions(ctx context.Context, session *session.Session, mm *agentmemory.Manager, taskID string, ectx ExecutiveContext, lowerResponse string, uncertaintyPresent bool) int {
	opened := 0
	for _, goal := range ectx.Subgoals {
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
		contentEntry := "unresolved: " + turntext.Truncate(trimmed, 120)
		exists, err := mm.HasExecutiveEntry(ctx, session.ID, taskID, agentmemory.EntryUnresolvedQuestion, contentEntry)
		if err != nil {
			log.Debug().Err(err).Msg("executive: duplicate check failed")
			continue
		}
		if exists {
			continue
		}
		payload := agentmemory.UnresolvedQuestionPayload{
			BlockingSubgoal: turntext.Truncate(trimmed, 120),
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
func (in Ingestor) resolvePriorQuestions(ctx context.Context, session *session.Session, mm *agentmemory.Manager, taskID string, state *agentmemory.ExecutiveState, lowerResponse string, uncertaintyPresent bool) int {
	resolved := 0
	for _, q := range state.UnresolvedQuestions {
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
func (in Ingestor) recordNamedAssumptions(ctx context.Context, session *session.Session, mm *agentmemory.Manager, taskID, content string) int {
	recorded := 0
	for _, assumption := range extractAssumptions(content) {
		trimmed := strings.TrimSpace(assumption)
		if trimmed == "" {
			continue
		}
		entryContent := "assumption: " + turntext.Truncate(trimmed, 160)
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
func (in Ingestor) recordToolFactAssumptions(ctx context.Context, session *session.Session, mm *agentmemory.Manager, taskID, content string) int {
	recorded := 0
	for _, fact := range FilterFactsReferencedByResponse(ExtractToolFacts(session), content) {
		entryContent := "tool-fact: " + turntext.Truncate(fact.Value, 160)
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
