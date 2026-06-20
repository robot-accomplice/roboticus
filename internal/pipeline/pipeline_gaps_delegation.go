// Code organization: part of package pipeline, split from pipeline_gaps.go (~500-line cap).
package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"roboticus/internal/db"
	"strings"

	"github.com/rs/zerolog/log"
)

// ── Delegation Execution ────────────────────────────────────────────────────
// Matches Rust's execute_delegation: orchestrate-subagents tool execution.

// DelegationOutcome captures the result of a delegation attempt, including
// partial results that should be threaded back to inference.
// Matches Rust's DelegatedExecutionResult.
type DelegationOutcome struct {
	// Content is the delegation result text. May be empty on failure.
	Content string
	// Turns is the number of ReAct loop turns used.
	Turns int
	// Complete indicates the delegation fully satisfied the request.
	// When false, the result should be threaded back to inference as
	// an initial tool observation (Rust: tool_results_acc seeding).
	Complete bool
	// Quality holds the output quality evaluation.
	Quality QualityResult
}

// executeDelegation attempts to execute delegated subtasks through the tool
// executor. Returns the delegation outcome with threading guidance.
//
// Rust parity (H8): On failure or partial success, the delegation result is
// NOT returned directly to the user. Instead, it's threaded back into the
// inference context as an initial "orchestrate-subagents" tool observation,
// so the main agent can incorporate delegation results into its response.
func (p *Pipeline) executeDelegation(ctx context.Context, session *Session, decomp *DecompositionResult, turnID string) *DelegationOutcome {
	if p.executor == nil || decomp == nil || len(decomp.Subtasks) == 0 {
		return nil
	}

	workflowID, workflowPrompt, orchestrationErr := p.prepareDelegationWorkflow(ctx, session, decomp)
	if orchestrationErr != nil {
		log.Warn().Err(orchestrationErr).Str("session", session.ID).Msg("delegation orchestration setup failed, threading error context to inference")
		errNote := fmt.Sprintf("Delegation attempted for %d subtasks but orchestration setup failed: %s", len(decomp.Subtasks), orchestrationErr.Error())
		return &DelegationOutcome{
			Content:  errNote,
			Complete: false,
			Quality:  QualityResult{Verdict: QualityRetry, Score: 0, Reason: "delegation orchestration setup failed"},
		}
	}
	if workflowPrompt != "" {
		session.AddSystemMessage(workflowPrompt)
	}

	// Run through the standard executor (which handles tool calls including
	// orchestrate-subagents if registered).
	result, turns, err := p.executor.RunLoop(ctx, session)
	if err != nil {
		if workflowID != "" {
			_ = p.markDelegationWorkflowFailed(ctx, workflowID, err.Error())
		}
		log.Warn().Err(err).Str("session", session.ID).Msg("delegation execution failed, threading error context to inference")
		// Thread the failure context back to inference rather than silently dropping.
		errNote := fmt.Sprintf("Delegation attempted for %d subtasks but failed: %s", len(decomp.Subtasks), err.Error())
		return &DelegationOutcome{
			Content:  errNote,
			Complete: false, // Thread back to inference.
			Quality:  QualityResult{Verdict: QualityRetry, Score: 0, Reason: "delegation failed"},
		}
	}

	// Evaluate delegation output quality (Rust: evaluate_output_heuristic).
	quality := evaluateOutputQuality(result, strings.Join(decomp.Subtasks, " "))
	if quality.Verdict == QualityRetry {
		// Retry once with quality feedback.
		session.AddSystemMessage("Your previous response was incomplete: " + quality.Reason + ". Please provide a complete response.")
		retryResult, retryTurns, retryErr := p.executor.RunLoop(ctx, session)
		if retryErr == nil {
			result = retryResult
			turns += retryTurns
			quality = evaluateOutputQuality(result, strings.Join(decomp.Subtasks, " "))
		} else if workflowID != "" {
			_ = p.markDelegationWorkflowFailed(ctx, workflowID, retryErr.Error())
		}
	}

	if workflowID != "" {
		if quality.Score >= 50 {
			// Enforce the work-product data-contract at completion (the result is
			// now known): a delegation whose subtasks produced only a chat answer is
			// NOT a board task — retire it so it never surfaces. A delegation that ran
			// a real work-product op (file write, deploy, etc.) is kept as a task.
			if delegationProducedWorkProduct(session) {
				_ = p.markDelegationWorkflowCompleted(ctx, workflowID, result)
			} else {
				_ = p.retireChatOnlyDelegationWorkflow(ctx, workflowID)
			}
		} else {
			_ = p.markDelegationWorkflowThreaded(ctx, workflowID, quality.Reason)
		}
	}

	// Record delegation outcome (background).
	if p.bgWorker != nil {
		sessionID := session.ID
		subtaskCount := len(decomp.Subtasks)
		p.bgWorker.Submit("recordDelegation", func(bgCtx context.Context) {
			p.recordDelegationOutcome(bgCtx, sessionID, turnID, subtaskCount, quality)
		})
	}

	return &DelegationOutcome{
		Content:  result,
		Turns:    turns,
		Complete: quality.Score >= 50, // Rust: complete when quality passes threshold.
		Quality:  quality,
	}
}

func (p *Pipeline) prepareDelegationWorkflow(ctx context.Context, session *Session, decomp *DecompositionResult) (workflowID string, prompt string, err error) {
	if p.store == nil {
		return "", buildLegacyDelegationPrompt(decomp.Subtasks), nil
	}
	repo := db.NewSubagentOrchestrationRepository(p.store)
	spec := db.OrchestrationPlanSpec{
		WorkflowName: firstNonEmptyString("Delegated workflow"),
		Pattern:      db.OrchestrationPatternFanOut,
		RequestedBy:  strings.TrimSpace(firstNonEmptyString(session.AgentName, session.AgentID)),
		Subtasks:     make([]db.OrchestrationSubtaskSpec, 0, len(decomp.Subtasks)),
	}
	for _, subtask := range decomp.Subtasks {
		spec.Subtasks = append(spec.Subtasks, db.OrchestrationSubtaskSpec{
			Description: strings.TrimSpace(subtask),
		})
	}
	workflow, err := repo.CreateWorkflow(ctx, spec)
	if err != nil {
		return "", "", err
	}
	return workflow.WorkflowID, buildDelegationPlanPrompt(workflow), nil
}

func (p *Pipeline) markDelegationWorkflowThreaded(ctx context.Context, workflowID, summary string) error {
	if p.store == nil || workflowID == "" {
		return nil
	}
	return db.NewSubagentOrchestrationRepository(p.store).MarkThreadedToInference(ctx, workflowID, summary)
}

func (p *Pipeline) markDelegationWorkflowCompleted(ctx context.Context, workflowID, summary string) error {
	if p.store == nil || workflowID == "" {
		return nil
	}
	return db.NewSubagentOrchestrationRepository(p.store).MarkCompleted(ctx, workflowID, summarizeDelegationResult(summary))
}

func (p *Pipeline) retireChatOnlyDelegationWorkflow(ctx context.Context, workflowID string) error {
	if p.store == nil || workflowID == "" {
		return nil
	}
	return db.NewSubagentOrchestrationRepository(p.store).RetireChatOnlyWorkflow(ctx, workflowID)
}

func (p *Pipeline) markDelegationWorkflowFailed(ctx context.Context, workflowID, errMsg string) error {
	if p.store == nil || workflowID == "" {
		return nil
	}
	return db.NewSubagentOrchestrationRepository(p.store).MarkFailed(ctx, workflowID, errMsg)
}

func buildLegacyDelegationPrompt(subtasks []string) string {
	var sb strings.Builder
	sb.WriteString("Execute the following subtasks:\n")
	for i, st := range subtasks {
		fmt.Fprintf(&sb, "%d. %s\n", i+1, st)
	}
	return sb.String()
}

func buildDelegationPlanPrompt(workflow *db.OrchestrationWorkflow) string {
	if workflow == nil {
		return ""
	}
	payload, _ := json.Marshal(workflow)
	var sb strings.Builder
	sb.WriteString("[Delegation Plan]\n")
	sb.WriteString("The runtime has created a bounded subagent orchestration workflow.\n")
	sb.WriteString("Use the assignments below as the authoritative delegation artifact.\n")
	for i, assignment := range workflow.Assignments {
		fmt.Fprintf(&sb, "%d. %s -> %s (%s)\n",
			i+1,
			assignment.Description,
			assignment.AssignedSubagent,
			assignment.AssignmentReason,
		)
	}
	sb.WriteString("Workflow artifact JSON:\n")
	sb.WriteString(string(payload))
	return sb.String()
}

func summarizeDelegationResult(result string) string {
	result = strings.TrimSpace(result)
	if len(result) <= 240 {
		return result
	}
	return result[:237] + "..."
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// recordDelegationOutcome persists delegation metrics to the database.
func (p *Pipeline) recordDelegationOutcome(ctx context.Context, sessionID, turnID string, subtaskCount int, quality QualityResult) {
	if p.store == nil {
		return
	}
	_, err := p.store.ExecContext(ctx,
		`INSERT OR IGNORE INTO delegation_outcomes (id, session_id, turn_id, subtask_count, pattern, quality_score, created_at)
		 VALUES (?, ?, ?, ?, 'fan-out', ?, datetime('now'))`,
		db.NewID(), sessionID, turnID, subtaskCount, quality.Score,
	)
	if err != nil {
		log.Warn().Err(err).Msg("failed to record delegation outcome")
	}
}
