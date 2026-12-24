// Code organization: part of package daemon, split from daemon_adapters.go (~500-line cap).
package daemon

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"kopos/internal/agent"
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/llm"
	"kopos/internal/pipeline"
	"kopos/internal/pipeline/turnpolicy"
	"kopos/internal/pipeline/turntext"
	"kopos/internal/session"
)

// prunerAdapter wraps the query-time semantic tool ranker (internal/agent/tools.SelectToolDefs)
// so the pipeline's stageToolPruning can call it without depending on
// the daemon's concrete types. Implements pipeline.ToolPruner.
//
// v1.0.6: ownership of tool selection moved from buildAgentContext into
// this adapter so the pipeline can emit `tool_search.*` trace
// annotations around the call. The adapter does nothing the old code path
// didn't do — it simply moves the seam to where the trace recorder lives.
type prunerAdapter struct {
	store         *db.Store
	tools         *agent.ToolRegistry
	embedClient   *llm.EmbeddingClient
	cfgMu         sync.RWMutex
	toolSearchCfg agenttools.ToolSearchConfig
	// personaToolNames is the persona's frozen tool surface, resolved once at boot
	// (resolvePersonaSurface) and already intersected with the registry (KOP-419).
	// Empty means no freeze is configured, and the pipeline keeps the per-turn rank.
	personaToolNames []string
}

// ApplyHotConfig live-updates tool search pruning settings without restarting
// the daemon (KOP-84).
func (a *prunerAdapter) ApplyHotConfig(next *core.Config) {
	if a == nil || next == nil {
		return
	}
	a.cfgMu.Lock()
	a.toolSearchCfg = resolveToolSearchConfig(next.ToolSearch)
	a.cfgMu.Unlock()
}

type capabilitySummaryAdapter struct {
	mu     sync.RWMutex
	access pipeline.ConfiguredAccessSnapshot
}

func (a *capabilitySummaryAdapter) ApplyHotConfig(next *core.Config) {
	if a == nil || next == nil {
		return
	}
	a.mu.Lock()
	a.access = pipeline.ConfiguredAccessFromConfig(next)
	a.mu.Unlock()
}

func (a *capabilitySummaryAdapter) SummarizeConfiguredAccess(_ context.Context, _ *session.Session, query string) string {
	if a == nil {
		return ""
	}
	a.mu.RLock()
	access := a.access
	a.mu.RUnlock()
	return access.SummaryFor(query)
}

// PruneTools extracts the latest user message as the ranking query and
// delegates to SelectToolDefs. Returns the selected []llm.ToolDef plus
// telemetry stats for the pipeline stage to annotate.
//
// Never returns a non-nil error today — SelectToolDefs already handles
// embedding failures internally by returning a status-annotated stats
// struct. The error position in the signature is reserved so callers
// can be written against the final shape once we surface embedding
// errors upward (planned for the CEIL remediation pass).
func (a *prunerAdapter) PruneTools(ctx context.Context, sess *session.Session) ([]llm.ToolDef, agenttools.ToolSearchStats, error) {
	query := toolPruningQuery(sess)
	cfg := a.resolvedSearchConfig(sess)
	// Single-pass: native set = always-include floor + top query-ranked tools
	// up to cfg.TopK (the catalog is the ranked tail beyond it). Policy
	// filtering and MaxTools enforcement operate on the native set.
	defs, catalog, stats := agenttools.SelectToolDefsWithCatalog(ctx, a.tools, a.embedClient, query, cfg)
	sess.SetToolCatalog(renderToolCatalog(catalog))
	sess.SetCatalogToolNames(catalogToolNames(catalog))
	return defs, stats, nil
}

// ToolCapabilityLexicon exposes the live runtime tool vocabulary to pipeline
// task synthesis. This keeps capability-fit telemetry aligned with the same
// registry later used by PruneTools and prompt construction.
func (a *prunerAdapter) ToolCapabilityLexicon() []string {
	if a == nil || a.tools == nil {
		return nil
	}
	pairs := a.tools.NamesWithDescriptions()
	corpus := make([]string, 0, len(pairs)*2+8)
	hasWebRead := false
	hasBrowser := false
	for _, pair := range pairs {
		name := strings.TrimSpace(pair[0])
		desc := strings.TrimSpace(pair[1])
		if name != "" {
			corpus = append(corpus, name)
		}
		if desc != "" {
			corpus = append(corpus, desc)
		}
		if agenttools.OperationClassForName(name) == agenttools.OperationWebRead {
			hasWebRead = true
		}
		lowerName := strings.ToLower(name)
		lowerDesc := strings.ToLower(desc)
		if strings.Contains(lowerName, "browser") || strings.Contains(lowerDesc, "browser") {
			hasBrowser = true
		}
	}
	if hasWebRead {
		corpus = append(corpus, "web website webpage page url http fetch search browse surf navigate visit latest current")
	}
	if hasBrowser {
		corpus = append(corpus, "browser playwright mcp page browse surf navigate screenshot snapshot")
	}
	return corpus
}

// resolvedSearchConfig produces the per-session ToolSearchConfig used both
// by PruneTools (to drive ranking) and by AlwaysIncluded (to declare the
// pin set to the policy stage). Centralizing the overlay here keeps the
// pin contract observed by the ranker and the policy stage in sync.
func (a *prunerAdapter) resolvedSearchConfig(sess *session.Session) agenttools.ToolSearchConfig {
	a.cfgMu.RLock()
	cfg := a.toolSearchCfg
	cfg.AlwaysInclude = append([]string(nil), cfg.AlwaysInclude...)
	a.cfgMu.RUnlock()
	if sess == nil {
		return cfg
	}
	query := toolPruningQuery(sess)
	if a != nil && a.tools != nil {
		cfg.AlwaysInclude = appendAlwaysInclude(
			cfg.AlwaysInclude,
			explicitlyRequestedRegisteredTools(query, a.tools.Names())...,
		)
		cfg.AlwaysInclude = appendAlwaysInclude(
			cfg.AlwaysInclude,
			requestedWebReadRegisteredTools(query, sess, a.tools.Names())...,
		)
		if shouldPinQueryTable(a.store, sess.AgentID, latestUserMessageContent(sess)) {
			cfg.AlwaysInclude = appendAlwaysInclude(
				cfg.AlwaysInclude,
				registeredToolNames(a.tools.Names(), []string{"query_table"})...,
			)
		}
	}
	if len(sess.SourceArtifacts()) > 0 {
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude, "read_file")
	}
	// An artifact-write turn must keep its write tool on the surface even when the
	// turn profile is not focused_analysis_authoring. The policy already decided
	// this turn REQUIRES artifact-write evidence (RequireArtifactWrite ->
	// RequiredActionEvidence); the pin set, however, was driven only by the tool
	// profile, so the embedding ranker could prune the only write tool below
	// MaxTools and the loop then rejected the model's write_file call as
	// out-of-surface. Live exposure (2026-06-10 freeze-break soak): with the
	// canned direct-write stage removed, artifact_write_tool_execution_required
	// and artifact_write_retry_path_continuity reached the model, which called
	// write_file correctly but found it off the selected surface. Pin whatever
	// write tools are registered, by operation class — not a hardcoded name list.
	if a.tools != nil && hasRequiredOperation(sess, agenttools.OperationArtifactWrite) {
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude, registeredArtifactWriteToolNames(a.tools.Names())...)
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude, registeredToolNames(a.tools.Names(), []string{"read_file"})...)
	}
	// A delegation-required turn must keep the orchestration tool on the surface, for the
	// identical reason as artifact-write above. The policy decided this turn REQUIRES
	// delegation (RequireDelegation -> RequiredActionEvidence: OperationDelegation), but the
	// embedding ranker prunes orchestrate-subagents for low relevance to the task CONTENT
	// ("create a report ..."), so the model was told to delegate, never received the tool,
	// and could only report it was unavailable (2026-06-22 clone soak: request_tools never
	// contained orchestrate-subagents despite the delegation-phase shaping firing). Pin the
	// registered delegation tools by operation class, not a hardcoded name.
	if a.tools != nil && hasRequiredOperation(sess, agenttools.OperationDelegation) {
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude, registeredDelegationToolNames(a.tools.Names())...)
	}
	// A multi-step external workflow keeps a PERSISTENCE tool on the surface, the fourth instance
	// of the same pattern as the three pins above and for the identical reason: the embedding ranker
	// scores write_file as irrelevant to "find a job", so a 97-react-turn workflow ran with thirteen
	// tools of which not one could persist anything (measured 2026-08-10). Without this the agent
	// cannot bank progress even when instructed to, and the recording obligation correctly refuses
	// to fire - guidance the surface cannot satisfy.
	if a.tools != nil && workflowRecordingApplies(sess) {
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude, registeredArtifactWriteToolNames(a.tools.Names())...)
	}
	// A scheduling-required turn keeps the cron tool on the surface — identical class to the
	// delegation/artifact-write force-includes above (the embedding ranker prunes the cron
	// tool for low relevance to the task content, so "schedule X" never receives it).
	if a.tools != nil && hasRequiredOperation(sess, agenttools.OperationScheduling) {
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude, registeredSchedulingToolNames(a.tools.Names())...)
	}
	switch sess.TurnToolProfile() {
	case "focused_inspection":
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude, "glob_files", "list_directory", "read_file")
		// #363: Pin registered write tools by operation class alongside read_file on
		// focused_inspection so a missed write-intent classification still keeps
		// write_file and edit_file on the final pruned surface.
		if a != nil && a.tools != nil {
			cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude, registeredArtifactWriteToolNames(a.tools.Names())...)
		}
	case "focused_analysis_authoring":
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude,
			"inventory_projects", "list_directory", "bash", "search_files", "glob_files", "read_file",
			"write_file", "edit_file", "get_runtime_context",
		)
	case string(turnpolicy.ToolProfileFocusedMemoryAction):
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude,
			"recall_memory", "get_memory_stats", "get_runtime_context", "get_subagent_status",
		)
	}
	if a != nil && a.tools != nil {
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude, registeredToolNames(a.tools.Names(), sess.CarriedToolNames())...)
	}
	return cfg
}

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
