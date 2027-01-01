package tools

import (
	"context"
	"errors"

	"roboticus/internal/core"
)

// ErrSubagentSuspended is returned when an isolated child subagent hits an async approval gate
// and yields its turn. The parent ReAct loop detects it via errors.Is and parks the parent turn.
var ErrSubagentSuspended = errors.New("subagent turn suspended awaiting approval")

// SubagentRunRequest carries the bounded parameters for running a single roster subagent
// in an isolated child ReAct loop (KOP-314).
type SubagentRunRequest struct {
	SubagentName     string
	Task             string
	ModelOverride    string
	ParentSessionID  string
	ParentToolCallID string
	ParentAuthority  core.AuthorityLevel
	Workspace        string
	AllowedPaths     []string
	Channel          string
	RecipientID      string
	Depth            int
}

// SubagentRunResult is the summary-only return from an isolated child subagent run.
// The child's full transcript is persisted under ChildSessionID; only the summary and
// diagnostics cross back into the parent turn's context.
type SubagentRunResult struct {
	SubagentName   string `json:"subagent_name"`
	ChildSessionID string `json:"child_session_id"`
	Model          string `json:"model"`
	Status         string `json:"status"` // "completed", "truncated", "failed", "suspended"
	Summary        string `json:"summary"`
	Error          string `json:"error,omitempty"`
	TurnsUsed      int    `json:"turns_used"`
	ToolCalls      int    `json:"tool_calls"`
	DurationMs     int64  `json:"duration_ms"`
}

// SubagentRunner executes a named roster subagent in an isolated child loop.
// Defined in package tools to avoid an import cycle with package agent.
type SubagentRunner interface {
	RunSubagent(ctx context.Context, req SubagentRunRequest) (*SubagentRunResult, error)
	MaxConcurrency() int
}
