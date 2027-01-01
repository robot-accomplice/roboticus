// Code organization: part of package pipeline, split from post_turn.go (~500-line cap).
package posturn

import (
	"context"
	"strings"

	agentmemory "roboticus/internal/agent/memory"
	"roboticus/internal/pipeline/turntext"
	"roboticus/internal/session"

	"github.com/rs/zerolog/log"
)

// ExecutiveGrowthResult reports what the auto-grow pass wrote for a turn.
type ExecutiveGrowthResult struct {
	TaskID              string
	Signal              string
	QuestionsOpened     int
	QuestionsResolved   int
	AssumptionsRecorded int
}

// GrowExecutiveState converts the structural outcome of the current turn into
// executive-state entries on the active task (KOP-420).
//
// Decisions are driven by recorded structural signals (tool errors, blocked
// off-surface tools, or clean turn completion) rather than prose keyword lists.
// All writes are surfaced via structured logs ("executive_write" / "executive_growth")
// carrying the signal that made each write.
func (in Ingestor) GrowExecutiveState(ctx context.Context, session *session.Session, assistantContent string) ExecutiveGrowthResult {
	result := ExecutiveGrowthResult{}
	if in.Store == nil || session == nil {
		return result
	}
	content := strings.TrimSpace(assistantContent)
	if content == "" {
		return result
	}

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

	incompleteSignal := turnIncompleteSignal(session)
	if incompleteSignal != "" {
		result.Signal = incompleteSignal
		result.QuestionsOpened += in.recordUnresolvedQuestions(ctx, session, mm, taskID, ectx, incompleteSignal)
	} else {
		result.Signal = "turn_completed"
		result.QuestionsResolved += in.resolvePriorQuestions(ctx, session, mm, taskID, state, result.Signal)
	}
	result.AssumptionsRecorded += in.recordNamedAssumptions(ctx, session, mm, taskID, content)
	result.AssumptionsRecorded += in.recordToolFactAssumptions(ctx, session, mm, taskID, content)

	if result.QuestionsOpened+result.QuestionsResolved+result.AssumptionsRecorded > 0 {
		log.Info().
			Str("session", session.ID).
			Str("task", taskID).
			Str("signal", result.Signal).
			Int("questions_opened", result.QuestionsOpened).
			Int("questions_resolved", result.QuestionsResolved).
			Int("assumptions", result.AssumptionsRecorded).
			Str("category", "executive_growth").
			Msg("executive state grown after turn")
	}
	return result
}

// recordUnresolvedQuestions opens unresolved-question entries for capturable subgoals
// when the turn ended with a structural incomplete signal (tool_error, off_surface_tool_blocked).
// Autonomous turns (agency/cron) never open new unresolved questions, preventing a
// self-feeding agency diagnosis treadmill.
func (in Ingestor) recordUnresolvedQuestions(ctx context.Context, session *session.Session, mm *agentmemory.Manager, taskID string, ectx ExecutiveContext, signal string) int {
	if session == nil || session.Autonomous() || strings.EqualFold(strings.TrimSpace(session.AgentID), "agency") {
		return 0
	}
	const maxUnresolvedQuestionsPerTurn = 1
	opened := 0
	for _, goal := range ectx.Subgoals {
		if opened >= maxUnresolvedQuestionsPerTurn {
			break
		}
		trimmed := strings.TrimSpace(goal)
		if trimmed == "" {
			continue
		}
		// Do not record declines, acknowledgments, or bare internal IDs as
		// unresolved questions for the autonomy loop to inspect (P2).
		if !isCapturableUnresolvedQuestion(trimmed) {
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
			Str("signal", signal).
			Str("subgoal", trimmed).
			Str("category", "executive_write").
			Msg("executive unresolved_question opened")
	}
	return opened
}

// resolvePriorQuestions resolves prior unresolved questions on the active task
// when the turn completed structurally without tool failures.
func (in Ingestor) resolvePriorQuestions(ctx context.Context, session *session.Session, mm *agentmemory.Manager, taskID string, state *agentmemory.ExecutiveState, signal string) int {
	resolved := 0
	for _, q := range state.UnresolvedQuestions {
		if err := mm.ResolveQuestion(ctx, session.ID, taskID, q.ID); err != nil {
			log.Debug().Err(err).Msg("executive: resolve question failed")
			continue
		}
		resolved++
		log.Debug().
			Str("session", session.ID).
			Str("task", taskID).
			Str("signal", signal).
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
