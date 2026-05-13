// Shortcut handler system.
//
// Provides a ShortcutHandler interface and concrete implementations for
// shortcuts that bypass full LLM inference. The dispatcher evaluates handlers
// in confidence order and respects correction_turn / delegation_provenance
// flags to prevent misfires.
//
// Ported from Rust: crates/roboticus-pipeline/src/shortcuts/conversational.rs

package pipeline

import (
	"strings"
)

// ShortcutContext carries pipeline state that shortcuts need for decisions.
// Matches Rust's ShortcutContext with all fields for context-aware dispatch.
type ShortcutContext struct {
	CorrectionTurn          bool   // True if sarcasm/contradiction was detected
	DelegationProvenance    bool   // True if this turn was delegated from another agent
	HasConversationContext  bool   // True if session has prior turns (turn > 0)
	AgentName               string // Agent identity for identity shortcuts
	CapabilitySummary       string // runtime-owned capability snapshot for introspection shortcuts
	ConfiguredAccessSummary string // runtime-owned configured-access snapshot for integration access questions
	ProductKnowledgeSummary string // source-backed Roboticus product knowledge summary
	SessionTurnCount        int    // Number of turns in the session
	PreviousAssistantText   string // Last assistant response for context
	ChannelLabel            string // Channel this turn arrived on
	PreparedModel           string // Model selected for inference
}

// ShortcutResult holds a matched shortcut response with metadata.
type ShortcutResult struct {
	Content    string  // The shortcut response text
	Handler    string  // Name of the handler that matched
	Confidence float64 // Match confidence 0–1
}

// ShortcutMatch holds a successful match with confidence and handler name.
type ShortcutMatch struct {
	Confidence float64
	Handler    string
}

// ShortcutHandler is the interface for shortcut implementations.
// Matches Rust's ShortcutHandler trait with 3 methods (Rule 5.2 narrow interfaces).
// TryMatch combines name, match detection, and confidence into one call.
type ShortcutHandler interface {
	// TryMatch checks if this handler can handle the input. Returns nil if no match,
	// or a ShortcutMatch with confidence and handler name.
	TryMatch(content string, ctx *ShortcutContext) *ShortcutMatch

	// Respond generates the shortcut response.
	Respond(content string, ctx *ShortcutContext) string
}

// ── AcknowledgementShortcut ────────────────────────────────────────────────
// Matches brief acknowledgements (ok, thanks, got it, etc.) and returns a
// minimal response. Skipped on correction turns to avoid mishandling sarcasm.
// Ported from Rust: AcknowledgementShortcut.

type AcknowledgementShortcut struct{}

type DirectedAcknowledgementShortcut struct{}

var acknowledgements = []string{
	"ok", "okay", "thanks", "thank you", "got it", "understood", "k", "ty",
	"cool", "alright", "sure", "yep", "yes", "no problem", "np",
}

func (a *AcknowledgementShortcut) TryMatch(content string, ctx *ShortcutContext) *ShortcutMatch {
	return nil
}

func (a *AcknowledgementShortcut) Respond(_ string, _ *ShortcutContext) string {
	return ""
}

func (a *DirectedAcknowledgementShortcut) TryMatch(content string, ctx *ShortcutContext) *ShortcutMatch {
	if ctx != nil && (ctx.CorrectionTurn || ctx.DelegationProvenance) {
		return nil
	}
	lower := strings.ToLower(strings.Join(strings.Fields(content), " "))
	if !strings.Contains(lower, "acknowledge") {
		return nil
	}
	if !shortcutContainsAny(lower, []string{"one sentence", "briefly acknowledge", "then wait", "wait for"}) {
		return nil
	}
	return &ShortcutMatch{Confidence: 0.98, Handler: "directed_acknowledgement"}
}

func (a *DirectedAcknowledgementShortcut) Respond(_ string, _ *ShortcutContext) string {
	return "Acknowledged; standing by."
}

// ── IdentityShortcut ──────────────────────────────────────────────────────
// Matches identity queries ("who are you", "what are you").

type IdentityShortcut struct{}

func (i *IdentityShortcut) TryMatch(content string, _ *ShortcutContext) *ShortcutMatch {
	return nil
}

func (i *IdentityShortcut) Respond(_ string, ctx *ShortcutContext) string {
	return ""
}

// ── HelpShortcut ──────────────────────────────────────────────────────────
// Matches "help" or "/help" and returns capability summary.

type HelpShortcut struct{}

func (h *HelpShortcut) TryMatch(content string, _ *ShortcutContext) *ShortcutMatch {
	return nil
}

func (h *HelpShortcut) Respond(_ string, ctx *ShortcutContext) string {
	return ""
}

// ── IntrospectionShortcut ────────────────────────────────────────────────
// Matches capability/introspection questions and answers from runtime-owned
// summary state instead of sending the model into an exploratory tool loop.

type IntrospectionShortcut struct{}

func (i *IntrospectionShortcut) TryMatch(content string, ctx *ShortcutContext) *ShortcutMatch {
	if ctx == nil || strings.TrimSpace(ctx.CapabilitySummary) == "" {
		return nil
	}
	lower := strings.TrimSpace(strings.ToLower(content))
	markers := []string{
		"introspect",
		"introspection",
		"current subagent functionality",
		"what can you do",
		"what tools",
		"available tools",
		"capabilities",
		"subagent functionality",
		"what can your subagents do",
	}
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			return &ShortcutMatch{Confidence: 0.98, Handler: "introspection"}
		}
	}
	return nil
}

func (i *IntrospectionShortcut) Respond(_ string, ctx *ShortcutContext) string {
	return ctx.CapabilitySummary
}

// ── ConfiguredAccessShortcut ─────────────────────────────────────────────
// Answers integration access questions from runtime-owned access facts instead
// of letting the model infer access from skills, memory, or generic tool names.

type ConfiguredAccessShortcut struct{}

func (c *ConfiguredAccessShortcut) TryMatch(content string, ctx *ShortcutContext) *ShortcutMatch {
	if ctx == nil || strings.TrimSpace(ctx.ConfiguredAccessSummary) == "" {
		return nil
	}
	if !IsConfiguredAccessQuery(content) {
		return nil
	}
	return &ShortcutMatch{Confidence: 0.99, Handler: "configured_access"}
}

func (c *ConfiguredAccessShortcut) Respond(_ string, ctx *ShortcutContext) string {
	return ctx.ConfiguredAccessSummary
}

// ── ProductKnowledgeShortcut ─────────────────────────────────────────────
// Answers Roboticus product/setup questions from source-backed documentation
// retrieval. The retrieval service decides whether the query is in scope; this
// shortcut only consumes a non-empty summary.

type ProductKnowledgeShortcut struct{}

func (p *ProductKnowledgeShortcut) TryMatch(_ string, ctx *ShortcutContext) *ShortcutMatch {
	if ctx == nil || strings.TrimSpace(ctx.ProductKnowledgeSummary) == "" {
		return nil
	}
	return &ShortcutMatch{Confidence: 0.97, Handler: "product_knowledge"}
}

func (p *ProductKnowledgeShortcut) Respond(_ string, ctx *ShortcutContext) string {
	return ctx.ProductKnowledgeSummary
}

// ── DefaultShortcutHandlers ───────────────────────────────────────────────

// DefaultShortcutHandlers returns the standard set of shortcut handlers.
func DefaultShortcutHandlers() []ShortcutHandler {
	return []ShortcutHandler{
		&CronMutationContractShortcut{},
		&DirectedAcknowledgementShortcut{},
		&ConfiguredAccessShortcut{},
		&ProductKnowledgeShortcut{},
		&IntrospectionShortcut{},
	}
}

// CronMutationContractShortcut blocks under-specified cron creation before the
// model burns retries trying to invent a missing mutation payload.
type CronMutationContractShortcut struct{}

func (c *CronMutationContractShortcut) TryMatch(content string, _ *ShortcutContext) *ShortcutMatch {
	if !isUnderspecifiedCronCreate(content) {
		return nil
	}
	return &ShortcutMatch{Confidence: 0.99, Handler: "cron_mutation_contract"}
}

func (c *CronMutationContractShortcut) Respond(_ string, _ *ShortcutContext) string {
	return "I can’t create the cron job yet because the request includes a schedule but no task or command to run. Provide the task/payload for that schedule."
}

func isUnderspecifiedCronCreate(content string) bool {
	lower := strings.ToLower(strings.Join(strings.Fields(content), " "))
	if lower == "" {
		return false
	}
	if isSchedulerInventoryRequest(lower) {
		return false
	}
	if !shortcutContainsAny(lower, []string{"cron", "scheduled job", "schedule a job", "schedule an job", "scheduler"}) {
		return false
	}
	if !shortcutContainsAny(lower, []string{" every ", "hourly", "daily", "weekly", "monthly", " minutes", " minute", " cron "}) {
		return false
	}
	if !shortcutContainsAny(lower, []string{"create", "schedule", "add", "set up", "setup"}) {
		return false
	}
	taskMarkers := []string{
		" check ", " fetch ", " pull ", " crawl ", " scrape ", " send ", " notify ",
		" write ", " record ", " backup ", " back up ", " sync ", " query ", " call ",
		" post ", " hit ", " ping ", " run script", " run command", " execute ",
		" task ", " payload ", " command ", " script ",
	}
	return !shortcutContainsAny(" "+lower+" ", taskMarkers)
}

func isSchedulerInventoryRequest(lower string) bool {
	if !shortcutContainsAny(lower, []string{"cron", "cron job", "cronjob", "scheduled job", "scheduler"}) {
		return false
	}
	return shortcutContainsAny(" "+lower+" ", []string{
		" inventory ", " list ", " existing ", " current ", " scheduled for today ",
		" scheduled today ", " were scheduled ", " are scheduled ", " show ",
		" inspect ", " investigate ", " audit ",
	})
}

func isSchedulerInventoryContinuationRequest(lower string, sess *Session) bool {
	if sess == nil {
		return false
	}
	if !shortcutContainsAny(" "+lower+" ", []string{
		" redundant", " redundancy", " different things", " different thing",
		" likely redundant", " overlap", " duplicate",
	}) {
		return false
	}
	for i := len(sess.Messages()) - 1; i >= 0; i-- {
		msg := sess.Messages()[i]
		text := strings.ToLower(msg.Content)
		if isSchedulerInventoryRequest(text) || strings.Contains(text, "cron jobs:") || strings.Contains(text, "cron job") {
			return true
		}
	}
	return false
}

func shortcutContainsAny(text string, needles []string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

func isAcknowledgementLike(content string) bool {
	lower := strings.TrimSpace(strings.ToLower(content))
	for _, ack := range acknowledgements {
		if lower == ack {
			return true
		}
	}
	return false
}

// ── DispatchShortcut ──────────────────────────────────────────────────────
// Rich context shortcut dispatcher. Evaluates all handlers, picks the
// highest-confidence match, and returns the result with tracing metadata.
// Matches Rust's dispatch_shortcut().

// DispatchShortcut evaluates all shortcut handlers against the input and
// returns the best match, or nil if no handler matched.
//
// Respects correction_turn (sarcasm/contradiction should bypass acknowledgement
// shortcuts) and delegation_provenance (delegated turns should not be shortcutted).
func DispatchShortcut(handlers []ShortcutHandler, content string, ctx *ShortcutContext) *ShortcutResult {
	if ctx == nil {
		ctx = &ShortcutContext{}
	}

	// Confidence threshold: higher bar for active conversations to prevent
	// misfires on ambiguous short messages. Rust: 0.8 for conversations, 0.4 for stateless.
	threshold := 0.4
	if ctx.HasConversationContext {
		threshold = 0.8
	}

	var bestMatch *ShortcutMatch
	var bestHandler ShortcutHandler

	for _, h := range handlers {
		m := h.TryMatch(content, ctx)
		if m == nil {
			continue
		}
		if m.Confidence < threshold {
			continue // Below context-adjusted threshold.
		}
		if bestMatch == nil || m.Confidence > bestMatch.Confidence {
			bestMatch = m
			bestHandler = h
		}
	}

	if bestMatch == nil {
		return nil
	}

	return &ShortcutResult{
		Content:    bestHandler.Respond(content, ctx),
		Handler:    bestMatch.Handler,
		Confidence: bestMatch.Confidence,
	}
}
