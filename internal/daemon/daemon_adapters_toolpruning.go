// Code organization: part of package daemon, split from daemon_adapters.go (~500-line cap).
package daemon

import (
	"context"
	"strings"
	"unicode"

	"kopos/internal/agent"
	agenttools "kopos/internal/agent/tools"
	"kopos/internal/db"
	"kopos/internal/llm"
	"kopos/internal/pipeline"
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
	tools         *agent.ToolRegistry
	embedClient   *llm.EmbeddingClient
	toolSearchCfg agenttools.ToolSearchConfig
}

type capabilitySummaryAdapter struct {
	store      *db.Store
	tools      *agent.ToolRegistry
	promptBase agent.PromptConfig
	skillNames func() []string
	access     pipeline.ConfiguredAccessSnapshot
}

func (a *capabilitySummaryAdapter) Summarize(ctx context.Context, sess *session.Session, query string) string {
	if a == nil {
		return ""
	}
	cfg := a.promptBase
	if sess != nil && sess.AgentName != "" && sess.AgentName != "default" {
		cfg.AgentName = sess.AgentName
	}
	if a.tools != nil {
		cfg.ToolNames = a.tools.Names()
		cfg.ToolDescs = a.tools.NamesWithDescriptions()
	}
	cfg.Skills = skillNamesForPrompt(sess, a.skillNames)
	return buildCapabilitySummary(ctx, a.store, cfg, nil, query)
}

func (a *capabilitySummaryAdapter) SummarizeConfiguredAccess(_ context.Context, _ *session.Session, query string) string {
	if a == nil {
		return ""
	}
	return a.access.SummaryFor(query)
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
	cfg := a.toolSearchCfg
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
			requestedWebReadRegisteredTools(query, a.tools.Names())...,
		)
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
	case "focused_analysis_authoring":
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude,
			"inventory_projects", "list_directory", "bash", "search_files", "glob_files", "read_file",
			"write_file", "edit_file", "get_runtime_context",
		)
	case "focused_tool_demonstration":
		// Capability snapshot text already describes tools. The proof path for
		// a tool demonstration should stay on low-risk action/read tools.
		cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude,
			"inventory_projects", "list_directory", "glob_files", "read_file", "get_runtime_context",
		)
	case string(pipeline.ToolProfileFocusedMemoryAction):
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

func requestedWebReadRegisteredTools(query string, registered []string) []string {
	normalizedQuery := normalizeToolMentionText(query)
	if normalizedQuery == "" || len(registered) == 0 || !pipeline.IsFreshExternalInfoRequest(query) {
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

func explicitlyRequestedRegisteredTools(query string, registered []string) []string {
	normalizedQuery := normalizeToolMentionText(query)
	if normalizedQuery == "" || len(registered) == 0 || !containsToolRequestVerb(normalizedQuery) {
		return nil
	}
	queryWords := strings.Fields(normalizedQuery)
	out := make([]string, 0, len(registered))
	for _, name := range registered {
		needle := normalizeToolMentionText(name)
		if needle == "" {
			continue
		}
		if explicitToolMention(normalizedQuery, queryWords, needle) {
			out = append(out, name)
		}
	}
	return out
}

func explicitToolMention(normalizedQuery string, queryWords []string, normalizedToolName string) bool {
	for _, verb := range []string{"use", "using", "call", "invoke", "run"} {
		if containsNormalizedPhrase(normalizedQuery, verb+" "+normalizedToolName) ||
			containsNormalizedPhrase(normalizedQuery, verb+" the "+normalizedToolName) ||
			containsNormalizedPhrase(normalizedQuery, verb+" "+normalizedToolName+" tool") ||
			containsNormalizedPhrase(normalizedQuery, verb+" the "+normalizedToolName+" tool") {
			return true
		}
	}
	if !containsToolNounNearName(queryWords, strings.Fields(normalizedToolName), 4) {
		return false
	}
	for _, verb := range []string{"reattempt", "retry", "try", "use", "using", "call", "invoke", "run"} {
		if containsNormalizedPhrase(normalizedQuery, verb) {
			return true
		}
	}
	return false
}

func containsToolRequestVerb(normalizedQuery string) bool {
	for _, verb := range []string{"use", "using", "call", "invoke", "run", "reattempt", "retry", "try"} {
		if containsNormalizedPhrase(normalizedQuery, verb) {
			return true
		}
	}
	return false
}

func containsToolNounNearName(queryWords, nameWords []string, maxDistance int) bool {
	if len(queryWords) == 0 || len(nameWords) == 0 {
		return false
	}
	for i := 0; i <= len(queryWords)-len(nameWords); i++ {
		matched := true
		for j, word := range nameWords {
			if queryWords[i+j] != word {
				matched = false
				break
			}
		}
		if !matched {
			continue
		}
		for k, word := range queryWords {
			if word != "tool" {
				continue
			}
			if absInt(k-i) <= maxDistance || absInt(k-(i+len(nameWords)-1)) <= maxDistance {
				return true
			}
		}
	}
	return false
}

func normalizeToolMentionText(text string) string {
	text = strings.ToLower(strings.TrimSpace(text))
	var b strings.Builder
	b.Grow(len(text))
	lastSpace := true
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
			continue
		}
		if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func containsNormalizedPhrase(haystack, needle string) bool {
	needle = strings.TrimSpace(needle)
	if haystack == "" || needle == "" {
		return false
	}
	return strings.Contains(" "+haystack+" ", " "+needle+" ")
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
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
	} else if pipeline.LooksLikeFreshExternalInfoContinuation(base) {
		if prior := latestFreshExternalUserMessage(base, sess.Messages()); prior != "" {
			base = strings.TrimSpace(base + "\n\nPrior live-info request context for tool selection:\n" + prior)
		}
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

func latestFreshExternalUserMessage(current string, messages []llm.Message) string {
	current = strings.TrimSpace(current)
	skippedCurrent := false
	for i := len(messages) - 1; i >= 0; i-- {
		msg := messages[i]
		if msg.Role != "user" {
			continue
		}
		prior := strings.TrimSpace(msg.Content)
		if prior == "" {
			continue
		}
		if !skippedCurrent && prior == current {
			skippedCurrent = true
			continue
		}
		if pipeline.IsFreshExternalInfoRequest(prior) {
			return prior
		}
	}
	return ""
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
