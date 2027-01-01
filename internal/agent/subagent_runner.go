package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// SubagentRunnerDeps bundles the shared runtime dependencies used to spawn isolated
// child ReAct loops for roster subagents (KOP-314).
type SubagentRunnerDeps struct {
	LLM         llm.Completer
	Tools       *ToolRegistry
	Recorder    ToolCallRecorder
	Policy      *policy.Engine
	Approvals   *policy.ApprovalManager
	Injection   *InjectionDetector
	Store       *db.Store
	Embedder    *llm.EmbeddingClient
	Browser     agenttools.BrowserActuator
	Identity    agenttools.IdentityResolver
	BaseLoopCfg LoopConfig
	BasePrompt  PromptConfig
	Config      core.SubagentsConfig
	ContextCfg  ContextConfig
}

// SubagentRunnerImpl executes a named roster subagent in an isolated child session
// and ReAct loop with registry-enforced tool allow-listing, bounded concurrency,
// iteration and wall-clock caps, depth cap = 1, and approval propagation.
type SubagentRunnerImpl struct {
	deps SubagentRunnerDeps
	sem  chan struct{}
}

// NewSubagentRunner constructs a bounded isolated subagent runner.
func NewSubagentRunner(deps SubagentRunnerDeps) *SubagentRunnerImpl {
	concurrency := deps.Config.EffectiveMaxConcurrency()
	return &SubagentRunnerImpl{
		deps: deps,
		sem:  make(chan struct{}, concurrency),
	}
}

// MaxConcurrency returns the configured concurrency bound for parallel subagent execution.
func (r *SubagentRunnerImpl) MaxConcurrency() int {
	return r.deps.Config.EffectiveMaxConcurrency()
}

// RunSubagent executes a single roster subagent in a fresh, isolated child loop.
func (r *SubagentRunnerImpl) RunSubagent(ctx context.Context, req agenttools.SubagentRunRequest) (*agenttools.SubagentRunResult, error) {
	start := time.Now()
	maxDepth := r.deps.Config.EffectiveMaxDepth()
	if req.Depth >= maxDepth {
		return &agenttools.SubagentRunResult{
			SubagentName: req.SubagentName,
			Status:       "failed",
			Error:        fmt.Sprintf("subagent delegation depth limit reached (max depth %d)", maxDepth),
			DurationMs:   time.Since(start).Milliseconds(),
		}, fmt.Errorf("subagent delegation depth limit reached (max depth %d)", maxDepth)
	}
	if r.deps.Store == nil {
		return nil, fmt.Errorf("subagent runner requires database store")
	}
	if r.deps.LLM == nil {
		return nil, fmt.Errorf("subagent runner requires LLM completer")
	}

	// Acquire bounded concurrency slot.
	select {
	case r.sem <- struct{}{}:
		defer func() { <-r.sem }()
	case <-ctx.Done():
		return &agenttools.SubagentRunResult{
			SubagentName: req.SubagentName,
			Status:       "failed",
			Error:        ctx.Err().Error(),
			DurationMs:   time.Since(start).Milliseconds(),
		}, ctx.Err()
	}

	spec, err := db.NewSubagentCompositionRepository(r.deps.Store).GetByName(ctx, req.SubagentName)
	if err != nil {
		return nil, fmt.Errorf("load subagent %q: %w", req.SubagentName, err)
	}
	if spec == nil {
		return nil, fmt.Errorf("subagent %q not found", req.SubagentName)
	}
	if !spec.Enabled {
		return nil, fmt.Errorf("subagent %q is disabled", req.SubagentName)
	}

	effectiveModel := strings.TrimSpace(req.ModelOverride)
	if effectiveModel == "" {
		effectiveModel = strings.TrimSpace(spec.Model)
	}

	// Structural tool scoping: build a filtered child registry containing ONLY allowed tools,
	// with orchestration/composition tools unconditionally removed.
	childTools := r.deps.Tools.FilterForSubagent(spec.AllowedTools)

	// Fresh empty child session with authority capped at parent authority.
	childSessionID := uuid.NewString()
	childAuthority := req.ParentAuthority
	if childAuthority > core.AuthorityOperator {
		childAuthority = core.AuthorityOperator
	}
	childSess := NewSession(childSessionID, spec.Name, spec.DisplayName)
	childSess.Workspace = req.Workspace
	childSess.AllowedPaths = append([]string(nil), req.AllowedPaths...)
	childSess.Channel = req.Channel
	childSess.ReplyRecipient = req.RecipientID
	childSess.ScopeKey = "subagent:" + childSessionID
	childSess.Authority = childAuthority
	childSess.AddUserMessage(req.Task)

	// Persist child session row linked to parent session & tool call, plus initial user turn.
	sessRepo := db.NewSessionRepository(r.deps.Store)
	if err := sessRepo.CreateChildSession(ctx, childSessionID, spec.Name, childSess.ScopeKey, req.ParentSessionID, req.ParentToolCallID, effectiveModel); err != nil {
		return nil, fmt.Errorf("create child session: %w", err)
	}
	turnID := uuid.NewString()
	if err := sessRepo.StoreUserTurn(ctx, db.UserMessage{
		ID:        uuid.NewString(),
		SessionID: childSessionID,
		Content:   req.Task,
	}, turnID); err != nil {
		return nil, fmt.Errorf("store child user turn: %w", err)
	}

	// Build isolated child context with subagent identity, description, fixed skills, and filtered tools.
	ctxCfg := r.deps.ContextCfg
	if ctxCfg.MaxTokens <= 0 {
		ctxCfg = DefaultContextConfig()
	}
	cb := NewContextBuilder(ctxCfg)
	cb.SetSystemPrompt(buildChildSystemPrompt(spec))
	toolDefs := childTools.ToolDefs()
	cb.SetTools(toolDefs)
	childSess.SetSelectedToolDefs(toolDefs)

	// Bounded child loop configuration: iteration cap, wall-clock timeout, depth = parent + 1.
	timeout := time.Duration(r.deps.Config.EffectiveTimeoutSeconds()) * time.Second
	childLoopCfg := r.deps.BaseLoopCfg
	if childLoopCfg.IdleThreshold <= 0 {
		childLoopCfg.IdleThreshold = DefaultLoopConfig().IdleThreshold
	}
	if childLoopCfg.LoopWindow <= 0 {
		childLoopCfg.LoopWindow = DefaultLoopConfig().LoopWindow
	}
	childLoopCfg.MaxTurns = r.deps.Config.EffectiveMaxIterations()
	childLoopCfg.MaxLoopDuration = timeout

	childLoop := NewLoop(childLoopCfg, LoopDeps{
		LLM:             r.deps.LLM,
		Tools:           childTools,
		Recorder:        r.deps.Recorder,
		Policy:          r.deps.Policy,
		Approvals:       r.deps.Approvals,
		Injection:       r.deps.Injection,
		Context:         cb,
		Store:           r.deps.Store,
		Embedder:        r.deps.Embedder,
		Browser:         r.deps.Browser,
		Identity:        r.deps.Identity,
		DelegationDepth: req.Depth + 1,
		// SubagentRunner intentionally nil: child loops cannot spawn further subagents.
	})

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if effectiveModel != "" {
		runCtx = core.WithModelOverride(runCtx, effectiveModel)
	}

	content, runErr := childLoop.Run(runCtx, childSess)
	durationMs := time.Since(start).Milliseconds()
	turnsUsed := childLoop.TurnCount()
	if errors.Is(runErr, ErrMaxTurns) && turnsUsed > childLoopCfg.MaxTurns {
		turnsUsed = childLoopCfg.MaxTurns
	}
	toolCalls := len(childLoop.traceEntries)

	res := &agenttools.SubagentRunResult{
		SubagentName:   spec.Name,
		ChildSessionID: childSessionID,
		Model:          effectiveModel,
		Summary:        strings.TrimSpace(content),
		TurnsUsed:      turnsUsed,
		ToolCalls:      toolCalls,
		DurationMs:     durationMs,
	}

	// Persist final assistant transcript if non-empty.
	if res.Summary != "" {
		_ = sessRepo.StoreAssistantReply(ctx, uuid.NewString(), childSessionID, res.Summary, "", childSess.TurnOutsideAuthorSource())
	}

	if errors.Is(runErr, ErrTurnSuspended) {
		res.Status = "suspended"
		return res, fmt.Errorf("%w: child %s (%s)", agenttools.ErrSubagentSuspended, spec.Name, childSessionID)
	}
	if errors.Is(runErr, ErrMaxTurns) || errors.Is(runErr, context.DeadlineExceeded) || isTruncatedReason(childLoop.DoneReason()) {
		res.Status = "truncated"
		if runErr != nil {
			res.Error = runErr.Error()
		}
		return res, nil
	}
	if runErr != nil {
		res.Status = "failed"
		res.Error = runErr.Error()
		return res, nil
	}

	res.Status = "completed"
	return res, nil
}

func buildChildSystemPrompt(spec *db.SubagentSpec) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are %s (subagent %q), executing a delegated subtask in an isolated session.\n", spec.DisplayName, spec.Name)
	if desc := strings.TrimSpace(spec.Description); desc != "" {
		fmt.Fprintf(&b, "Role: %s\n", desc)
	}
	if len(spec.FixedSkills) > 0 {
		fmt.Fprintf(&b, "Assigned skills: %s\n", strings.Join(spec.FixedSkills, ", "))
	}
	b.WriteString("Use only the tools available to you. Return a concise, factual summary of your findings or work product.")
	return b.String()
}

func isTruncatedReason(reason string) bool {
	lower := strings.ToLower(strings.TrimSpace(reason))
	return strings.Contains(lower, "max turns") || strings.Contains(lower, "deadline") || strings.Contains(lower, "timeout")
}
