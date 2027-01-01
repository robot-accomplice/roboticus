// Code organization: part of package agent, split from loop_act_guards.go to keep per-subagent
// tool scoping (KOP-325) in one place.
package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"roboticus/internal/db"
)

// ErrToolNotAllowedForSubagent is the typed refusal for a tool call outside a subagent's
// allow-list. Callers match it with errors.Is; the model-facing text and the recorded event
// both wrap it so a refusal is machine-identifiable, not only a string.
var ErrToolNotAllowedForSubagent = errors.New("tool not allowed for subagent")

// subagentToolScope is the resolved allow-list for one agent. allowed == nil means UNSCOPED
// (all tools, today's behaviour); a non-nil empty map means scoped to no tools.
type subagentToolScope struct {
	agentID string
	allowed map[string]struct{}
}

// subagentScopeCache resolves the scope once per Loop (the loop is rebuilt per turn, so this is
// once per turn) rather than hitting sub_agents on every call. Own mutex: l.mu is held across
// parts of dispatch and a store read must not run under it.
//
// Only successful resolutions are cached. A lookup error is NOT cached, so a transient DB error
// blocks the call that hit it (fail closed) and the next call retries, instead of pinning a
// whole turn to a stale failure or, worse, to "unscoped".
type subagentScopeCache struct {
	mu    sync.Mutex
	scope *subagentToolScope
}

// resolveSubagentToolScope returns the scope for session's agent. A nil store, an empty agent
// id, an unknown agent, or a spec without an allow-list is unscoped. The role is deliberately
// not consulted: an explicit allow-list on the row is honoured whatever the role says, so the
// restriction can never be skipped by a role mismatch.
func (l *Loop) resolveSubagentToolScope(ctx context.Context, agentID string) (*subagentToolScope, error) {
	agentID = strings.TrimSpace(agentID)
	if l.store == nil || agentID == "" {
		return &subagentToolScope{agentID: agentID}, nil
	}
	l.scopeCache.mu.Lock()
	defer l.scopeCache.mu.Unlock()
	if c := l.scopeCache.scope; c != nil && c.agentID == agentID {
		return c, nil
	}
	spec, err := db.NewSubagentCompositionRepository(l.store).GetByName(ctx, agentID)
	if err != nil {
		return nil, err
	}
	scope := &subagentToolScope{agentID: agentID}
	if spec != nil && spec.AllowedTools != nil {
		scope.allowed = make(map[string]struct{}, len(spec.AllowedTools))
		for _, n := range spec.AllowedTools {
			scope.allowed[n] = struct{}{}
		}
	}
	l.scopeCache.scope = scope
	return scope, nil
}

// subagentScopeRefusal explains a refusal in the model-facing result.
func subagentScopeRefusal(toolName string) string {
	return fmt.Sprintf("[Tool %s rejected]: %s: this subagent's tool allow-list does not include it.", toolName, ErrToolNotAllowedForSubagent)
}
