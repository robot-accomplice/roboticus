package routes

import "roboticus/internal/llm"

// agentMessageRequest is the JSON body for POST /api/agent/message.
// Fields align with the Rust reference request schema.
type agentMessageRequest struct {
	Content      string            `json:"content"`
	ContentParts []llm.ContentPart `json:"content_parts,omitempty"`
	SessionID    string            `json:"session_id,omitempty"`
	TurnID       string            `json:"turn_id,omitempty"`
	AgentID      string            `json:"agent_id,omitempty"`
	Model        string            `json:"model,omitempty"`
	Channel      string            `json:"channel,omitempty"`
	SenderID     string            `json:"sender_id,omitempty"`
	PeerID       string            `json:"peer_id,omitempty"`
	GroupID      string            `json:"group_id,omitempty"`
	IsGroup      bool              `json:"is_group,omitempty"`
	// NoCache is accepted for wire compatibility and ignored: the semantic
	// response cache was removed in v1.1.1 (answers are never replayed).
	NoCache            bool  `json:"no_cache,omitempty"`
	NoEscalate         bool  `json:"no_escalate,omitempty"`
	ExecutionTimeoutMs int64 `json:"execution_timeout_ms,omitempty"`
	ModelCallTimeoutMs int64 `json:"model_call_timeout_ms,omitempty"`
	// DryRun runs the turn on pipeline.PresetTest: persona skills dispatch, and every
	// tool that is not read-only is blocked.
	DryRun bool `json:"dry_run,omitempty"`
}

// agentMessageResponse wraps the pipeline Outcome with Rust-parity response fields.
type agentMessageResponse struct {
	SessionID          string  `json:"session_id"`
	MessageID          string  `json:"message_id"`
	TurnID             string  `json:"turn_id,omitempty"`
	Content            string  `json:"content"`
	Model              string  `json:"model,omitempty"`
	TokensIn           int     `json:"tokens_in,omitempty"`
	TokensOut          int     `json:"tokens_out,omitempty"`
	ReactTurns         int     `json:"react_turns,omitempty"`
	TokensSaved        int     `json:"tokens_saved,omitempty"`
	Cost               float64 `json:"cost,omitempty"`
	ModelShiftFrom     string  `json:"model_shift_from,omitempty"`
	ModelShiftTo       string  `json:"model_shift_to,omitempty"`
	ModelShiftWarning  string  `json:"model_shift_warning,omitempty"`
	ModelShiftDegraded bool    `json:"model_shift_degraded,omitempty"`
	UserMessageID      string  `json:"user_message_id,omitempty"`
	AssistantMessageID string  `json:"assistant_message_id,omitempty"`
	// ContentOrigin is empty for a normal model answer and set when Content was
	// written by the framework instead of the model (see
	// pipeline.ContentOriginFrameworkFailureNotice). Consumers that grade response
	// text must refuse to grade a turn that carries this, because the text is ours,
	// not the model's (KOP-189 (#437)).
	ContentOrigin string `json:"content_origin,omitempty"`
}
