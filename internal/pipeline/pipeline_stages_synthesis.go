// Code organization: part of package pipeline, split from pipeline_stages.go (~500-line cap).
package pipeline

import (
	"context"
	"fmt"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/textutil"
)

func (p *Pipeline) loadSessionByID(ctx context.Context, sessionID string, input Input) (*Session, error) {
	input.SessionID = sessionID
	return p.loadSession(ctx, input)
}

func (p *Pipeline) createSession(ctx context.Context, input Input) (*Session, error) {
	// Use a unique scope per session (platform + session ID) to avoid
	// UNIQUE constraint on (agent_id, scope_key) for active sessions.
	// A run with no platform (scheduler, agency) gets ":<id>"; memory curation reads that as a
	// session no person spoke in (db.machineScopePattern).
	id := db.NewID()
	scopeKey := input.Platform + ":" + id
	return p.createSessionWithID(ctx, input, id, scopeKey)
}

func (p *Pipeline) createSessionWithScope(ctx context.Context, input Input, scopeKey string) (*Session, error) {
	return p.createSessionWithID(ctx, input, db.NewID(), scopeKey)
}

func (p *Pipeline) createSessionWithID(ctx context.Context, input Input, id, scopeKey string) (*Session, error) {
	_, err := p.store.ExecContext(ctx,
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES (?, ?, ?)`,
		id, input.AgentID, scopeKey,
	)
	if err != nil {
		return nil, err
	}
	sess := NewSession(id, input.AgentID, input.AgentName)
	p.applyRuntimeSessionContext(sess, input)
	return sess, nil
}

func (p *Pipeline) applyRuntimeSessionContext(sess *Session, input Input) {
	sess.Channel = input.Platform
	sess.ReplyRecipient = input.ChatID
	// Validation has already refused an override outside the root. Falling back to the root
	// here keeps this helper from ever widening the sandbox should it be reached another way.
	ws, err := resolveTurnWorkspace(p.roots.Workspace, input.Workspace)
	if err != nil {
		ws = p.roots.Workspace
	}
	sess.Workspace = ws
	sess.AllowedPaths = append([]string(nil), p.roots.AllowedPaths...)
	sess.SetReadOnlyToolSurface(input.ReadOnlyToolSurface)
	sess.SetAutonomous(input.Autonomous)
	sess.SetSharedChat(input.SharedChat)
}

// expandShortFollowup detects short reactions and prepends prior context.
func (p *Pipeline) expandShortFollowup(session *Session, content string) string {
	if len(content) < 20 && session.TurnCount() > 0 {
		prior := session.LastAssistantContent()
		if prior != "" {
			prefix := prior
			if len(prefix) > 200 {
				prefix = textutil.TruncateBytes(prefix, 200) + "..."
			}
			return fmt.Sprintf("[Regarding your previous response: %q]\n\n%s", prefix, content)
		}
	}
	return content
}

// tryShortcut dispatches shortcuts via the ShortcutHandler system.
// trySkillFirst attempts to match user input against registered skill triggers.
// Skills are only dispatched if skill-first is enabled, authority is Operator,
// and the skill matcher is wired
func (p *Pipeline) trySkillFirst(ctx context.Context, cfg Config, authority core.AuthorityLevel, session *Session, content string) *SkillDispatch {
	if !cfg.SkillFirstEnabled || authority != core.AuthorityOperator || p.skills == nil {
		return nil
	}
	return p.skills.TryMatch(ctx, session, content)
}

// tryShortcut evaluates the shortcut handler system against user input.
// Uses DispatchShortcut with rich context (correction_turn, delegation_provenance)
// so handlers can make context-aware decisions about whether to match.
func (p *Pipeline) tryShortcut(ctx context.Context, session *Session, content string, correctionTurn bool, channelLabel string) *Outcome {
	sctx := &ShortcutContext{
		CorrectionTurn:         correctionTurn,
		DelegationProvenance:   false, // Set by caller when applicable
		HasConversationContext: session.TurnCount() > 0,
		AgentName:              session.AgentName,
		SessionTurnCount:       session.TurnCount(),
		PreviousAssistantText:  session.LastAssistantContent(),
		ChannelLabel:           channelLabel,
	}
	// Capability / configured-access summaries are no longer consumed by any
	// shortcut: those runtime-state questions are grounded in the model prompt
	// (agent.PromptConfig.CapabilitySummary / ConfiguredAccessSummary) and
	// answered by the model, not short-circuited with verbatim scaffolding.

	result := DispatchShortcut(DefaultShortcutHandlers(), content, sctx)
	if result == nil {
		return nil
	}

	return &Outcome{
		SessionID: session.ID,
		Content:   result.Content,
	}
}
