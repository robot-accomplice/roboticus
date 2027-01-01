// Code organization: pure tool-pinning and query-extraction helpers split from
// daemon_adapters_toolpruning.go (~500-line cap, KOP-45).
package daemon

import (
	"context"
	"fmt"
	"strings"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline/turntext"
	"roboticus/internal/session"
)

// registeredToolNames keeps the names that are still registered, in order. A
// tool carried from an earlier turn may have been removed since (an MCP server
// went away); it must not reach the surface.
func registeredToolNames(registered, names []string) []string {
	known := make(map[string]struct{}, len(registered))
	for _, n := range registered {
		known[n] = struct{}{}
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		if _, ok := known[n]; ok {
			out = append(out, n)
		}
	}
	return out
}

// resolvePersonaToolSurface turns the OS.toml [toolset] groups into the frozen
// tool-name list for this process (KOP-419), and reports the configured group
// names that matched no group so the caller can warn.
//
// It is the one place that performs the resolve. Boot and the benchmark runtime
// both call it, so a benchmark measures the same frozen surface the daemon serves.
// Names the registry does not provide are dropped. registeredToolNames keeps the
// (group rank, name) order, which is what makes the frozen tool-schema preamble
// byte-identical turn to turn.
//
// An empty result means "no freeze configured" and the pipeline keeps the
// per-turn embedding rank.
func resolvePersonaToolSurface(osCfg core.OsConfig, tools *agent.ToolRegistry) (names, unknownGroups []string) {
	personaNames, unknownGroups := agenttools.PersonaToolNames(osCfg.Toolset.Groups)
	if tools == nil {
		return nil, unknownGroups
	}
	return registeredToolNames(tools.Names(), personaNames), unknownGroups
}

// unknownPersonaGroupsMessage is the operator-facing text for a typo in the
// OS.toml [toolset] groups list. A typo must not look like a small persona.
func unknownPersonaGroupsMessage(unknown []string) string {
	return fmt.Sprintf("OS.toml [toolset] names unknown tool groups %v, so they contribute NO tools to the persona surface; the known groups are %v",
		unknown, agenttools.PersonaGroupNames())
}

// registeredArtifactWriteToolNames returns the registered tool names whose
// operation class is artifact-write, so an artifact-write turn can pin its write
// tool(s) by capability rather than a hardcoded name list (write_file/edit_file
// plus any registered Obsidian/vault writer).
func registeredArtifactWriteToolNames(registered []string) []string {
	out := make([]string, 0, 2)
	for _, name := range registered {
		if agenttools.WritesPersistentArtifact(name) {
			out = append(out, name)
		}
	}
	return out
}

// registeredDelegationToolNames returns the registered tools in the delegation operation
// class (orchestrate-subagents / compose-subagent / retry-task) so a delegation-required
// turn can pin them onto the selected surface regardless of content relevance.
func registeredDelegationToolNames(registered []string) []string {
	out := make([]string, 0, 2)
	for _, name := range registered {
		if agenttools.OperationClassForName(name) == agenttools.OperationDelegation {
			out = append(out, name)
		}
	}
	return out
}

// registeredSchedulingToolNames returns the registered scheduling-class tools (the cron
// tool) so a scheduling-required turn can pin them onto the selected surface regardless of
// content relevance.
func registeredSchedulingToolNames(registered []string) []string {
	out := make([]string, 0, 1)
	for _, name := range registered {
		if agenttools.OperationClassForName(name) == agenttools.OperationScheduling {
			out = append(out, name)
		}
	}
	return out
}

// registeredWebActuateToolNames returns the registered browser-actuation tools so a
// web-actuation-required turn keeps its actuation surface intact regardless of ranking (KOP-83).
func registeredWebActuateToolNames(registered []string) []string {
	out := make([]string, 0, 4)
	for _, name := range registered {
		if agenttools.OperationClassForName(name) == agenttools.OperationWebActuate {
			out = append(out, name)
		}
	}
	return out
}

// requestedWebReadRegisteredTools pins the registered web-read tools when the turn
// carries a live-web obligation. The evidence is the embedder head decision the
// pipeline already recorded on the session, the inherited prior live-web turn it
// resolved at decomposition, and the explicit-URL fast path. It is no longer a
// keyword match over the query.
//
// The inherited prior turn is part of the evidence because the head classifies the
// RAW user turn only. A continuation such as "give me the whole dataset" never leans
// live-web on its own text, yet it carries the earlier turn's live-web obligation.
// Without this term the continuation loses the web tool from its surface.
func requestedWebReadRegisteredTools(query string, sess *session.Session, registered []string) []string {
	normalizedQuery := normalizeToolMentionText(query)
	if normalizedQuery == "" || len(registered) == 0 {
		return nil
	}
	if sess == nil || (!sess.TurnLeansLiveWeb() && sess.PriorLiveWebTurn() == "" && !turntext.HasExplicitWebURL(query)) {
		return nil
	}
	preferBrowser := containsNormalizedPhrase(normalizedQuery, "playwright") ||
		containsNormalizedPhrase(normalizedQuery, "mcp")
	out := make([]string, 0, len(registered))
	for _, name := range registered {
		if agenttools.OperationClassForName(name) == agenttools.OperationWebRead {
			if preferBrowser && !strings.Contains(strings.ToLower(name), "browser") {
				continue
			}
			out = append(out, name)
		}
	}
	return out
}

// latestUserMessageContent returns the Content of the most recent user
// message in sess, or "" if the session has no user messages yet.
// Used by buildAgentContext to derive a ranking query for semantic
// tool pruning. Empty-string queries are valid (cause ranking to
// fall back to always_include only).
func latestUserMessageContent(sess *session.Session) string {
	msgs := sess.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			return msgs[i].Content
		}
	}
	return ""
}

func toolPruningQuery(sess *session.Session) string {
	base := latestUserMessageContent(sess)
	if sess == nil {
		return base
	}
	if note := turnRankingContext(sess); note != "" {
		base = strings.TrimSpace(base + "\n\nCurrent-turn execution context for tool selection:\n" + note)
	} else if prior := sess.PriorLiveWebTurn(); prior != "" {
		// The pipeline resolved and gated this at decomposition. A non-empty value
		// is already authorized, so the gate is not repeated here.
		base = strings.TrimSpace(base + "\n\nPrior live-info request context for tool selection:\n" + prior)
	}
	sources := sess.SourceArtifacts()
	if len(sources) == 0 {
		return base
	}
	return base + "\n\nAuthoritative source artifacts to read before answering: " + strings.Join(sources, ", ")
}

// turnRankingContext prefers the resolved action and task over the full execution
// note: the note carries instruction boilerplate that dilutes the ranking query.
func turnRankingContext(sess *session.Session) string {
	if focus := strings.TrimSpace(sess.ToolRankingFocus()); focus != "" {
		return focus
	}
	return strings.TrimSpace(sess.TurnExecutionNote())
}

func appendAlwaysInclude(existing []string, names ...string) []string {
	if len(names) == 0 {
		return append([]string(nil), existing...)
	}
	seen := make(map[string]struct{}, len(existing)+len(names))
	merged := make([]string, 0, len(existing)+len(names))
	for _, name := range existing {
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		merged = append(merged, name)
	}
	for _, name := range names {
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		merged = append(merged, name)
	}
	return merged
}

func isIntrospectionQuery(query string) bool {
	lower := strings.ToLower(strings.TrimSpace(query))
	if lower == "" {
		return false
	}
	markers := []string{
		"introspect",
		"introspection",
		"capability",
		"capabilities",
		"what can you do",
		"what tools",
		"what tool",
		"tools you can use",
		"tool you can use",
		"available tools",
		"subagent",
		"subagents",
		"functionality",
		"runtime state",
	}
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// ToolNames lists the tools the agent can use (pipeline.ToolInventory): the persona's frozen
// surface when one is configured, else every registered tool.
func (p *prunerAdapter) ToolNames() []string {
	if len(p.personaToolNames) > 0 {
		return append([]string(nil), p.personaToolNames...)
	}
	if p.tools == nil {
		return nil
	}
	return p.tools.Names()
}

// shouldPinQueryTable reports whether userQuery names a registered agent-owned
// table in hippocampus or explicitly asks to query the agent's database tables
// (#328). Keeps query_table off the surface for unrelated requests.
func shouldPinQueryTable(store *db.Store, agentID, userQuery string) bool {
	lower := strings.ToLower(strings.TrimSpace(userQuery))
	if lower == "" {
		return false
	}
	if store != nil {
		if tables, err := db.NewHippocampusRegistry(store).ListAllTables(context.Background()); err == nil {
			for _, entry := range tables {
				if !entry.AgentOwned {
					continue
				}
				if agentID != "" && entry.CreatedBy != "" && entry.CreatedBy != agentID {
					continue
				}
				fullName := strings.ToLower(strings.TrimSpace(entry.TableName))
				shortName := strings.ToLower(strings.TrimSpace(db.ShortAgentTableName(entry.TableName, entry.CreatedBy)))
				if (fullName != "" && containsIdentifierToken(lower, fullName)) ||
					(shortName != "" && containsIdentifierToken(lower, shortName)) {
					return true
				}
			}
		}
	}
	return asksToQueryAgentDatabaseTables(lower)
}

func asksToQueryAgentDatabaseTables(lower string) bool {
	hasQueryVerb := containsIdentifierToken(lower, "query") ||
		containsIdentifierToken(lower, "sql") ||
		strings.Contains(lower, "select ")
	if !hasQueryVerb {
		return false
	}
	for _, phrase := range []string{
		"database table",
		"database tables",
		"agent-owned database",
		"agent table",
		"agent tables",
		"my table",
		"my tables",
		"your table",
		"your tables",
		"our table",
		"our tables",
		"hippocampus",
	} {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

func containsIdentifierToken(text, ident string) bool {
	if ident == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(text[offset:], ident)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(ident)
		leftOK := start == 0 || !isIdentByte(text[start-1])
		rightOK := end == len(text) || !isIdentByte(text[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}
