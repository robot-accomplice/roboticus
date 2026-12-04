// Code organization: part of package pipeline, split from pipeline_stages.go (~500-line cap).
package pipeline

import (
	"context"
	"fmt"
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/pipeline/guards"
	"kopos/internal/textutil"
	"strconv"
	"strings"
)

func (p *Pipeline) loadSessionByID(ctx context.Context, sessionID string, input Input) (*Session, error) {
	input.SessionID = sessionID
	return p.loadSession(ctx, input)
}

func (p *Pipeline) createSession(ctx context.Context, input Input) (*Session, error) {
	// Use a unique scope per session (platform + session ID) to avoid
	// UNIQUE constraint on (agent_id, scope_key) for active sessions.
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
				prefix = prefix[:200] + "..."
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

func synthesizePipelineResultFromToolObservations(session *Session) string {
	if session == nil {
		return ""
	}
	msgs := session.Messages()
	var toolResults []string
	for i := len(msgs) - 1; i >= 0 && len(toolResults) < 5; i-- {
		if msgs[i].Role != "tool" {
			continue
		}
		content := strings.TrimSpace(msgs[i].Content)
		if content == "" {
			continue
		}
		// Skip non-prose machine noise (transport status, browser snapshots,
		// Playwright echoes, accessibility refs): the same filter the loop's
		// synthesizeFromToolResults uses, so neither synthesis layer fabricates an
		// answer out of raw tool output (geopolitical_sitrep RCA, 2026-06-17).
		if agenttools.ToolOutputLacksReadableContent(content) {
			continue
		}
		// A DISCOVERY tool's output describes what the agent could do, never what it found. The
		// readability filter above cannot catch it, because a tool catalogue is readable prose:
		// asked to review a week of email, the agent handed the user the catalogue itself. Which
		// tool produced the text settles it; how the text looks does not.
		if agenttools.ToolIsDiscoveryScaffolding(msgs[i].Name) {
			continue
		}
		// A web-read result is judged on its response body, not on the grounding this engine wrote
		// above it. web.go composes every web result as `Source URL: <url>` then `HTTP <code>
		// <reason>` then the response, and that header is readable prose, so the filter above is
		// answered by the header on behalf of whatever follows.
		//
		// The same blind spot as the loop's synthesizeFromToolResults, closed here at the same time
		// because the grammar and the failure are identical, and this layer has the same job: do
		// not fabricate an answer out of raw tool output. KOP-186 measured the loop's path only (46
		// turns in retained soak state, 34 of them non-2xx, 12 raw HTML under HTTP 200); this path
		// is fixed by construction, not by measurement, because the two must not drift apart.
		if body, ok := agenttools.WebReadResponseBody(content); ok {
			if agenttools.WebReadOutputFailedAtSource(content) ||
				agenttools.ToolOutputLacksReadableContent(body) ||
				agenttools.ToolOutputIsSerializedPayload(body) {
				continue
			}
		}
		if len(content) > 200 {
			content = textutil.TruncateBytes(content, 200) + "..."
		}
		toolResults = append(toolResults, content)
	}
	if len(toolResults) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, result := range toolResults {
		if sb.Len() > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(result)
	}
	return sb.String()
}

func projectCountOnlyResultFromToolEvidence(content string, ctx *guards.GuardContext) (string, bool) {
	if ctx == nil || !countOnlyContractRequested(ctx.UserPrompt) || isFutureScopedOutputContract(ctx.UserPrompt) {
		return content, false
	}
	if bareDigitsRe.MatchString(strings.TrimSpace(content)) {
		return content, false
	}
	for i := len(ctx.ToolResults) - 1; i >= 0; i-- {
		tr := ctx.ToolResults[i]
		if guards.ToolResultSignalsFailure(tr) {
			continue
		}
		if numeric, ok := exactNumericToolOutput(tr.Output); ok {
			return numeric, true
		}
	}
	for i := len(ctx.ToolResults) - 1; i >= 0; i-- {
		tr := ctx.ToolResults[i]
		if guards.ToolResultSignalsFailure(tr) || tr.Inspection == nil {
			continue
		}
		return strconv.Itoa(tr.Inspection.Count), true
	}
	return content, false
}

func exactNumericToolOutput(output string) (string, bool) {
	fields := strings.Fields(strings.TrimSpace(output))
	if len(fields) == 0 {
		return "", false
	}
	first := fields[0]
	if !bareDigitsRe.MatchString(first) {
		return "", false
	}
	for _, field := range fields[1:] {
		if field != first || !bareDigitsRe.MatchString(field) {
			return "", false
		}
	}
	return first, true
}
