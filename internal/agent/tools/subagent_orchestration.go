package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

// OrchestrateSubagentsTool creates a bounded, persisted subagent orchestration
// workflow on the live runtime path and executes each assigned subagent in an
// isolated child ReAct loop when a SubagentRunner is wired (KOP-314).
type OrchestrateSubagentsTool struct{}

func (t *OrchestrateSubagentsTool) Name() string { return "orchestrate-subagents" }
func (t *OrchestrateSubagentsTool) Description() string {
	return "Create a bounded multi-subagent workflow, execute assigned enabled subagents in isolated child loops, and return their summaries and diagnostics."
}
func (t *OrchestrateSubagentsTool) Risk() RiskLevel { return RiskDangerous }
func (t *OrchestrateSubagentsTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type":"object",
		"properties":{
			"workflow_name":{"type":"string","description":"Short workflow name"},
			"pattern":{"type":"string","description":"One of: sequential, parallel, fan_out_fan_in, handoff"},
			"subtasks":{
				"type":"array",
				"description":"Bounded list of subtasks to orchestrate",
				"items":{
					"type":"object",
					"properties":{
						"description":{"type":"string"},
						"required_skills":{"type":"array","items":{"type":"string"}},
						"preferred_subagent":{"type":"string"},
						"model":{"type":"string"}
					},
					"required":["description"]
				}
			}
		},
		"required":["subtasks"]
	}`)
}

func (t *OrchestrateSubagentsTool) Execute(ctx context.Context, params string, tctx *Context) (*Result, error) {
	if tctx.Store == nil {
		return nil, fmt.Errorf("database store not available")
	}
	if tctx.DelegationDepth >= 1 {
		return nil, fmt.Errorf("subagent delegation depth limit reached (max depth 1)")
	}

	isSubagent, err := db.IsSubagentName(ctx, tctx.Store, firstNonEmpty(tctx.AgentID, tctx.AgentName))
	if err != nil {
		return nil, err
	}
	if isSubagent {
		return nil, fmt.Errorf("subagents may not orchestrate other subagents directly")
	}

	var args struct {
		WorkflowName string `json:"workflow_name"`
		Pattern      string `json:"pattern"`
		Subtasks     []struct {
			Description       string   `json:"description"`
			RequiredSkills    []string `json:"required_skills"`
			PreferredSubagent string   `json:"preferred_subagent"`
			Model             string   `json:"model"`
		} `json:"subtasks"`
	}
	if err := json.Unmarshal([]byte(params), &args); err != nil {
		return nil, fmt.Errorf("invalid parameters: %w", err)
	}
	if len(args.Subtasks) == 0 {
		return nil, fmt.Errorf("subtasks are required")
	}

	spec := db.OrchestrationPlanSpec{
		WorkflowName: strings.TrimSpace(args.WorkflowName),
		Pattern:      strings.TrimSpace(args.Pattern),
		RequestedBy:  strings.TrimSpace(firstNonEmpty(tctx.AgentName, tctx.AgentID)),
		Subtasks:     make([]db.OrchestrationSubtaskSpec, 0, len(args.Subtasks)),
	}
	for _, subtask := range args.Subtasks {
		spec.Subtasks = append(spec.Subtasks, db.OrchestrationSubtaskSpec{
			Description:       strings.TrimSpace(subtask.Description),
			RequiredSkills:    subtask.RequiredSkills,
			PreferredSubagent: strings.TrimSpace(subtask.PreferredSubagent),
			Model:             strings.TrimSpace(subtask.Model),
		})
	}

	repo := db.NewSubagentOrchestrationRepository(tctx.Store)
	workflow, err := repo.CreateWorkflow(ctx, spec)
	if err != nil {
		return nil, err
	}

	if tctx.SubagentRunner == nil {
		const notExecuted = "subagent orchestration is plan-only on this build: no executor runs the assignments. Perform the subtasks yourself; do NOT assume a subagent completed them."
		if mErr := repo.MarkFailed(ctx, workflow.WorkflowID, notExecuted); mErr != nil {
			log.Warn().Err(mErr).Str("workflow", workflow.WorkflowID).Msg("orchestrate-subagents: could not mark plan-only workflow terminal")
		}
		data, _ := json.Marshal(map[string]any{
			"workflow": workflow,
			"created":  true,
			"executed": false,
			"note":     notExecuted,
		})
		return &Result{Output: string(data)}, nil
	}

	if err := repo.MarkThreadedToInference(ctx, workflow.WorkflowID, "executing isolated child subagent loops"); err != nil {
		log.Warn().Err(err).Str("workflow", workflow.WorkflowID).Msg("orchestrate-subagents: could not mark workflow in_progress")
	}

	results, suspendedErr := executeWorkflowAssignments(ctx, tctx, workflow, spec.Subtasks, repo)
	if suspendedErr != nil {
		return nil, suspendedErr
	}

	var failedCount int
	summaryLines := make([]string, 0, len(results))
	for i, res := range results {
		if res == nil {
			failedCount++
			continue
		}
		if i < len(workflow.Assignments) {
			workflow.Assignments[i].Status = res.Status
		}
		if res.Status == "failed" {
			failedCount++
		}
		summaryLines = append(summaryLines, fmt.Sprintf("[%s (%s)]: %s", res.SubagentName, res.Status, strings.TrimSpace(res.Summary)))
	}

	workflowStatus := "completed"
	if failedCount > 0 {
		workflowStatus = "failed"
	}
	workflow.Status = workflowStatus
	if err := repo.FinalizeWorkflowStatus(ctx, workflow.WorkflowID, workflowStatus, strings.Join(summaryLines, "\n")); err != nil {
		log.Warn().Err(err).Str("workflow", workflow.WorkflowID).Msg("orchestrate-subagents: could not finalize workflow status")
	}

	data, _ := json.Marshal(map[string]any{
		"workflow": workflow,
		"created":  true,
		"executed": true,
		"results":  results,
	})
	return &Result{Output: string(data)}, nil
}

func executeWorkflowAssignments(
	ctx context.Context,
	tctx *Context,
	workflow *db.OrchestrationWorkflow,
	subtasks []db.OrchestrationSubtaskSpec,
	repo *db.SubagentOrchestrationRepository,
) ([]*SubagentRunResult, error) {
	n := len(workflow.Assignments)
	results := make([]*SubagentRunResult, n)

	modelOverride := func(i int) string {
		if i < len(subtasks) {
			return strings.TrimSpace(subtasks[i].Model)
		}
		return ""
	}

	runOne := func(i int, priorSummary string) (*SubagentRunResult, error) {
		assignment := workflow.Assignments[i]
		taskPrompt := assignment.Description
		if priorSummary != "" {
			taskPrompt = fmt.Sprintf("%s\n\nContext from previous subtask:\n%s", taskPrompt, priorSummary)
		}
		res, err := tctx.SubagentRunner.RunSubagent(ctx, SubagentRunRequest{
			SubagentName:     assignment.AssignedSubagent,
			Task:             taskPrompt,
			ModelOverride:    modelOverride(i),
			ParentSessionID:  tctx.SessionID,
			ParentToolCallID: tctx.ToolCallID,
			ParentAuthority:  tctx.Authority,
			Workspace:        tctx.Workspace,
			AllowedPaths:     tctx.AllowedPaths,
			Channel:          tctx.Channel,
			RecipientID:      tctx.RecipientID,
			Depth:            tctx.DelegationDepth,
		})
		if errors.Is(err, ErrSubagentSuspended) {
			if res != nil {
				_ = repo.RecordSubtaskOutcome(ctx, workflow.WorkflowID, assignment.OutcomeID, assignment.AssignedSubagent, "suspended", res.Summary, "", res.DurationMs, res.ChildSessionID, res.Model, res.TurnsUsed, res.ToolCalls)
			}
			return res, err
		}
		if res == nil {
			errMsg := "subagent execution failed"
			if err != nil {
				errMsg = err.Error()
			}
			res = &SubagentRunResult{
				SubagentName: assignment.AssignedSubagent,
				Status:       "failed",
				Error:        errMsg,
			}
		} else if err != nil && res.Error == "" {
			res.Error = err.Error()
			if res.Status == "" || res.Status == "completed" {
				res.Status = "failed"
			}
		}
		if rErr := repo.RecordSubtaskOutcome(
			ctx, workflow.WorkflowID, assignment.OutcomeID, assignment.AssignedSubagent,
			res.Status, res.Summary, res.Error, res.DurationMs,
			res.ChildSessionID, res.Model, res.TurnsUsed, res.ToolCalls,
		); rErr != nil {
			log.Warn().Err(rErr).Str("workflow", workflow.WorkflowID).Str("outcome", assignment.OutcomeID).Msg("orchestrate-subagents: could not record subtask outcome")
		}
		return res, nil
	}

	isSequential := workflow.Pattern == db.OrchestrationPatternSequential || workflow.Pattern == db.OrchestrationPatternHandoff
	if isSequential || n <= 1 {
		var priorSummary string
		for i := 0; i < n; i++ {
			res, err := runOne(i, priorSummary)
			results[i] = res
			if errors.Is(err, ErrSubagentSuspended) {
				return results, err
			}
			if res != nil && strings.TrimSpace(res.Summary) != "" {
				priorSummary = res.Summary
			}
		}
		return results, nil
	}

	limit := tctx.SubagentRunner.MaxConcurrency()
	if limit <= 0 {
		limit = 3
	}
	if limit > n {
		limit = n
	}
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var suspendedErr error

	for i := 0; i < n; i++ {
		wg.Add(1)
		sem <- struct{}{}
		go func(idx int) {
			defer wg.Done()
			defer func() { <-sem }()
			res, err := runOne(idx, "")
			mu.Lock()
			results[idx] = res
			if errors.Is(err, ErrSubagentSuspended) && suspendedErr == nil {
				suspendedErr = err
			}
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	return results, suspendedErr
}
