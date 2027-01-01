// Code organization: part of package pipeline, split from post_turn.go (~500-line cap).
package posturn

import (
	"context"
	"strings"

	"roboticus/internal/agent"
	agentmemory "roboticus/internal/agent/memory"
	"roboticus/internal/session"
	"roboticus/internal/textutil"

	"github.com/rs/zerolog/log"
)

// assumptionMarkers are phrases that frequently precede an explicit
// assumption in natural-language text. The scan is case-insensitive.
var assumptionMarkers = []string{
	"assuming that ",
	"i'll assume ",
	"i will assume ",
	"i am assuming ",
	"i'm assuming ",
	"my assumption is that ",
	"we assume ",
	"assuming ",
	"presuming that ",
	"presumably, ",
	"if we assume ",
	"based on the assumption that ",
}

// extractAssumptions scans a response for explicit assumption markers and
// returns the clause following each marker. Returned clauses are deduplicated
// and trimmed to sentence-length content.
func extractAssumptions(response string) []string {
	lower := strings.ToLower(response)
	seen := make(map[string]struct{})
	var out []string
	for _, marker := range assumptionMarkers {
		start := 0
		for {
			idx := strings.Index(lower[start:], marker)
			if idx < 0 {
				break
			}
			abs := start + idx + len(marker)
			if abs >= len(response) {
				break
			}
			// Skip word-boundary false positives (e.g., "reassuming").
			if idx > 0 {
				prev := lower[start+idx-1]
				if (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9') {
					start = abs
					continue
				}
			}
			clause := extractAssumptionClause(response[abs:])
			if clause != "" {
				key := strings.ToLower(strings.TrimSpace(clause))
				if _, ok := seen[key]; !ok {
					seen[key] = struct{}{}
					out = append(out, clause)
				}
			}
			start = abs
		}
	}
	return out
}

// extractAssumptionClause returns the clause following an assumption marker,
// bounded by sentence-ending punctuation or a newline.
func extractAssumptionClause(rest string) string {
	end := len(rest)
	for i, r := range rest {
		if r == '.' || r == '\n' || r == '!' || r == '?' || r == ';' {
			end = i
			break
		}
	}
	clause := strings.TrimSpace(rest[:end])
	if clause == "" || len(clause) < 4 {
		return ""
	}
	// Avoid picking up purely modal leftovers like "we are" after "assuming".
	if len(clause) > 200 {
		clause = textutil.TruncateBytes(clause, 200)
	}
	return clause
}

// detectAndPersistProcedures uses LearningExtractor's sliding-window procedure
// detection to find recurring multi-step tool sequences and persist them.
// This wires the full agent.LearningExtractor into production.
func (in Ingestor) detectAndPersistProcedures(ctx context.Context, turnID string, session *session.Session) {
	if in.Store == nil {
		return
	}

	msgs := session.Messages()
	if len(msgs) < 3 {
		return
	}

	// Build tool call records from session messages.
	var calls []agent.ToolCallRecord
	for i, msg := range msgs {
		if msg.Role == "assistant" && len(msg.ToolCalls) > 0 {
			for _, tc := range msg.ToolCalls {
				success := true
				if i+1 < len(msgs) && msgs[i+1].Role == "tool" {
					result := strings.ToLower(msgs[i+1].Content)
					success = !strings.HasPrefix(result, "error") &&
						!strings.HasPrefix(result, "failed") &&
						!strings.HasPrefix(result, `{"error`)
				}
				calls = append(calls, agent.ToolCallRecord{
					ToolName: tc.Function.Name,
					Success:  success,
				})
			}
		}
	}

	if len(calls) < 3 {
		return
	}

	// Use the full LearningExtractor for sliding-window detection.
	extractor := agent.NewLearningExtractor()
	candidates := extractor.DetectCandidateProcedures(calls)

	for _, proc := range candidates {
		agent.PersistLearnedSkill(ctx, in.Store, proc)
		log.Debug().Str("procedure", strings.Join(proc.Steps, "-")).Int("count", proc.Count).
			Msg("procedure detection: persisted learned skill")

		// Promote repeatedly-observed procedures into a reusable workflow
		// record so procedural retrieval can surface them with steps and
		// metadata instead of only a tool-stat rollup.
		if proc.Count >= 3 {
			in.PromoteProcedureToWorkflow(ctx, turnID, session, proc)
		}
	}
}

// promoteProcedureToWorkflow records a detected tool chain as a reusable
// workflow in procedural_memory. The session ID is written into the
// success_evidence list so operators can audit which run confirmed the
// promotion. Failures on the promotion path are logged but non-fatal — the
// learned_skills row is already persisted by the time we get here.
func (in Ingestor) PromoteProcedureToWorkflow(ctx context.Context, turnID string, session *session.Session, proc agent.Procedure) {
	if in.Store == nil {
		return
	}
	name := strings.Join(proc.Steps, " → ")
	if name == "" {
		return
	}

	// Derive richer contextual metadata so the promoted workflow is more than
	// a step list — operators need to see why this workflow is worth
	// recalling and what has gone wrong with it historically.
	errorModes := extractErrorModesFromSession(session, proc.Steps)
	preconditions := extractPreconditionsFromSession(session)
	contextTags := []string{"auto_promoted", "tool_chain"}
	if intent := session.TaskIntent(); intent != "" {
		contextTags = append(contextTags, "intent:"+intent)
	}
	if complexity := session.TaskComplexity(); complexity != "" {
		contextTags = append(contextTags, "complexity:"+complexity)
	}

	mm := agentmemory.NewManager(agentmemory.DefaultConfig(), in.Store)
	if err := mm.RecordWorkflow(ctx, agentmemory.Workflow{
		Name:          name,
		Steps:         append([]string(nil), proc.Steps...),
		Preconditions: preconditions,
		ErrorModes:    errorModes,
		Category:      agentmemory.WorkflowCategoryWorkflow,
		Confidence:    0.75,
		ContextTags:   contextTags,
	}); err != nil {
		log.Debug().Err(err).Str("workflow", name).Msg("workflow: promotion failed")
		return
	}
	evidence := session.ID
	if err := mm.RecordWorkflowSuccess(ctx, name, evidence); err != nil {
		log.Debug().Err(err).Str("workflow", name).Msg("workflow: success record failed")
		return
	}
	log.Info().
		Str("workflow", name).
		Int("count", proc.Count).
		Str("session", session.ID).
		Str("category", "workflow_promoted").
		Msg("procedure promoted to workflow")
	in.Diag.AppendEvent(ctx, turnID, "procedural_knowledge_promoted", "ok",
		"reusable procedural knowledge promoted for future retrieval",
		"The system promoted a repeated workflow into reusable knowledge for future tasks.",
		map[string]any{
			"workflow_name":    name,
			"support_count":    proc.Count,
			"steps":            append([]string(nil), proc.Steps...),
			"promotion_target": "procedural_memory.workflow",
		},
	)
}

func countOutcomePatterns(patterns []agentmemory.EpisodeOutcomePattern, outcome string) int {
	count := 0
	for _, pattern := range patterns {
		if strings.EqualFold(strings.TrimSpace(pattern.Outcome), outcome) {
			count++
		}
	}
	return count
}

func outcomePatternStrings(patterns []agentmemory.EpisodeOutcomePattern) []string {
	if len(patterns) == 0 {
		return nil
	}
	out := make([]string, 0, len(patterns))
	for _, pattern := range patterns {
		outcome := strings.TrimSpace(pattern.Outcome)
		kind := strings.TrimSpace(pattern.Kind)
		value := strings.TrimSpace(pattern.Value)
		if outcome == "" || kind == "" || value == "" {
			continue
		}
		out = append(out, outcome+":"+kind+":"+value)
	}
	return out
}

// truncatePreview truncates text for storage as a content preview. maxLen is a
// byte budget; the cut backs off to a UTF-8 rune boundary so a multibyte rune
// (emoji, CJK, accented text) is never split — a raw byte slice produced invalid
// UTF-8 that broke the sqlite reader and the memory-grounding persistence query.
func TruncatePreview(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return textutil.TruncateBytes(s, maxLen) + "..."
}
