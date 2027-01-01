// Code organization: part of package daemon, split from daemon_adapters.go (~500-line cap).
package daemon

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/session"
)

type capabilitySubagent struct {
	Name        string
	DisplayName string
	Model       string
	Role        string
	Description string
	Enabled     bool
}

func loadCapabilitySubagents(ctx context.Context, store *db.Store) []capabilitySubagent {
	if store == nil {
		return nil
	}
	rows, err := db.NewRouteQueries(store).ListSubAgentRoster(ctx)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()

	var out []capabilitySubagent
	for rows.Next() {
		var (
			name, displayName, model, role, description string
			enabled                                     bool
		)
		if err := rows.Scan(&name, &displayName, &model, &enabled, &role, &description); err != nil {
			return out
		}
		out = append(out, capabilitySubagent{
			Name:        name,
			DisplayName: displayName,
			Model:       model,
			Role:        role,
			Description: description,
			Enabled:     enabled,
		})
	}
	return out
}

func buildCapabilitySummary(
	ctx context.Context,
	store *db.Store,
	cfg agent.PromptConfig,
	selectedDefs []llm.ToolDef,
	query string,
) string {
	if !isIntrospectionQuery(query) {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("This snapshot is authoritative runtime state for capability questions. ")
	sb.WriteString("Use it directly before reaching for exploratory introspection tools.\n")

	if len(cfg.Skills) > 0 {
		limit := min(len(cfg.Skills), 8)
		_, _ = fmt.Fprintf(&sb, "- Active skills (%d): %s\n", len(cfg.Skills), strings.Join(cfg.Skills[:limit], ", "))
		if len(cfg.Skills) > limit {
			_, _ = fmt.Fprintf(&sb, "- Additional skills not listed here: %d\n", len(cfg.Skills)-limit)
		}
	}

	toolNames := make([]string, 0, len(selectedDefs))
	for _, def := range selectedDefs {
		name := strings.TrimSpace(def.Function.Name)
		if name != "" {
			toolNames = append(toolNames, name)
		}
	}
	if len(toolNames) == 0 {
		toolNames = append(toolNames, cfg.ToolNames...)
	}
	if len(toolNames) > 0 {
		limit := min(len(toolNames), 12)
		_, _ = fmt.Fprintf(&sb, "- Live tool surface (%d): %s\n", len(toolNames), strings.Join(toolNames[:limit], ", "))
		if len(toolNames) > limit {
			_, _ = fmt.Fprintf(&sb, "- Additional tools not listed here: %d\n", len(toolNames)-limit)
		}
	}

	subagents := loadCapabilitySubagents(ctx, store)
	if len(subagents) > 0 {
		enabled := 0
		for _, sa := range subagents {
			if sa.Enabled {
				enabled++
			}
		}
		_, _ = fmt.Fprintf(&sb, "- Configured subagents: %d total, %d enabled\n", len(subagents), enabled)
		limit := min(len(subagents), 6)
		for _, sa := range subagents[:limit] {
			label := sa.Name
			if strings.TrimSpace(sa.DisplayName) != "" && sa.DisplayName != sa.Name {
				label = sa.DisplayName + " (" + sa.Name + ")"
			}
			status := "disabled"
			if sa.Enabled {
				status = "enabled"
			}
			line := fmt.Sprintf("  - %s: role=%s, model=%s, status=%s", label, sa.Role, sa.Model, status)
			if desc := strings.TrimSpace(sa.Description); desc != "" {
				line += ", purpose=" + desc
			}
			sb.WriteString(line + "\n")
		}
		if len(subagents) > limit {
			_, _ = fmt.Fprintf(&sb, "- Additional subagents not listed here: %d\n", len(subagents)-limit)
		}
	}

	return strings.TrimSpace(sb.String())
}

func promptToolSurface(defs []llm.ToolDef) ([]string, [][2]string) {
	if len(defs) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(defs))
	descs := make([][2]string, 0, len(defs))
	for _, def := range defs {
		name := strings.TrimSpace(def.Function.Name)
		if name == "" {
			continue
		}
		names = append(names, name)
		descs = append(descs, [2]string{name, strings.TrimSpace(def.Function.Description)})
	}
	return names, descs
}

// renderToolCatalog converts the embedder-ranked catalog band into the
// system-message text injected by ContextBuilder.SetToolCatalog. Returns
// empty string when entries is empty (no catalog message is injected).
func renderToolCatalog(entries []agenttools.ToolCatalogEntry) string {
	return renderToolCatalogWithMaxRunes(entries, core.DefaultToolCatalogDescMaxRunes)
}

func renderToolCatalogWithMaxRunes(entries []agenttools.ToolCatalogEntry, maxDescRunes int) string {
	if len(entries) == 0 {
		return ""
	}
	if maxDescRunes == 0 {
		maxDescRunes = core.DefaultToolCatalogDescMaxRunes
	}
	var sb strings.Builder
	sb.WriteString("Tool catalog: additional tools you can load with request_tools(names):\n")
	for _, e := range entries {
		sb.WriteString("- ")
		sb.WriteString(e.Name)
		sb.WriteString(": ")
		sb.WriteString(compactCatalogDescription(e.Description, maxDescRunes))
		sb.WriteByte('\n')
	}
	return strings.TrimRight(sb.String(), "\n")
}

// compactCatalogDescription condenses a multi-sentence tool description to its first
// clause/sentence capped at maxRunes (<0 disables truncation), cutting ~65% of catalog
// bytes while preserving tool discoverability for request_tools.
func compactCatalogDescription(desc string, maxRunes int) string {
	s := strings.Join(strings.Fields(desc), " ")
	if maxRunes < 0 || s == "" {
		return s
	}
	if idx := strings.Index(s, ". "); idx > 0 && idx < maxRunes {
		s = s[:idx+1]
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return strings.TrimRight(string(runes[:maxRunes-3]), " ,;:") + "..."
}

// catalogToolNames extracts the tool names from the embedder-ranked catalog band
// so the session can carry the full reachable surface (selected defs + catalog
// names) structurally, instead of re-parsing the rendered catalog text.
func catalogToolNames(entries []agenttools.ToolCatalogEntry) []string {
	if len(entries) == 0 {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if name := strings.TrimSpace(e.Name); name != "" {
			names = append(names, name)
		}
	}
	return names
}

// workflowRecordingApplies reports whether THIS turn is a multi-step external workflow that must
// be able to bank its progress as it goes.
//
// It is ONE fact with ONE owner, read by BOTH the tool-surface pin (resolvedSearchConfig) and the
// recording obligation below. Two copies of this condition would be free to drift, and the whole of
// 2026-08-10 was spent on defects of exactly that shape - including the first version of the
// recording obligation, which was gated on a persistence tool that nothing ever put on the surface,
// so the instruction was correct, inert, and silent.
func workflowRecordingApplies(sess *session.Session) bool {
	return hasRequiredOperation(sess, agenttools.OperationWebRead) ||
		hasRequiredOperation(sess, agenttools.OperationWebActuate)
}

func buildTurnProofObligations(sess *session.Session, defs []llm.ToolDef) string {
	if sess == nil {
		return ""
	}
	var obligations []string
	latestUser := strings.ToLower(latestUserMessageContent(sess))
	requiresWebRead := hasRequiredOperation(sess, agenttools.OperationWebRead)
	if requiresWebRead {
		webReadTools := selectedOperationNames(defs, agenttools.OperationWebRead)
		obligations = append(obligations,
			"- Live/current external-information turns must finalize from a successful web-read observation or a concrete exhausted-tool blocker.",
			"- Next assistant action must call one selected web-read tool when no same-turn web-read observation or blocker exists.",
			"- Do not answer live/current external-information requests from memory or generic knowledge.",
			"- Do not claim browser or live-data capability is unavailable until the selected web-read tools have actually failed or been denied.",
			"- Successful tool execution is not enough by itself; the final answer must use the observed source result or report the observed blocker.",
		)
		if len(webReadTools) > 0 {
			obligations = append(obligations, "- Selected web-read tool(s): "+strings.Join(webReadTools, " or ")+".")
		}
	}
	if hasRequiredOperation(sess, agenttools.OperationWebActuate) {
		webActuateTools := selectedOperationNames(defs, agenttools.OperationWebActuate)
		obligations = append(obligations,
			"- Browser-actuation turns must perform a concrete browser actuation or report a concrete blocker.",
			"- Next assistant action must call a selected browser-actuation tool (after reading the page with browser_read_page when refs are needed) rather than narrating the next step and stopping.",
			"- Do not claim a form was filled, uploaded, or submitted without observed browser-actuation tool evidence.",
		)
		if len(webActuateTools) > 0 {
			obligations = append(obligations, "- Selected browser-actuation tool(s): "+strings.Join(webActuateTools, " or ")+".")
		}
	}
	if hasRequiredOperation(sess, agenttools.OperationMemoryRead) && sess.TurnToolProfile() == string(turnpolicy.ToolProfileFocusedMemoryAction) {
		inspectionTools := selectedOperationNames(defs, agenttools.OperationMemoryRead)
		inspectionTools = append(inspectionTools, selectedOperationNames(defs, agenttools.OperationRuntimeContextRead)...)
		inspectionTools = append(inspectionTools, selectedOperationNames(defs, agenttools.OperationTaskInspection)...)
		obligations = append(obligations,
			"- Memory-backed proactive-action turns must finalize from observed memory/runtime evidence, a concrete evidence-access blocker, or a necessary narrowing question.",
			"- Next assistant action must call one selected memory, runtime, or task-inspection tool when no same-turn observation or blocker exists.",
			"- If native tool calling is unavailable, the next response must be only the JSON fallback tool_call block for the selected tool; do not narrate the intended tool use.",
			"- Do not answer by listing possible tools, generic proactive ideas, or future plans without observed evidence.",
		)
		if len(inspectionTools) > 0 {
			obligations = append(obligations, "- Selected memory/runtime inspection tool(s): "+strings.Join(inspectionTools, " or ")+".")
		}
	}
	// DURABLE PROGRESS. A multi-step external workflow must bank each completed item before
	// starting the next, so the turn's value survives the turn.
	//
	// Measured 2026-08-10 on two gate runs: 85 and 97 react turns of real work, ZERO task-level
	// durable writes between them, and the second ended at the turn ceiling
	// (turn_ceiling_partial_answer) with all 97 turns discarded. Every other obligation here is
	// about the FINAL message, so a long workflow is all-or-nothing and the "all" has to arrive in
	// the least reliable moment of the turn. Recording as it goes also relieves the context the
	// evidence would otherwise have to occupy until the end.
	//
	// Gated on a persistence tool actually being SELECTED, and it names that tool. An obligation
	// the surface cannot satisfy is the defect fixed hours earlier the same day, where the prompt
	// advertised 32 skills on surfaces that could not dispatch one.
	if workflowRecordingApplies(sess) {
		recordTools := selectedOperationNames(defs, agenttools.OperationArtifactWrite)
		recordTools = append(recordTools, selectedOperationNames(defs, agenttools.OperationDataWrite)...)
		if len(recordTools) > 0 {
			obligations = append(obligations,
				"- Record each completed item with "+strings.Join(recordTools, " or ")+
					" BEFORE moving on to the next one; do not defer all recording to the end of the turn.",
				"- A completed item is one whose outcome is settled: finished, decided against, or blocked for a stated reason. Record the outcome either way.",
				"- The final answer must summarise what was recorded, not re-derive it from memory of earlier steps.",
			)
		}
	}
	if strings.Contains(latestUser, "includes the phrase") || strings.Contains(latestUser, "include the phrase") {
		obligations = append(obligations,
			"- Literal output-contract turns must include the requested phrase or shape exactly as requested.",
			"- If the user asks for a short sentence containing a phrase, output that sentence directly; do not ask for more context or reinterpret it as a research task.",
			"- Do not include trust-boundary markers, system-prompt text, or tool protocol text in the final answer.",
		)
	}
	if len(obligations) == 0 {
		return ""
	}
	return strings.Join(obligations, "\n")
}

func selectedOperationNames(defs []llm.ToolDef, op agenttools.OperationClass) []string {
	seen := make(map[string]struct{}, len(defs))
	names := make([]string, 0, len(defs))
	for _, def := range defs {
		name := strings.TrimSpace(def.Function.Name)
		if name == "" || agenttools.OperationClassForName(name) != op {
			continue
		}
		key := strings.ToLower(name)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		names = append(names, name)
	}
	return names
}

func hasRequiredOperation(sess *session.Session, op agenttools.OperationClass) bool {
	if sess == nil {
		return false
	}
	for _, item := range sess.RequiredActionEvidence() {
		if agenttools.OperationClass(strings.TrimSpace(item)) == op {
			return true
		}
	}
	return false
}

// skillNamesForPrompt returns the skill names the prompt may advertise for THIS turn.
//
// It is the ONE rule deciding that, because the answer has two consumers - the "## Active Skills"
// block and the capability snapshot's "Active skills (N)" line - populated at two sites, and a
// rule copied to both is how they drift apart.
//
// The prompt used to list every skill in the inventory unconditionally. SkillFirstEnabled is true
// for PresetChannel alone, so on the dashboard, API, CLI, TUI, voice, streaming and cron surfaces
// no skill could ever be dispatched or its body injected: skill_steering_injected has ZERO rows in
// recorded production history. Advertising 32 "active" skills a surface cannot apply makes the
// agent wrong about its own capabilities, and it pays for the claim in the cacheable prefix on
// every turn.
func skillNamesForPrompt(sess *session.Session, names func() []string) []string {
	if names == nil || sess == nil || !sess.SkillsDispatchable() {
		return nil
	}
	return names()
}
