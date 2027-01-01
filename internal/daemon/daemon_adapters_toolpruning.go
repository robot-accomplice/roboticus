// Code organization: part of package daemon, split from daemon_adapters.go (~500-line cap).
package daemon

import (
	"context"
	"strings"
	"sync"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/pipeline/turnpolicy"
	"roboticus/internal/session"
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
	if sess != nil && sess.ReadOnlyToolSurface() {
		catalog = filterReadOnlyCatalog(catalog)
	}
	sess.SetToolCatalog(renderToolCatalogWithMaxRunes(catalog, cfg.CatalogDescMaxRunes))
	sess.SetCatalogToolNames(catalogToolNames(catalog))
	return defs, stats, nil
}

func filterReadOnlyCatalog(entries []agenttools.ToolCatalogEntry) []agenttools.ToolCatalogEntry {
	if len(entries) == 0 {
		return nil
	}
	out := make([]agenttools.ToolCatalogEntry, 0, len(entries))
	for _, e := range entries {
		if agenttools.IsReadOnlyExploration(e.Name) {
			out = append(out, e)
		}
	}
	return out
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
	// A web-actuation-required turn keeps its actuation tools plus browser_read_page so the
	// model can inspect live refs and act without pruning dropping the actuation surface (KOP-83).
	if a.tools != nil && hasRequiredOperation(sess, agenttools.OperationWebActuate) {
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude, registeredWebActuateToolNames(a.tools.Names())...)
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude, registeredToolNames(a.tools.Names(), []string{"browser_read_page"})...)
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
