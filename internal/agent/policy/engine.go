package policy

import (
	"sort"
	"strings"
	"sync"
	"time"

	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// DecisionResult holds the outcome of a policy evaluation.
type DecisionResult struct {
	Allowed bool
	Rule    string // which rule denied (empty if allowed)
	Reason  string
}

// Denied returns true if the request was rejected.
func (d DecisionResult) Denied() bool {
	return !d.Allowed
}

// Allow is a convenience for an allowed result.
func Allow() DecisionResult {
	return DecisionResult{Allowed: true}
}

// Deny creates a denial result.
func Deny(rule, reason string) DecisionResult {
	return DecisionResult{Allowed: false, Rule: rule, Reason: reason}
}

// ToolCallRequest represents a tool invocation for policy evaluation.
type ToolCallRequest struct {
	ToolName      string
	Arguments     string // raw JSON
	Authority     core.AuthorityLevel
	SecurityClaim *core.SecurityClaim // optional; when set, rules can inspect the full claim
}

// Rule is the interface for individual policy checks.
type Rule interface {
	Name() string
	Priority() int // lower = evaluated first
	Evaluate(req *ToolCallRequest, reg *tools.Registry) DecisionResult
}

// Engine evaluates tool calls against a chain of rules.
// Rules are evaluated in priority order; first denial wins.
type Engine struct {
	mu    sync.RWMutex
	rules []Rule
}

// NewEngine creates an engine with the default rule chain.
func NewEngine(cfg Config) *Engine {
	rules := []Rule{
		&operatorOnlyRule{},
		&authorityRule{},
		&financialRule{maxAmountCents: cfg.MaxTransferCents},
		&pathProtectionRule{workspaceOnly: cfg.WorkspaceOnly, allowedPaths: workspaceOnlyRoots(cfg)},
		&validationRule{maxParamBytes: cfg.MaxParamBytes, bashConfined: cfg.BashConfined},
		&configProtectionRule{},
	}
	// Per-role tool gating (v1.4.0 RBAC): only when a loader is injected (daemon over
	// the RBAC repo). Purely restrictive — one more deny-only rule in a first-denial-wins
	// chain, so it can never grant a tool authority would deny.
	if cfg.RoleToolPolicyLoader != nil {
		rules = append(rules, &roleToolPolicyRule{load: cfg.RoleToolPolicyLoader})
	}
	// The rate limit records each call it allows, so it runs last: a call that a later rule
	// denies must not use the budget.
	rules = append(rules, &rateLimitRule{
		maxPerMinute: cfg.RateLimitPerMinute,
		calls:        make(map[string][]time.Time),
	})
	return &Engine{rules: rules}
}

// workspaceOnlyRoots is every root an absolute path may sit under in workspace_only mode:
// the operator's allowed_paths plus the workspace itself. The workspace is added here, at
// the one place the rule is built, so no caller can wire one without the other.
func workspaceOnlyRoots(cfg Config) []string {
	roots := append([]string(nil), cfg.AllowedPaths...)
	if ws := strings.TrimSpace(cfg.Workspace); ws != "" {
		roots = append(roots, ws)
	}
	return roots
}

// SetAllowedPaths live-updates the pathProtectionRule's allowed roots without
// rebuilding the policy engine (KOP-84 config hot-reload).
func (e *Engine) SetAllowedPaths(workspace string, allowedPaths []string) {
	if e == nil {
		return
	}
	roots := workspaceOnlyRoots(Config{Workspace: workspace, AllowedPaths: allowedPaths})
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.rules {
		if pr, ok := r.(*pathProtectionRule); ok {
			pr.allowedPaths = roots
		}
	}
}

// Config controls policy engine thresholds.
type Config struct {
	MaxTransferCents   int64    // max financial transfer in cents (default 10000 = $100)
	RateLimitPerMinute int      // max tool calls per tool per minute (default 30)
	MaxParamBytes      int      // max serialized param size (default 102400)
	WorkspaceOnly      bool     // if true, deny absolute paths outside allowed paths and /tmp
	AllowedPaths       []string // paths allowed when WorkspaceOnly is true
	// Workspace is the root the tools resolve relative paths against. An absolute path
	// under it is the workspace itself, so WorkspaceOnly must allow it: the tool sandbox
	// (tools.ResolvePath) already does, and a policy that denies what the sandbox allows
	// refuses the model's own files.
	Workspace string
	// BashConfined reports that the OS sandbox confines every bash command (sandbox.confine_bash).
	// Only then may the bash command use shell syntax; unconfined, it gets the full validation check.
	BashConfined bool
	// RoleToolPolicyLoader, when non-nil, enables per-role tool gating (v1.4.0 RBAC):
	// the engine adds a rule that denies a tool the bound user's RBAC role forbids.
	// Injected by the daemon over the RBAC repo; nil elsewhere leaves behavior unchanged.
	RoleToolPolicyLoader RoleToolPolicyLoader
}

// DefaultConfig returns sensible defaults.
func DefaultConfig() Config {
	return Config{
		MaxTransferCents:   10000,
		RateLimitPerMinute: 30,
		MaxParamBytes:      102400,
	}
}

// RegisterDynamic inserts a rule in priority-sorted order. Rules with lower
// priority values are evaluated first. Thread-safe.
func (pe *Engine) RegisterDynamic(rule Rule, priority int) {
	pe.mu.Lock()
	defer pe.mu.Unlock()

	// Wrap if the rule's own Priority() disagrees with the explicit priority arg.
	wrapped := &priorityOverrideRule{inner: rule, priority: priority}

	// Find insertion point to keep sorted by priority ascending.
	idx := sort.Search(len(pe.rules), func(i int) bool {
		return pe.rules[i].Priority() > priority
	})

	pe.rules = append(pe.rules, nil)
	copy(pe.rules[idx+1:], pe.rules[idx:])
	pe.rules[idx] = wrapped
}

// Rules returns a snapshot of currently registered rules (for testing/inspection).
func (pe *Engine) Rules() []Rule {
	pe.mu.RLock()
	defer pe.mu.RUnlock()
	out := make([]Rule, len(pe.rules))
	copy(out, pe.rules)
	return out
}

// Evaluate checks a tool call against all rules in priority order.
func (pe *Engine) Evaluate(req *ToolCallRequest) DecisionResult {
	pe.mu.RLock()
	rules := make([]Rule, len(pe.rules))
	copy(rules, pe.rules)
	pe.mu.RUnlock()

	for _, rule := range rules {
		result := rule.Evaluate(req, nil)
		if result.Denied() {
			return result
		}
	}
	return Allow()
}

// EvaluateWithTools checks a tool call with access to the tool registry.
func (pe *Engine) EvaluateWithTools(req *ToolCallRequest, reg *tools.Registry) DecisionResult {
	pe.mu.RLock()
	rules := make([]Rule, len(pe.rules))
	copy(rules, pe.rules)
	pe.mu.RUnlock()

	for _, rule := range rules {
		result := rule.Evaluate(req, reg)
		if result.Denied() {
			return result
		}
	}
	return Allow()
}

// --- priorityOverrideRule wraps a Rule with an explicit priority ---

type priorityOverrideRule struct {
	inner    Rule
	priority int
}

func (r *priorityOverrideRule) Name() string  { return r.inner.Name() }
func (r *priorityOverrideRule) Priority() int { return r.priority }
func (r *priorityOverrideRule) Evaluate(req *ToolCallRequest, reg *tools.Registry) DecisionResult {
	return r.inner.Evaluate(req, reg)
}
