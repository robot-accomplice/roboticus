// Code organization: part of package pipeline, split from pipeline_stages.go (~500-line cap).
package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"

	"github.com/rs/zerolog/log"
)

// precomputeGuardScores runs lightweight pre-computation before the guard chain,
// populating the GuardContext with scores that individual guards can use (Wave 8, #71).
// This avoids redundant work when multiple guards need the same signals.
func precomputeGuardScores(ctx *GuardContext, content string) {
	if ctx == nil {
		return
	}

	// Pre-compute intent classification if not already set. The semantic
	// classifier is authoritative (Rule 8); the keyword registry is the
	// fallback only when it abstains (low margin / no embedder) so the
	// substring brittleness can no longer DECIDE a gating intent
	// ("what model of laptop" -> model_identity; "balance" -> financial_action).
	if len(ctx.Intents) == 0 && ctx.UserPrompt != "" {
		var intent Intent
		if ctx.intentClassifier != nil {
			if si, conf := ctx.intentClassifier.Classify(context.Background(), ctx.UserPrompt); conf > 0 {
				intent = si
			}
		}
		if intent == "" {
			intent, _ = NewIntentRegistry().Classify(ctx.UserPrompt)
		}
		ctx.Intents = append(ctx.Intents, string(intent))
	}

	// Pre-compute semantic scores for common guard signals.
	if ctx.SemanticScores == nil {
		ctx.SemanticScores = make(map[string]float64)
	}

	lower := strings.ToLower(content)

	// Financial claim score: how strongly does the content claim financial actions?
	financialScore := 0.0
	for _, claim := range financialActionClaims {
		if strings.Contains(lower, claim) {
			financialScore += 0.2
		}
	}
	if financialScore > 1.0 {
		financialScore = 1.0
	}
	ctx.SemanticScores["financial_claim"] = financialScore

	// Repetition score: overlap with previous assistant message.
	if ctx.PreviousAssistant != "" {
		ctx.SemanticScores["prev_overlap"] = tokenOverlapRatio(content, ctx.PreviousAssistant)
	}

	// Identity claim score: does the content make identity claims?
	identityScore := 0.0
	for _, marker := range foreignIdentityMarkers {
		if strings.Contains(lower, marker) {
			identityScore = 1.0
			break
		}
	}
	ctx.SemanticScores["identity_claim"] = identityScore

	// Embedding-backed semantic category scores (CAPABILITY_DENIAL,
	// TASK_DEFERRAL, FALSE_COMPLETION, CAPABILITY_DENIAL, FINANCIAL_ACTION_CLAIM).
	// Centroids are cached on the classifier; only the response is embedded here.
	if ctx.semanticScorer != nil {
		for cat, score := range ctx.semanticScorer.Scores(context.Background(), content) {
			ctx.SemanticScores[cat] = score
		}
	}
}

// resolveSession finds or creates a session based on the resolution mode, then (for a
// yield-resume turn) seeds the previously-suspended gated call onto it.
func (p *Pipeline) resolveSession(ctx context.Context, cfg Config, input Input) (*Session, error) {
	sess, err := p.resolveSessionByMode(ctx, cfg, input)
	if err != nil || sess == nil {
		return sess, err
	}
	if input.ResumeApprovalID != "" {
		if serr := p.seedResumeCall(ctx, sess, input.ResumeApprovalID); serr != nil {
			return nil, serr
		}
	}
	return sess, nil
}

// seedResumeCall reconstructs the suspended gated tool call from its approval row and seeds it
// onto the session (an assistant tool_call message, which sets pendingCalls) so the loop's
// resume-entry dispatches it directly instead of re-calling the LLM. The seeded call's ID is
// ResumeToolCallIDPrefix+<approval id>, so on resume yieldForApproval reads the ORIGINAL approval id
// straight back from tc.ID (resolveAsyncApprovalID), rather than recomputing it — which is exactly
// why the fresh resumed turn's turn_id (now part of a FRESH call's id, C1) does not break the match.
func (p *Pipeline) seedResumeCall(ctx context.Context, sess *Session, approvalID string) error {
	row, err := db.NewApprovalsRepository(p.store).Get(ctx, approvalID)
	if err != nil {
		return err
	}
	if row == nil {
		return core.NewError(core.ErrConfig, "resume approval not found: "+approvalID)
	}
	sess.AddAssistantMessage("", []llm.ToolCall{{
		ID:       agent.ResumeToolCallIDPrefix + approvalID,
		Type:     "function",
		Function: llm.ToolCallFunc{Name: row.ToolName, Arguments: row.ToolInput},
	}})
	return nil
}

// resolveSessionByMode finds or creates a session based on the resolution mode.
func (p *Pipeline) resolveSessionByMode(ctx context.Context, cfg Config, input Input) (*Session, error) {
	switch cfg.SessionResolution {
	case SessionFromBody:
		if input.SessionID != "" {
			return p.loadSession(ctx, input)
		}
		return p.createSession(ctx, input)

	case SessionFromChannel:
		scope := fmt.Sprintf("%s:%s", input.Platform, input.ChatID)
		row := p.store.QueryRowContext(ctx,
			`SELECT id FROM sessions WHERE agent_id = ? AND scope_key = ? AND status = 'active'
			 ORDER BY created_at DESC LIMIT 1`,
			input.AgentID, scope,
		)
		var sessionID string
		if err := row.Scan(&sessionID); err == nil {
			return p.loadSessionByID(ctx, sessionID, input)
		}
		return p.createSessionWithScope(ctx, input, scope)

	case SessionDedicated:
		return p.createSession(ctx, input)
	}
	return nil, core.NewError(core.ErrConfig, "unknown session resolution mode")
}

func (p *Pipeline) loadSession(ctx context.Context, input Input) (*Session, error) {
	sess := NewSession(input.SessionID, input.AgentID, input.AgentName)
	p.applyRuntimeSessionContext(sess, input)

	if err := p.store.RequireSessionExists(ctx, input.SessionID); err != nil {
		return nil, err
	}

	// Shared authoritative projection — the SAME rows the compaction digest producer
	// builds its window from, so producer and consumer can never drift (Finding 1).
	rows, err := p.store.LoadRecentContextMessages(ctx, input.SessionID)
	if err != nil {
		log.Warn().Err(err).Str("session_id", input.SessionID).Msg("failed to load session history, continuing without context")
		return sess, nil
	}
	for _, r := range rows {
		switch r.Role {
		case "user":
			parts, err := llm.UnmarshalContentPartsJSON(r.ContentPartsJSON)
			if err != nil {
				log.Warn().Err(err).Str("session_id", input.SessionID).Msg("failed to restore multimodal content parts; using text projection")
			}
			sess.AddUserMessageWithParts(r.Content, parts, r.TopicTag)
		case "assistant":
			sess.AddAssistantMessageWithTopic(r.Content, nil, r.TopicTag)
		case "system":
			sess.AddSystemMessage(r.Content)
		}
	}
	p.restoreRecentInspectionRoot(ctx, sess)
	p.restoreRecentFailedSources(ctx, sess)
	return sess, nil
}

// recentToolCallScanLimit bounds how many recent tool calls loadSession inspects
// for cross-turn web-source failures. maxFailedSourcesInSummary bounds how many
// distinct dead sources are named in the model-facing hint to keep it token-cheap.
const (
	recentToolCallScanLimit   = 40
	maxFailedSourcesInSummary = 6
)

// restoreRecentFailedSources rehydrates web sources that already failed
// permanently in earlier turns so the per-turn ReAct loop (rebuilt every turn,
// blind to cross-turn repeats) stops re-attempting them and the model is told
// not to. It mirrors restoreRecentInspectionRoot's durable-tool-evidence hook.
//
// A 404 is recorded by the fetch tool as a SUCCESSFUL call whose body carries
// the status line, so failures are classified from the output, not the status
// column; only permanent failures count (see agenttools.IsPermanentWebFailure).
func (p *Pipeline) restoreRecentFailedSources(ctx context.Context, sess *Session) {
	if p == nil || p.store == nil || sess == nil || strings.TrimSpace(sess.ID) == "" {
		return
	}
	rows, err := p.store.QueryContext(ctx,
		`SELECT tc.tool_name, tc.input, COALESCE(tc.status, ''), substr(COALESCE(tc.output, ''), 1, 400)
		   FROM tool_calls tc
		   JOIN turns t ON t.id = tc.turn_id
		  WHERE t.session_id = ?
		  ORDER BY datetime(tc.created_at) DESC, tc.rowid DESC
		  LIMIT ?`,
		sess.ID, recentToolCallScanLimit,
	)
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()

	counts := make(map[string]int)
	var order []string // most-recent-first, for a stable summary
	for rows.Next() {
		var toolName, input, status, output string
		if err := rows.Scan(&toolName, &input, &status, &output); err != nil {
			continue
		}
		fingerprint, ok := agenttools.WebSourceFingerprint(toolName, input)
		if !ok {
			continue
		}
		if !agenttools.IsPermanentWebFailure(status, output) {
			continue
		}
		if counts[fingerprint] == 0 {
			order = append(order, fingerprint)
		}
		counts[fingerprint]++
	}
	if len(counts) == 0 {
		return
	}
	sess.SetPriorFailedSources(counts)
	sess.SetPriorFailedSourcesSummary(buildFailedSourcesSummary(order))
	log.Info().
		Str("session_id", sess.ID).
		Int("failed_sources", len(counts)).
		Strs("sources", redactSourcesForLog(order)).
		Msg("seeded cross-turn previously-failed web sources for this turn")
}

// redactSourcesForLog strips secret-bearing material from failed-source
// identifiers before they reach the logs. URLs keep scheme://host/path (enough
// for triage) but drop the query string (api_key/token/signature live there) and
// any userinfo; non-URL search-query fingerprints are truncated rather than
// logged verbatim. The unredacted fingerprint is still used for dedup and the
// model-facing hint, where the full request identity is required.
func redactSourcesForLog(sources []string) []string {
	out := make([]string, len(sources))
	for i, s := range sources {
		out[i] = redactSourceForLog(s)
	}
	return out
}

func redactSourceForLog(s string) string {
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		return truncateChars(s, 32) // a search query, not a URL
	}
	if q := strings.IndexByte(s, '?'); q >= 0 {
		s = s[:q]
	}
	if scheme := strings.Index(s, "://"); scheme >= 0 {
		authorityAndPath := s[scheme+3:]
		slash := strings.IndexByte(authorityAndPath, '/')
		authority := authorityAndPath
		if slash >= 0 {
			authority = authorityAndPath[:slash]
		}
		if at := strings.IndexByte(authority, '@'); at >= 0 {
			s = s[:scheme+3] + authorityAndPath[at+1:]
		}
	}
	return s
}

func buildFailedSourcesSummary(sources []string) string {
	if len(sources) == 0 {
		return ""
	}
	shown := sources
	if len(shown) > maxFailedSourcesInSummary {
		shown = shown[:maxFailedSourcesInSummary]
	}
	return "These sources already failed in earlier turns and will not succeed on retry; do NOT call web tools against them again. " +
		"If you still need this information, try a different URL pattern or a different source, or tell the operator the source is unreachable.\n" +
		"Failed sources: " + strings.Join(shown, ", ")
}

func (p *Pipeline) restoreRecentInspectionRoot(ctx context.Context, sess *Session) {
	if p == nil || p.store == nil || sess == nil || strings.TrimSpace(sess.ID) == "" {
		return
	}
	rows, err := p.store.QueryContext(ctx,
		`SELECT tc.tool_name, tc.input
		   FROM tool_calls tc
		   JOIN turns t ON t.id = tc.turn_id
		  WHERE t.session_id = ?
		    AND tc.status = 'success'
		    AND tc.tool_name IN ('glob_files', 'list_directory', 'search_files', 'read_file', 'inventory_projects')
		  ORDER BY datetime(tc.created_at) DESC, tc.rowid DESC
		  LIMIT 20`,
		sess.ID,
	)
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var toolName, rawInput string
		if err := rows.Scan(&toolName, &rawInput); err != nil {
			continue
		}
		root := inspectionRootFromToolInput(toolName, rawInput, sess.AllowedPaths)
		if root == "" {
			continue
		}
		sess.SetInspectionTargetRoots([]string{root})
		sess.SetInspectionTargetSummary(fmt.Sprintf("This turn continues the prior filesystem inspection root: %s. Inspect this target directly with list_directory, glob_files, or read_file before answering. Do not claim inability unless a tool call against this target fails.", root))
		return
	}
}

func inspectionRootFromToolInput(toolName, rawInput string, allowedPaths []string) string {
	if strings.TrimSpace(rawInput) == "" {
		return ""
	}
	var fields map[string]any
	if err := json.Unmarshal([]byte(rawInput), &fields); err != nil {
		return ""
	}
	for _, key := range []string{"path", "root", "directory", "dir"} {
		value, ok := fields[key].(string)
		if !ok {
			continue
		}
		root := cleanDurableInspectionRoot(toolName, value, allowedPaths)
		if root != "" {
			return root
		}
	}
	return ""
}

func cleanDurableInspectionRoot(toolName, value string, allowedPaths []string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || trimmed == "." || !filepath.IsAbs(trimmed) {
		return ""
	}
	cleaned := filepath.Clean(trimmed)
	if toolName == "read_file" {
		cleaned = filepath.Dir(cleaned)
	}
	for _, allowed := range allowedPaths {
		allowed = filepath.Clean(strings.TrimSpace(allowed))
		if allowed == "" {
			continue
		}
		if cleaned == allowed || strings.HasPrefix(cleaned, allowed+string(filepath.Separator)) {
			return cleaned
		}
	}
	return ""
}
