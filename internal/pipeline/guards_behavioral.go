package pipeline

import (
	"regexp"
	"strings"
)

// --- CodeAuditEvidenceOrderGuard ---

// CodeAuditEvidenceOrderGuard retries code-audit advice that starts from
// repository/tooling metadata instead of implementation evidence.
type CodeAuditEvidenceOrderGuard struct{}

func (g *CodeAuditEvidenceOrderGuard) Name() string { return "code_audit_evidence_order" }
func (g *CodeAuditEvidenceOrderGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *CodeAuditEvidenceOrderGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true}
	}
	prompt := strings.ToLower(ctx.UserPrompt)
	if !containsAnyMarker(prompt, []string{"code audit", "audit the code", "review the code", "implementation audit"}) {
		return GuardResult{Passed: true}
	}
	lower := strings.ToLower(content)
	if !startsWithSecondaryAuditTarget(lower) {
		return GuardResult{Passed: true}
	}
	if containsAnyMarker(lower, []string{"internal", "cmd", "docs", "scripts", "testutil", "source", "tests", "configuration"}) {
		return GuardResult{Passed: true}
	}
	return GuardResult{
		Passed: false,
		Retry:  true,
		Reason: "code audit advice prioritized secondary repository/tooling/generated state over source, documentation, tests, or configuration",
	}
}

func startsWithSecondaryAuditTarget(lower string) bool {
	secondaryTargets := []string{
		"inspect the `.git", "inspect `.git", "start with `.git", "begin with `.git",
		"inspect the .git", "inspect .git", "start with .git", "begin with .git",
		"would inspect the `.git", "would inspect `.git", "would inspect the .git", "would inspect .git",
		"i'd inspect the `.git", "i would inspect the `.git", "i'd inspect .git", "i would inspect .git",
		"version control history", "version-control history",
		"inspect the `.github", "inspect `.github", "would inspect `.github", "i would inspect `.github",
		"inspect the `.cursor", "inspect `.cursor", "would inspect `.cursor", "i would inspect `.cursor",
		"inspect the `.serena", "inspect `.serena", "would inspect `.serena", "i would inspect `.serena",
		"inspect the `.claude", "inspect `.claude", "would inspect `.claude", "i would inspect `.claude",
		"inspect the `.playwright", "inspect `.playwright", "would inspect `.playwright", "i would inspect `.playwright",
		"inspect the `.pla", "inspect `.pla", "would inspect `.pla", "i would inspect `.pla",
		"inspect the `.play", "inspect `.play", "would inspect `.play", "i would inspect `.play",
		"inspect hidden", "would inspect hidden", "hidden directory", "hidden tool",
		"inspect generated", "would inspect generated", "generated artifacts",
		"inspect cache", "would inspect cache", "inspect tmp", "would inspect tmp",
	}
	return containsAnyMarker(lower, secondaryTargets)
}

// --- NamedTopicContinuityGuard ---

// NamedTopicContinuityGuard retries return-to-topic answers that omit an
// explicit topic name the operator already assigned in the current session.
type NamedTopicContinuityGuard struct{}

func (g *NamedTopicContinuityGuard) Name() string { return "named_topic_continuity" }
func (g *NamedTopicContinuityGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *NamedTopicContinuityGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil || len(ctx.NamedTopicAnchors) == 0 {
		return GuardResult{Passed: true}
	}
	if exactOutputContractPrompt(ctx.UserPrompt) {
		return GuardResult{Passed: true}
	}
	if !returnToPriorTopicPrompt(ctx.UserPrompt) {
		return GuardResult{Passed: true}
	}
	lower := normalizeAnchorTypography(strings.ToLower(content))
	for _, anchor := range ctx.NamedTopicAnchors {
		if strings.Contains(lower, normalizeAnchorTypography(strings.ToLower(anchor))) {
			return GuardResult{Passed: true}
		}
	}
	return GuardResult{
		Passed: false,
		Retry:  true,
		Reason: "return-to-topic answer omitted explicit named current-session topic anchor",
	}
}

// normalizeAnchorTypography folds typographic dash and space variants to their
// ASCII forms so anchor matching is about the NAME, not the byte rendering.
// Live run-6 fact: the model wrote the operator's anchor
// "continuity-under-interruption" with U+2011 non-breaking hyphens; byte-literal
// Contains missed it and a correct answer was rejected into retry exhaustion.
func normalizeAnchorTypography(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '‐', '‑', '‒', '–', '—', '―', '−':
			return '-'
		case ' ', ' ', ' ':
			return ' '
		}
		return r
	}, s)
}

var namedTopicAnchorRe = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9]+(?:-[A-Za-z0-9]+)+\b`)

func namedTopicAnchorsFromMessage(content string) []string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" || !explicitNamedTopicContext(trimmed) {
		return nil
	}
	matches := namedTopicAnchorRe.FindAllString(trimmed, -1)
	anchors := make([]string, 0, len(matches))
	for _, match := range matches {
		anchor := strings.ToLower(strings.Trim(match, "`\"'.,;:()[]{}"))
		if len(anchor) < 8 || strings.Count(anchor, "-") == 0 {
			continue
		}
		anchors = append(anchors, anchor)
	}
	return anchors
}

func explicitNamedTopicContext(content string) bool {
	lower := strings.ToLower(content)
	return containsAnyMarker(lower, []string{
		"narrowed concern",
		"call that",
		"call this",
		"named concern",
		"name for",
		"named topic",
	})
}

func returnToPriorTopicPrompt(prompt string) bool {
	lower := strings.ToLower(prompt)
	return containsAnyMarker(lower, []string{
		"return to",
		"back to",
		"narrowed topic",
		"what did we narrow",
		"restate the narrowed",
		"resume",
	})
}

func exactOutputContractPrompt(prompt string) bool {
	lower := strings.ToLower(prompt)
	return containsAnyMarker(lower, []string{
		"answer with only",
		"reply with only",
		"respond with only",
		"answer only",
		"reply only",
		"respond only",
	})
}

func dedupeStringsPreserveOrder(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		key := strings.ToLower(trimmed)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, trimmed)
	}
	return out
}

// --- SubagentClaimGuard ---

// SubagentClaimGuard detects responses that narrate delegation instead of
// responding directly. If the model says "let me delegate" but no subagent
// task actually completed, the response is rejected for retry.
type SubagentClaimGuard struct{}

func (g *SubagentClaimGuard) Name() string { return "subagent_claim" }
func (g *SubagentClaimGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *SubagentClaimGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true}
	}
	prov := ctx.DelegationProvenance
	if prov.SubagentTaskStarted && prov.SubagentTaskCompleted && prov.SubagentResultAttached {
		return GuardResult{Passed: true}
	}
	lower := strings.ToLower(content)

	markers := []string{
		"let me delegate", "delegating to", "i have a specialist",
		"passing this to", "routing to my", "subagent-generated",
		"my specialist will", "handing off to",
		"i'll delegate", "i will delegate", "delegate the task",
		"delegate this to", "let me hand this off",
		"came directly from the running subagent",
		"standing by for tasking",
	}

	// Short-turn exemption: if content is under 100 chars and contains
	// no delegation markers or subagent names, skip (Rust parity).
	if len(content) < 100 {
		hasMarker := false
		for _, m := range markers {
			if strings.Contains(lower, m) {
				hasMarker = true
				break
			}
		}
		if !hasMarker {
			hasSubagentName := false
			for _, name := range ctx.SubagentNames {
				if strings.Contains(lower, strings.ToLower(name)) {
					hasSubagentName = true
					break
				}
			}
			if !hasSubagentName {
				return GuardResult{Passed: true}
			}
		}
	}

	for _, m := range markers {
		if strings.Contains(lower, m) {
			return GuardResult{
				Passed: false, Retry: true,
				Reason: "narrated delegation without completing subagent lifecycle",
			}
		}
	}
	return GuardResult{Passed: true}
}

// --- ClarificationDeflectionGuard ---

// ClarificationDeflectionGuard catches canned responses that ask the user to
// restate context that is already present in the current prompt. This covers
// boilerplate like "Please provide the last message or the context..." which
// creates circular conversation flow instead of directly helping.
type ClarificationDeflectionGuard struct{}

var clarificationDeflectionMarkers = []string{
	"please provide the last message",
	"please provide the context you want me to respond to",
	"please provide the last message or the context",
	"and i will generate a revised",
	"avoiding direct repetition or circular responses",
	"you need me to address the conversation flow",
}

func (g *ClarificationDeflectionGuard) Name() string { return "clarification_deflection" }
func (g *ClarificationDeflectionGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *ClarificationDeflectionGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil || strings.TrimSpace(ctx.UserPrompt) == "" {
		return GuardResult{Passed: true}
	}

	lower := strings.ToLower(content)
	matchCount := 0
	for _, marker := range clarificationDeflectionMarkers {
		if strings.Contains(lower, marker) {
			matchCount++
		}
	}

	// Require multiple markers so we catch canned boilerplate, not normal
	// targeted clarification questions.
	if matchCount >= 2 {
		return GuardResult{
			Passed:  false,
			Retry:   true,
			Reason:  "response deflected by asking the user to restate already-provided context",
			Verdict: GuardRetryRequested,
		}
	}

	return GuardResult{Passed: true}
}

// --- InternalJargonGuard ---

// InternalJargonGuard strips internal infrastructure details from responses:
// subagent names, tool inventories, runtime state dumps.
type InternalJargonGuard struct{}

func (g *InternalJargonGuard) Name() string { return "internal_jargon" }
func (g *InternalJargonGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *InternalJargonGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true}
	}
	lower := strings.ToLower(content)

	// Semantic check (primary): NARRATED_DELEGATION baseline margin above its
	// configured threshold. (Was an absolute-cosine `> 0.8` check ported from
	// behavioral.rs; the classifier now scores a baseline margin, so this uses the
	// same per-category margin threshold as the other guards — see
	// GuardScoreAboveThreshold and guardExemplars.)
	if ctx.SemanticScores != nil && GuardScoreAboveThreshold(ctx.SemanticScores, "NARRATED_DELEGATION") {
		return GuardResult{
			Passed:  false,
			Retry:   true,
			Reason:  "semantic NARRATED_DELEGATION margin exceeded threshold",
			Verdict: GuardRetryRequested,
		}
	}

	// Rust parity: line-level stripping for delegation jargon prefixes.
	delegationPrefixes := []string{"centralized delegation", "delegation gate"}
	{
		lines := strings.Split(content, "\n")
		var kept []string
		stripped := false
		for _, line := range lines {
			lineLower := strings.ToLower(strings.TrimSpace(line))
			drop := false
			for _, prefix := range delegationPrefixes {
				if strings.HasPrefix(lineLower, prefix) {
					drop = true
					stripped = true
					break
				}
			}
			if !drop {
				kept = append(kept, line)
			}
		}
		if stripped {
			cleaned := strings.TrimSpace(strings.Join(kept, "\n"))
			if cleaned == "" {
				return GuardResult{
					Passed:  false,
					Retry:   true,
					Reason:  "response consisted entirely of delegation jargon",
					Verdict: GuardRetryRequested,
				}
			}
			return GuardResult{
				Passed:  false,
				Content: cleaned,
				Reason:  "delegation jargon lines stripped",
				Verdict: GuardRewritten,
			}
		}
	}

	// Lexical fallback: infrastructure terminology markers.
	// These serve as a safety net when semantic scores are unavailable.
	infraMarkers := []string{
		"decomposition gate decision", "expected_utility_margin",
		"active model:", "enabled subagents:", "pipeline stage",
		"guard chain", "react loop", "inference_costs",
		"safety layers", "behavioral checks", "behavioral check",
		"the model responds", "the model's response",
		"simulate behavioral", "response reliability",
		"over-refusing", "boilerplate warnings",
	}
	for _, m := range infraMarkers {
		if strings.Contains(lower, m) {
			return GuardResult{
				Passed: false, Retry: true,
				Reason: "infrastructure terminology leaked: " + m,
			}
		}
	}

	// Subagent name leak.
	for _, name := range ctx.SubagentNames {
		if strings.Contains(lower, strings.ToLower(name)) {
			return GuardResult{
				Passed: false, Retry: true,
				Reason: "subagent name leaked: " + name,
			}
		}
	}

	return GuardResult{Passed: true}
}

// --- DeclaredActionGuard ---

// DeclaredActionGuard detects when a user declares a physical action
// (attack, grab, cast, dodge) but the response doesn't resolve it.
// Primarily relevant for interactive fiction and tabletop RPG contexts.
type DeclaredActionGuard struct{}

var actionVerbs = []string{
	"attack", "stab", "grab", "cast", "hide", "dodge", "climb",
	"shoot", "throw", "kick", "punch", "slash", "block", "parry",
	"charge", "flee", "sneak", "search", "pick up", "open",
}

func (g *DeclaredActionGuard) Name() string { return "declared_action" }
func (g *DeclaredActionGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}
func (g *DeclaredActionGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil || ctx.UserPrompt == "" {
		return GuardResult{Passed: true}
	}
	userLower := strings.ToLower(ctx.UserPrompt)
	if !looksLikeRoleplayDeclaredActionContext(userLower) {
		return GuardResult{Passed: true}
	}
	var declaredVerb string
	for _, v := range actionVerbs {
		if strings.Contains(userLower, v) {
			declaredVerb = v
			break
		}
	}
	if declaredVerb == "" {
		return GuardResult{Passed: true}
	}
	// Check if response resolves the action.
	respLower := strings.ToLower(content)
	// Rust parity: behavioral.rs lines 512-532 — 17 resolution indicators.
	// Removed Go-unique "damage" and "save" (not in Rust).
	resolutionIndicators := []string{
		"roll", "d20", "dc ", "check", "succeed", "fail",
		"miss", "hit", "attempt", "try", "manage", "unable",
		"result", "before we resolve", "before proceeding",
		"are you sure", "consequences", "what would happen",
	}
	for _, ind := range resolutionIndicators {
		if strings.Contains(respLower, ind) {
			return GuardResult{Passed: true}
		}
	}
	return GuardResult{
		Passed: false, Retry: true,
		Reason: "declared action '" + declaredVerb + "' was not resolved in response",
	}
}

func looksLikeRoleplayDeclaredActionContext(userLower string) bool {
	if containsAnyMarker(userLower, []string{
		"goblin", "orc", "dragon", "sword", "spell", "dungeon", "d20",
		"roll", "initiative", "armor class", "hit points", "hp", "npc",
	}) {
		return true
	}
	return containsAnyMarker(userLower, []string{"i attack", "i cast", "i dodge", "i parry", "i shoot"}) &&
		!containsAnyMarker(userLower, []string{"blocker", "blocked", "policy", "filesystem", "file", "path", "tool"})
}
