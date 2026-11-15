package policy

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// ToolClassification indicates how a tool should be treated by the approval system.
type ToolClassification int

const (
	ToolSafe    ToolClassification = iota // Execute without approval
	ToolGated                             // Requires human approval before execution
	ToolBlocked                           // Never allowed
)

// ApprovalStatus tracks the lifecycle of an approval request.
type ApprovalStatus string

const (
	ApprovalPending  ApprovalStatus = "pending"
	ApprovalApproved ApprovalStatus = "approved"
	ApprovalDenied   ApprovalStatus = "denied"
	ApprovalTimedOut ApprovalStatus = "timed_out"
)

// ApprovalRequest represents a pending approval for a gated tool call.
type ApprovalRequest struct {
	ID        string         `json:"id"`
	ToolName  string         `json:"tool_name"`
	ToolInput string         `json:"tool_input"`
	SessionID string         `json:"session_id"`
	TurnID    string         `json:"turn_id"`
	Status    ApprovalStatus `json:"status"`
	// MatchedRule names the [[approvals.rules]] entry that asked for this approval, empty when
	// the gated_tools name list did. Without it an operator reading the queue cannot tell WHICH
	// of several rules stopped a call, and cannot tell a rule that is working from one that is
	// too wide.
	MatchedRule string     `json:"matched_rule,omitempty"`
	Operator    string     `json:"operator,omitempty"`
	Reason      string     `json:"reason,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	DecidedAt   *time.Time `json:"decided_at,omitempty"`
	TimeoutAt   time.Time  `json:"timeout_at"`
	// done is closed exactly once, when the request leaves Pending (approved, denied,
	// or timed out). It drives Wait so a blocked turn resumes the instant an operator
	// decides, without polling. Unexported: never serialized.
	done chan struct{}
}

// ApprovalsConfig controls the approval system.
type ApprovalsConfig struct {
	Enabled        bool     `toml:"enabled"`
	GatedTools     []string `toml:"gated_tools"`
	BlockedTools   []string `toml:"blocked_tools"`
	TimeoutSeconds int      `toml:"timeout_seconds"`
	// Async selects yield-resume enforcement instead of the synchronous block. See
	// core.ApprovalsConfig.Async. The manager itself is model-agnostic; the loop reads
	// Async() to decide whether to suspend the turn or block on Wait.
	Async bool `toml:"async"`
	// Rules decide per CALL rather than per tool name. See core.ApprovalsConfig.Rules.
	Rules []ApprovalRule `toml:"rules"`
}

// ApprovalPersister durably records approval lifecycle transitions so the pending
// queue and its decision audit survive a daemon restart and are queryable. It is an
// OPTIONAL, best-effort augment: the in-memory manager stays the source of truth for
// the live decision, so a persistence failure never blocks or changes an approval.
// Implementations log their own failures and use a background context — these are
// audit writes that must not be cancelled by a turn's deadline. Defined here (not in
// the db package) so policy never depends on db; the daemon adapts a db repo to it.
// Requester identifies WHO asked for an approval. Zero-valued means unknown -- the reconciler must
// treat that as unknown rather than build a claim for sender "", which would be inventing an identity.
type Requester struct {
	SenderID string
	Platform string
}

type ApprovalPersister interface {
	// Create mirrors a new approval. requesterSenderID/Platform/ChatID identify WHO asked -- distinct
	// from Decide's decidedBy, which is who APPROVED. The reconciler needs the requester to rebuild
	// that turn's security claim on resume: a resume CONTINUES the original turn, so it must carry the
	// original authority. Without it the resumed turn resolves to anonymous/External, the approved tool
	// is refused, and (at-most-once) the row stays claimed and the work strands.
	// matchedRule names the [[approvals.rules]] entry that caused the ask, empty when the
	// gated_tools name list did. It is written to the row because the row IS the operator-facing
	// approval queue: without it an operator with several rules cannot tell which one stopped the
	// call, and so cannot tell a rule that works from one that is too wide.
	Create(id, toolName, toolInput, sessionID, timeoutAt, requesterSenderID, requesterPlatform, matchedRule string)
	Decide(id, status, decidedBy string)
}

// ApprovalManager manages approval requests in memory, optionally mirroring their
// lifecycle to a durable ApprovalPersister for audit and cross-restart observability.
type ApprovalManager struct {
	config    ApprovalsConfig
	mu        sync.Mutex
	requests  map[string]*ApprovalRequest
	gated     map[string]bool
	blocked   map[string]bool
	rules     []compiledApprovalRule
	persister ApprovalPersister
	// clock is the seam for time, nil in production. Timeouts are the one behaviour here that
	// cannot be observed without waiting for it, and the timeout test used to wait out a real
	// second of wall clock because there was no seam to move. A test that spends real time to reach
	// a branch is a test that gets shortened or deleted when the suite gets slow.
	clock func() time.Time
}

// now reads the clock through the seam. Every time source in this file goes through it, because a
// timeout set from the real clock and expired against a fake one would be a fixture that agrees
// with itself and nothing else.
func (m *ApprovalManager) now() time.Time {
	if m.clock != nil {
		return m.clock()
	}
	return time.Now()
}

// SetPersister installs the optional durable store. Called once at daemon build,
// before any approval is requested.
func (m *ApprovalManager) SetPersister(p ApprovalPersister) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.persister = p
}

// NewApprovalManager creates an approval manager from config.
func NewApprovalManager(cfg ApprovalsConfig) *ApprovalManager {
	if cfg.TimeoutSeconds <= 0 {
		cfg.TimeoutSeconds = 300
	}

	gated := make(map[string]bool)
	for _, t := range cfg.GatedTools {
		gated[t] = true
	}
	blocked := make(map[string]bool)
	for _, t := range cfg.BlockedTools {
		blocked[t] = true
	}

	return &ApprovalManager{
		config:   cfg,
		requests: make(map[string]*ApprovalRequest),
		gated:    gated,
		blocked:  blocked,
		rules:    compileApprovalRules(cfg.Rules),
	}
}

// ClassifyTool returns how a tool should be handled according to the OPERATOR'S EXPLICIT LISTS.
//
// It is NOT the authority gate, and an unlisted tool returning ToolSafe is not a fail-open. This
// was raised as one (audit 2026-07-16, MEDIUM: "approval classification FAILS OPEN") and verified
// as a mischaracterisation, recorded here so it is not re-raised or "fixed":
//
//   - The authority gate is Loop.enforceToolPolicy -> policy.Engine, which FAILS CLOSED: with no
//     engine wired it DENIES any tool at RiskDangerous or above rather than letting it through.
//   - Declared risk reaches that gate intact: a plugin manifest's dangerous=true becomes
//     plugin.RiskLevelHigh -> pluginRisk() -> tools.RiskDangerous -> the policy engine.
//   - This function is the operator's opt-in layer ON TOP: blocked_tools and gated_tools, by name.
//
// Making unlisted tools gate-by-default would mean approving every read, every recall, every
// status call. That is the approval fatigue effectiveGatedTools (daemon_build.go) explicitly
// identifies as SECURITY-DEGRADING, and it would violate the advise-not-parent posture. The
// framework already default-gates the one RCE-equivalent surface (browser_evaluate) regardless of
// this list, which is the targeted version of the same instinct.
func (m *ApprovalManager) ClassifyTool(name string) ToolClassification {
	if m.blocked[name] {
		return ToolBlocked
	}
	if m.gated[name] {
		return ToolGated
	}
	return ToolSafe
}

// RestoreDecided re-inserts an already-decided request into memory so Status() reflects a
// persisted decision after a restart (the in-memory map starts empty). Yield-resume needs it so
// a reconciler-driven resume reads the operator's prior approval instead of re-opening the
// request and re-suspending forever. The done channel is pre-closed (the decision is terminal).
// No-op if a terminal decision is already present in memory (the live daemon is authoritative).
func (m *ApprovalManager) RestoreDecided(id, toolName, toolInput, sessionID string, status ApprovalStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	// Only populate an ABSENT id (the empty in-memory map after a restart). Never overwrite a
	// live entry — including a Pending one whose done channel a Wait() may be selecting on — so
	// this can't corrupt the synchronous path or a future event-driven warm resume.
	if _, ok := m.requests[id]; ok {
		return
	}
	done := make(chan struct{})
	close(done)
	now := m.now()
	m.requests[id] = &ApprovalRequest{
		ID: id, ToolName: toolName, ToolInput: toolInput, SessionID: sessionID,
		Status: status, CreatedAt: now, TimeoutAt: now, done: done,
	}
}

// RequestApproval creates a new pending approval request. Returns the request ID.
func (m *ApprovalManager) RequestApproval(id, toolName, toolInput, sessionID, turnID string, requester Requester) *ApprovalRequest {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	// The rule is re-read here rather than passed in, so the recorded name always comes from the
	// same evaluator the gate used. A name plumbed down from the caller could drift from the
	// decision it claims to explain.
	matched := ""
	if rule := m.matchApprovalRule(toolName, toolInput); rule != nil {
		matched = rule.name
	}
	req := &ApprovalRequest{
		ID:          id,
		ToolName:    toolName,
		ToolInput:   toolInput,
		SessionID:   sessionID,
		TurnID:      turnID,
		Status:      ApprovalPending,
		MatchedRule: matched,
		CreatedAt:   now,
		TimeoutAt:   now.Add(time.Duration(m.config.TimeoutSeconds) * time.Second),
		done:        make(chan struct{}),
	}
	m.requests[id] = req
	if m.persister != nil {
		m.persister.Create(id, toolName, toolInput, sessionID, req.TimeoutAt.Format(time.RFC3339),
			requester.SenderID, requester.Platform, matched)
	}
	return req
}

// Enabled reports whether approval ENFORCEMENT is on. When false, a gated tool is not
// paused for approval (the caller keeps its audited warn-and-proceed behavior), so a
// gated_tools list without approvals.enabled never silently changes execution
// semantics. Blocked tools are a hard control and are enforced independently of this.
func (m *ApprovalManager) Enabled() bool { return m.config.Enabled }

// Async reports whether gated tools use yield-resume (suspend the turn) instead of the
// synchronous block. Meaningful only when Enabled(); the loop consults it at the gate.
func (m *ApprovalManager) Async() bool { return m.config.Async }

// Status returns the current status of a request, or ApprovalStatus("") when the manager
// has never seen the id. Yield-resume reads it at the gate on every (re)entry: an approved
// id proceeds to execution, a pending/unknown id suspends, a denied/timed_out id is
// recorded and skipped — so a resumed turn dispatches the approved call without re-waiting.
func (m *ApprovalManager) Status(id string) ApprovalStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	if req, ok := m.requests[id]; ok {
		return req.Status
	}
	return ApprovalStatus("")
}

// Wait blocks until the request leaves Pending (approved/denied/timed_out) or ctx is
// cancelled, returning the terminal status. It self-expires at TimeoutAt so a gated
// tool never blocks a turn indefinitely even if no external sweeper runs; ctx
// cancellation (turn deadline / shutdown) also resolves to a terminal, non-approved
// status — fail closed, the tool does not execute.
func (m *ApprovalManager) Wait(ctx context.Context, id string) ApprovalStatus {
	m.mu.Lock()
	req, ok := m.requests[id]
	if !ok {
		m.mu.Unlock()
		return ApprovalDenied // unknown request: fail closed
	}
	if req.Status != ApprovalPending {
		st := req.Status
		m.mu.Unlock()
		return st
	}
	done := req.done
	wait := time.Until(req.TimeoutAt)
	m.mu.Unlock()

	if wait <= 0 {
		m.expire(id)
		return m.statusOf(id)
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		m.expire(id)
	case <-ctx.Done():
		m.expire(id)
	}
	return m.statusOf(id)
}

// expire transitions a still-pending request to TimedOut and closes its done channel.
// The pending-status guard makes it idempotent and safe against a racing decision.
func (m *ApprovalManager) expire(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	req, ok := m.requests[id]
	if !ok || req.Status != ApprovalPending {
		return
	}
	now := m.now()
	req.Status = ApprovalTimedOut
	req.DecidedAt = &now
	close(req.done)
	if m.persister != nil {
		m.persister.Decide(id, string(ApprovalTimedOut), "system")
	}
}

// statusOf returns the current status of a request, or ApprovalDenied when it is gone.
func (m *ApprovalManager) statusOf(id string) ApprovalStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	if req, ok := m.requests[id]; ok {
		return req.Status
	}
	return ApprovalDenied
}

// Approve marks a request as approved.
func (m *ApprovalManager) Approve(id, operator string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	req, ok := m.requests[id]
	if !ok {
		return fmt.Errorf("approval request %q not found", id)
	}
	if req.Status != ApprovalPending {
		return fmt.Errorf("request %q already decided: %s", id, req.Status)
	}

	now := m.now()
	req.Status = ApprovalApproved
	req.Operator = operator
	req.DecidedAt = &now
	close(req.done)
	if m.persister != nil {
		m.persister.Decide(id, string(ApprovalApproved), operator)
	}
	return nil
}

// Deny marks a request as denied.
func (m *ApprovalManager) Deny(id, operator, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	req, ok := m.requests[id]
	if !ok {
		return fmt.Errorf("approval request %q not found", id)
	}
	if req.Status != ApprovalPending {
		return fmt.Errorf("request %q already decided: %s", id, req.Status)
	}

	now := m.now()
	req.Status = ApprovalDenied
	req.Operator = operator
	req.Reason = reason
	req.DecidedAt = &now
	close(req.done)
	if m.persister != nil {
		m.persister.Decide(id, string(ApprovalDenied), operator)
	}
	return nil
}

// ListPending returns all pending approval requests.
func (m *ApprovalManager) ListPending() []*ApprovalRequest {
	m.mu.Lock()
	defer m.mu.Unlock()

	var result []*ApprovalRequest
	for _, req := range m.requests {
		if req.Status == ApprovalPending {
			result = append(result, req)
		}
	}
	return result
}

// ListAll returns all approval requests.
func (m *ApprovalManager) ListAll() []*ApprovalRequest {
	m.mu.Lock()
	defer m.mu.Unlock()

	result := make([]*ApprovalRequest, 0, len(m.requests))
	for _, req := range m.requests {
		result = append(result, req)
	}
	return result
}

// Get returns a specific approval request.
func (m *ApprovalManager) Get(id string) *ApprovalRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.requests[id]
}

// ExpireTimedOut transitions pending requests past their timeout to TimedOut.
func (m *ApprovalManager) ExpireTimedOut() int {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	count := 0
	for _, req := range m.requests {
		if req.Status == ApprovalPending && now.After(req.TimeoutAt) {
			req.Status = ApprovalTimedOut
			t := now
			req.DecidedAt = &t
			close(req.done)
			if m.persister != nil {
				m.persister.Decide(req.ID, string(ApprovalTimedOut), "system")
			}
			count++
		}
	}
	return count
}

// ListAllJSON returns all requests as generic maps (for use by route handlers).
func (m *ApprovalManager) ListAllJSON() []map[string]any {
	reqs := m.ListAll()
	result := make([]map[string]any, len(reqs))
	for i, r := range reqs {
		result[i] = r.toMap()
	}
	return result
}

// ListPendingJSON returns pending requests as generic maps.
func (m *ApprovalManager) ListPendingJSON() []map[string]any {
	reqs := m.ListPending()
	result := make([]map[string]any, len(reqs))
	for i, r := range reqs {
		result[i] = r.toMap()
	}
	return result
}

// GetJSON returns a request as a generic map, or nil if not found.
func (m *ApprovalManager) GetJSON(id string) map[string]any {
	req := m.Get(id)
	if req == nil {
		return nil
	}
	return req.toMap()
}

func (r *ApprovalRequest) toMap() map[string]any {
	m := map[string]any{
		"id":         r.ID,
		"tool_name":  r.ToolName,
		"tool_input": r.ToolInput,
		"session_id": r.SessionID,
		"turn_id":    r.TurnID,
		"status":     string(r.Status),
		"created_at": r.CreatedAt.Format("2006-01-02T15:04:05Z07:00"),
		"timeout_at": r.TimeoutAt.Format("2006-01-02T15:04:05Z07:00"),
	}
	if r.Operator != "" {
		m["operator"] = r.Operator
	}
	if r.Reason != "" {
		m["reason"] = r.Reason
	}
	if r.DecidedAt != nil {
		m["decided_at"] = r.DecidedAt.Format("2006-01-02T15:04:05Z07:00")
	}
	return m
}

// ClearDecided removes all non-pending requests from the in-memory store.
func (m *ApprovalManager) ClearDecided() int {
	m.mu.Lock()
	defer m.mu.Unlock()

	count := 0
	for id, req := range m.requests {
		if req.Status != ApprovalPending {
			delete(m.requests, id)
			count++
		}
	}
	return count
}
