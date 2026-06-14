package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	"roboticus/internal/agent/memory"
	"roboticus/internal/agent/policy"
	"roboticus/internal/agent/skills"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/session"
)

// ---------------------------------------------------------------------------
// Adapter types: bridge concrete agent types to pipeline interfaces.
// These are private wiring glue — not reusable outside the composition root.
// ---------------------------------------------------------------------------

// injectionAdapter wraps *agent.InjectionDetector → pipeline.InjectionChecker.
type injectionAdapter struct {
	det *agent.InjectionDetector
}

func (a *injectionAdapter) CheckInput(text string) core.ThreatScore {
	return a.det.CheckInput(text)
}

func (a *injectionAdapter) Sanitize(text string) string {
	return a.det.Sanitize(text)
}

// retrieverAdapter wraps *memory.Retriever → pipeline.MemoryRetriever.
type retrieverAdapter struct {
	r *memory.Retriever
}

func (a *retrieverAdapter) Retrieve(ctx context.Context, sessionID, query string, budget int) string {
	if a.r == nil {
		return ""
	}
	// Per-request intent classification travels via context value —
	// never a field on the shared *Retriever. Pre-v1.0.6 this adapter
	// called a.r.SetIntents(...) before Retrieve, which mutated state on
	// a struct shared across concurrent turns and could bleed intents
	// from one request into another's routing plan.
	if strings.TrimSpace(query) != "" {
		reg := pipeline.NewIntentRegistry()
		intent, conf := reg.Classify(query)
		ctx = memory.WithIntents(ctx, []memory.IntentSignal{{
			Label:      string(intent),
			Confidence: conf,
		}})
	}
	return a.r.Retrieve(ctx, sessionID, query, budget)
}

// ingestorAdapter wraps *memory.Manager → pipeline.Ingestor.
type ingestorAdapter struct {
	m *memory.Manager
}

func (a *ingestorAdapter) IngestTurn(ctx context.Context, session *session.Session) {
	a.m.IngestTurn(ctx, session)
}

// resolveToolSearchConfig translates the operator-facing core.ToolSearchConfig
// into the agent-local agenttools.ToolSearchConfig used at ranking time.
// Zero-valued fields fall back to the package default so a partially-filled
// TOML section still gets sensible knobs without the operator having to
// redeclare every value.
func resolveToolSearchConfig(c core.ToolSearchConfig) agenttools.ToolSearchConfig {
	d := agenttools.DefaultToolSearchConfig()

	topK := c.TopK
	if topK <= 0 {
		topK = d.TopK
	}
	tokenBudget := c.TokenBudget
	if tokenBudget <= 0 {
		tokenBudget = d.TokenBudget
	}
	alwaysInclude := c.AlwaysInclude
	if alwaysInclude == nil {
		alwaysInclude = d.AlwaysInclude
	}

	return agenttools.ToolSearchConfig{
		TopK:          topK,
		TokenBudget:   tokenBudget,
		AlwaysInclude: alwaysInclude,
	}
}

// prunerAdapter wraps the query-time semantic tool ranker (internal/agent/tools.SelectToolDefs)
// so the pipeline's stageToolPruning can call it without depending on
// the daemon's concrete types. Implements pipeline.ToolPruner.
//
// v1.0.6: ownership of tool selection moved from buildAgentContext into
// this adapter so the pipeline can emit `tool_search.*` trace
// annotations around the call (matching Rust's
// crates/roboticus-pipeline/src/core/tool_prune.rs). The adapter does
// nothing the old code path didn't do — it simply moves the seam to
// where the trace recorder lives.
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
	if a.skillNames != nil {
		cfg.Skills = a.skillNames()
	}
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

// AlwaysIncluded implements pipeline.AlwaysIncluder so the policy stage
// can preserve operator-pinned tool names through `filterToolDefsForPolicy`
// (operation-class admit list) and `MaxTools` truncation. The set is the
// same one PruneTools constructs from the session-derived overlays, so the
// pin contract observed by the agent loop matches the pin contract observed
// by the ranker.
func (a *prunerAdapter) AlwaysIncluded(sess *session.Session) []string {
	if a == nil {
		return nil
	}
	cfg := a.resolvedSearchConfig(sess)
	if len(cfg.AlwaysInclude) == 0 {
		return nil
	}
	out := make([]string, len(cfg.AlwaysInclude))
	copy(out, cfg.AlwaysInclude)
	return out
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
	return cfg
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
	if note := strings.TrimSpace(sess.TurnExecutionNote()); note != "" {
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
	if len(entries) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("Tool catalog — additional tools you can load with request_tools(names):\n")
	for _, e := range entries {
		sb.WriteString("- ")
		sb.WriteString(e.Name)
		sb.WriteString(" — ")
		sb.WriteString(e.Description)
		sb.WriteByte('\n')
	}
	return strings.TrimRight(sb.String(), "\n")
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
	if hasRequiredOperation(sess, agenttools.OperationMemoryRead) && sess.TurnToolProfile() == string(pipeline.ToolProfileFocusedMemoryAction) {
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

func applyPromptProfileForSession(ctx context.Context, store *db.Store, sess *session.Session, cfg agent.PromptConfig) (agent.PromptConfig, string) {
	if sess == nil {
		return cfg, "orchestrator"
	}
	sess.SetAgentRole("orchestrator")
	if sess.AgentName != "" && sess.AgentName != "default" {
		cfg.AgentName = sess.AgentName
	}
	isSubagent, err := db.IsSubagentName(ctx, store, sess.AgentID)
	if err != nil {
		log.Warn().Err(err).Str("agent_id", sess.AgentID).Msg("subagent role lookup failed, falling back to orchestrator prompt profile")
		return cfg, "orchestrator"
	}
	if !isSubagent {
		return cfg, "orchestrator"
	}
	sess.SetAgentRole("subagent")
	cfg.IsSubagent = true
	cfg.Personality = ""
	cfg.Operator = ""
	cfg.Directives = ""
	return cfg, "subagent_minimal"
}

// buildAgentContext assembles a ContextBuilder with system prompt, PRUNED
// tool defs, and pipeline-prepared memory. Shared by executorAdapter and
// streamAdapter.
//
// v1.0.6: retriever and store are no longer parameters — see the memory
// injection block below for why. The pipeline's Stage 8.5 is the single
// authority for memory preparation; this adapter just reads what the
// pipeline already wrote to the session.
//
// v1.0.6 Rust-parity (tool_search port): the tool set injected into the
// LLM request is SEMANTICALLY PRUNED against the current user query,
// not bulk-injected. Matches Rust's roboticus-agent/src/tool_search.rs.
// Pruning is done ONCE per user request and cached on the
// ContextBuilder; the ReAct loop reuses the same pruned set for every
// iteration of that user request.
//
// Callers pass embedClient (for query embedding) and toolSearchCfg
// (pruning knobs: top_k, token_budget, always_include).
// If embedClient is nil or the embedding call fails, pruning falls
// back to always_include + the tool set sorted by registration order
// within budget — callers still get a bounded tool surface, just
// without query-relevance ranking.
func buildAgentContext(ctx context.Context, sess *session.Session, store *db.Store, tools *agent.ToolRegistry, embedClient *llm.EmbeddingClient, toolSearchCfg agenttools.ToolSearchConfig, promptCfg agent.PromptConfig, budgetCfg *core.ContextBudgetConfig, cacheCfg *core.CacheConfig) *agent.ContextBuilder {
	ccfg := agent.DefaultContextConfig()
	if budgetCfg != nil {
		ccfg.BudgetConfig = budgetCfg
	}
	// Prompt compression gate (SYS-01-005). This remains benchmark-only
	// on the current runtime: the config wire still exists so controlled
	// comparison soaks can exercise the live request path, but the
	// feature is disabled by default and is not recommended for normal
	// operator-facing use.
	if cacheCfg != nil {
		ccfg.PromptCompression = cacheCfg.PromptCompression
		ccfg.CompressionTargetRatio = cacheCfg.CompressionTargetRatio
	}
	ctxBuilder := agent.NewContextBuilder(ccfg)

	// Tool pruning: primary owner is the pipeline's stageToolPruning
	// (internal/pipeline/pipeline_run_stages.go). When the pipeline ran,
	// `sess.SelectedToolDefs()` is non-nil and carries exactly the set
	// the pipeline chose, annotated on the trace under `tool_search.*`.
	//
	// When a caller bypasses the pipeline (tests that drive the
	// executor adapter directly, or ad-hoc tooling), the session will
	// not have a pruned set. In that case this adapter runs the same
	// ranker inline as a defensive fallback so the tool surface is
	// still bounded — the only thing lost is the pipeline-trace
	// annotation, which is fine for non-pipeline callers.
	//
	// See internal/agent/tools/tool_search.go for the algorithm and
	// config defaults (TopK=15, TokenBudget=4000, MCPPenalty=0.05).
	// Pre-v1.0.6 this path did `tools.ToolDefs()` — bulk injection of
	// all 46 tools (~5886 tokens). Every production turn carried ~47%
	// more context overhead than Rust's pipeline. Closing that
	// regression here; the ownership move to the pipeline stage is
	// tracked in docs/parity-forensics/systems/02-tool-exposure-pruning-and-execution-loop.md.
	var (
		selectedDefs []llm.ToolDef
		searchStats  agenttools.ToolSearchStats
		searchSource string
		selectedSet  bool
	)
	if pruned := sess.SelectedToolDefs(); pruned != nil {
		selectedDefs = pruned
		searchSource = "pipeline"
		selectedSet = true
		ctxBuilder.SetTools(selectedDefs)
		ctxBuilder.SetToolCatalog(sess.ToolCatalog())
	} else if tools != nil {
		query := toolPruningQuery(sess)
		cfg := toolSearchCfg
		if len(sess.SourceArtifacts()) > 0 {
			cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude, "read_file")
		}
		var catalog []agenttools.ToolCatalogEntry
		selectedDefs, catalog, searchStats = agenttools.SelectToolDefsWithCatalog(ctx, tools, embedClient, query, cfg)
		searchSource = "fallback"
		selectedSet = true
		ctxBuilder.SetTools(selectedDefs)
		ctxBuilder.SetToolCatalog(renderToolCatalog(catalog))
	}

	cfg, promptProfile := applyPromptProfileForSession(ctx, store, sess, promptCfg)
	// Keep the prompt-layer roster aligned with the structured tool surface
	// sent in llm.Request.Tools. Pre-v1.0.6 this block kept the daemon boot's
	// full registry roster in PromptConfig while the request carried a pruned
	// set, which told the model about tools it could not actually call.
	if selectedSet {
		cfg.ToolNames, cfg.ToolDescs = promptToolSurface(selectedDefs)
	}
	cfg.CapabilitySummary = buildCapabilitySummary(
		ctx,
		store,
		cfg,
		selectedDefs,
		latestUserMessageContent(sess),
	)
	// Configured-access facts are pipeline-owned (stagePrepareInference) and
	// carried on the session; the prompt injects them as model-facing grounding
	// for integration-access turns. They are never the user-facing answer.
	cfg.ConfiguredAccessSummary = sess.ConfiguredAccessSummary()
	cfg.InspectionTarget = sess.InspectionTargetSummary()
	cfg.FailedSources = sess.PriorFailedSourcesSummary()
	cfg.DestinationTarget = sess.DestinationTargetSummary()
	cfg.ToolProfile = sess.TurnToolProfile()
	cfg.ProofObligations = buildTurnProofObligations(sess, selectedDefs)
	systemPrompt := agent.BuildSystemPrompt(cfg)

	// HMAC trust boundary: wrap system prompt so model output verification
	// can detect forged prompt injections (Rust parity).
	if len(cfg.BoundaryKey) > 0 {
		systemPrompt = agent.TagContent(systemPrompt, cfg.BoundaryKey)
		// Sanity check: verify immediately after injection (matches Rust).
		if _, ok := agent.VerifyHMACBoundary(systemPrompt, cfg.BoundaryKey); !ok {
			log.Error().Msg("HMAC boundary verification failed immediately after injection")
		}
	}

	ctxBuilder.SetSystemPrompt(systemPrompt)

	log.Info().
		Str("agent_name", cfg.AgentName).
		Str("prompt_profile", promptProfile).
		Int("personality_len", len(cfg.Personality)).
		Int("firmware_len", len(cfg.Firmware)).
		Int("prompt_len", len(systemPrompt)).
		Int("selected_tool_count", len(selectedDefs)).
		Str("tool_search_source", searchSource).
		Int("fallback_tool_defs_before", searchStats.CandidatesConsidered).
		Int("fallback_tool_defs_after", searchStats.CandidatesSelected).
		Int("fallback_tool_token_savings", searchStats.TokenSavings).
		Str("fallback_tool_search_status", searchStats.EmbeddingStatus).
		Int("tool_names_in_prompt", len(cfg.ToolNames)).
		Int("tool_catalog_size", len(sess.ToolCatalog())).
		Bool("memory_ctx_present", sess.MemoryContext() != "").
		Bool("memory_idx_present", sess.MemoryIndex() != "").
		Msg("context built for inference")

	// Memory injection: pipeline-owned.
	//
	// The pipeline's Stage 8.5 (internal/pipeline/pipeline_run_stages.go,
	// stageMemoryRetrieval) is the single authority for preparing memory
	// context + memory index on the session. By the time this adapter runs
	// (inside the pipeline's inference stage), Stage 8.5 has already:
	//
	//   * populated MemoryIndex unconditionally (the recall handle that the
	//     model uses for on-demand lookups; always present, even when no
	//     retrieval was run, so the model can call recall_memory(id))
	//   * populated MemoryContext IFF retrieval strategy != "none" (working
	//     memory + ambient + filtered tiered evidence); empty means the
	//     strategy decided no retrieval was useful for this turn
	//
	// Pre-v1.0.6 this adapter had a FALLBACK path that reconstructed both
	// if the session fields were empty (RetrieveDirectOnly +
	// BuildMemoryIndex inline). The v1.0.6 architecture audit flagged that
	// fallback as a "pipeline is single behavioral authority" violation —
	// when Stage 8.5 decided "no retrieval needed" for an early-turn
	// simple request, the fallback ignored that decision and retrieved
	// anyway. That's split-brain: two code paths producing memory, one
	// outside the pipeline. The fix is to trust the pipeline's output
	// verbatim and serve whatever it prepared (including empty).
	//
	// Rust architecture (retrieval.rs lines 235-258):
	//   "Memory = index, not storage. Only working memory and recent activity
	//   are injected directly (cheap, session-scoped, always relevant).
	//   All other tiers are index-only — the model calls recall_memory(id)
	//   to fetch full content on demand."
	//
	// CRITICAL: Do NOT inject full episodic/semantic/procedural/relationship
	// content. If the model sees a blob of "memories" it assumes that's
	// everything and never calls recall_memory — leading to confabulation
	// when the topic isn't in the injected block.
	if memCtx := sess.MemoryContext(); memCtx != "" {
		ctxBuilder.SetMemory(memCtx)
	}
	if memIdx := sess.MemoryIndex(); memIdx != "" {
		ctxBuilder.SetMemoryIndex(memIdx)
	}

	// Hippocampus summary: pipeline-owned (stageHippocampusSummary).
	// When present, it joins the assembled system-prompt stream as an
	// additional ambient note so the model knows which agent-owned
	// tables, knowledge sources, and system tables are available
	// without having to call get_memory_stats or a registry tool every
	// turn. Matches Rust parity (context_builder.rs:356-369).
	//
	// Consumers that bypass the pipeline (non-pipeline test paths)
	// will see an empty summary here; injection is gated on non-empty
	// so there's no risk of an empty system message reaching the
	// model.
	if hippo := sess.HippocampusSummary(); hippo != "" {
		ctxBuilder.AppendSystemNote(hippo)
	}
	appendCheckpointRestoreNote(ctx, ctxBuilder, store, sess)

	return ctxBuilder
}

func appendCheckpointRestoreNote(ctx context.Context, ctxBuilder *agent.ContextBuilder, store *db.Store, sess *session.Session) {
	if store == nil || sess == nil || strings.TrimSpace(sess.ID) == "" {
		return
	}
	rec, err := db.NewCheckpointRepository(store).LoadLatestRecord(ctx, sess.ID)
	if err != nil || rec == nil {
		return
	}
	note := formatCheckpointRestoreNote(*rec)
	if note == "" {
		return
	}
	ctxBuilder.AppendSystemNote(note)
}

func formatCheckpointRestoreNote(rec db.CheckpointRecord) string {
	const summaryCap = 1200
	const tasksCap = 400
	const digestCap = 400

	summary := strings.TrimSpace(rec.MemorySummary)
	digest := strings.TrimSpace(rec.ConversationDigest)
	tasks := strings.TrimSpace(rec.ActiveTasks)
	if summary == "" && digest == "" && tasks == "" {
		return ""
	}

	var parts []string
	if summary != "" {
		header := "Session checkpoint restore"
		if rec.TurnCount > 0 {
			header = fmt.Sprintf("Session checkpoint restore (turn_count=%d)", rec.TurnCount)
		}
		parts = append(parts, header+": "+truncateForNote(summary, summaryCap))
	} else if rec.TurnCount > 0 {
		parts = append(parts, fmt.Sprintf("Session checkpoint restore (turn_count=%d)", rec.TurnCount))
	}
	if tasks != "" {
		parts = append(parts, "Active tasks: "+truncateForNote(tasks, tasksCap))
	}
	if digest != "" {
		parts = append(parts, "Conversation digest: "+truncateForNote(digest, digestCap))
	}
	return "[Checkpoint Restore]\n" + strings.Join(parts, "\n")
}

func truncateForNote(s string, max int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if max <= 0 || len(s) <= max {
		return s
	}
	if max <= 3 {
		return s[:max]
	}
	return s[:max-3] + "..."
}

// executorAdapter wraps the full agent loop deps → pipeline.ToolExecutor.
//
// v1.0.6: retriever and store were removed. Memory preparation is the
// pipeline's responsibility (Stage 8.5); the executor just reads what
// the pipeline wrote to the session. See buildAgentContext for details.
//
// v1.0.6 Rust-parity (tool_search port): embedClient + toolSearchCfg
// added so buildAgentContext can do query-time tool pruning via
// agenttools.SelectToolDefs instead of bulk-injecting the full
// registry.
type executorAdapter struct {
	llmSvc          *llm.Service
	store           *db.Store
	tools           *agent.ToolRegistry
	policy          *policy.Engine
	approvals       *policy.ApprovalManager
	injection       *agent.InjectionDetector
	memMgr          *memory.Manager
	embedClient     *llm.EmbeddingClient
	toolSearchCfg   agenttools.ToolSearchConfig
	promptConfig    agent.PromptConfig
	budgetCfg       *core.ContextBudgetConfig
	cacheCfg        *core.CacheConfig
	maxTurnDuration time.Duration
	toolRecorder    agent.ToolCallRecorder
	skillNames      func() []string
}

func (a *executorAdapter) RunLoop(ctx context.Context, sess *session.Session) (string, int, error) {
	promptCfg := a.promptConfig
	if a.skillNames != nil {
		promptCfg.Skills = a.skillNames()
	}
	ctxBuilder := buildAgentContext(ctx, sess, a.store, a.tools, a.embedClient, a.toolSearchCfg, promptCfg, a.budgetCfg, a.cacheCfg)
	ctxBuilder.SetModelContextWindow(llm.ContextWindowForModel(a.llmSvc.Primary()))

	loopCfg := agent.DefaultLoopConfig()
	loopCfg.MaxLoopDuration = effectiveLoopDuration(a.maxTurnDuration, sess, loopCfg.MaxLoopDuration, a.llmSvc.ModelCallTimeout(a.llmSvc.Primary()))
	// Output trust-boundary verification must use the SAME key that tagged the
	// system prompt (promptCfg.BoundaryKey), or model output can't be checked
	// against forged boundaries.
	loopCfg.BoundarySecret = promptCfg.BoundaryKey
	loop := agent.NewLoop(loopCfg, agent.LoopDeps{
		LLM:       a.llmSvc,
		Tools:     a.tools,
		Recorder:  a.toolRecorder,
		Policy:    a.policy,
		Approvals: a.approvals,
		Injection: a.injection,
		Memory:    a.memMgr,
		Context:   ctxBuilder,
		Store:     a.store,
	})

	content, err := loop.Run(ctx, sess)
	return content, loop.TurnCount(), err
}

func effectiveLoopDuration(configured time.Duration, sess *session.Session, fallback time.Duration, modelCallTimeout time.Duration) time.Duration {
	duration := configured
	if duration <= 0 {
		duration = fallback
	}
	if duration <= 0 {
		duration = 300 * time.Second
	}
	if minimum := minimumLoopDurationForTurn(sess); minimum > duration {
		duration = minimum
	}
	// Floor the deadline by the model's own turn budget so a slow local model is
	// not killed mid-call by a model-blind global budget (a single qwen3:14b
	// inference can exceed the 90s AutonomyMaxTurnDurationSecs default). 0 means
	// the model's provider is unknown — leave the configured budget alone.
	if modelFloor := llm.TurnBudgetForCallTimeout(modelCallTimeout); modelFloor > duration {
		duration = modelFloor
	}
	return duration
}

func minimumLoopDurationForTurn(sess *session.Session) time.Duration {
	if sess == nil {
		return 0
	}
	switch sess.TurnWeight() {
	case string(pipeline.TurnWeightHeavy):
		return 300 * time.Second
	}
	switch sess.TurnToolProfile() {
	case string(pipeline.ToolProfileFocusedAuthoring),
		string(pipeline.ToolProfileFocusedAnalysisAuthoring),
		string(pipeline.ToolProfileFocusedSourceCode):
		return 300 * time.Second
	default:
		return 0
	}
}

type toolCallRecorderAdapter struct {
	store *db.Store
}

func (a *toolCallRecorderAdapter) RecordToolExecution(ctx context.Context, rec agent.ToolExecutionRecord) error {
	if a == nil || a.store == nil || rec.TurnID == "" {
		return nil
	}
	repo := db.NewToolsRepository(a.store)
	return repo.Record(ctx, db.ToolCallRow{
		ID:         rec.TurnID + ":" + rec.ToolCallID,
		TurnID:     rec.TurnID,
		ToolName:   rec.ToolName,
		Input:      rec.Input,
		Output:     rec.Output,
		Status:     rec.Status,
		DurationMs: rec.DurationMs,
	})
}

// nicknameAdapter wraps *llm.Service + *db.Store → pipeline.NicknameRefiner.
//
// APPROVED OFF-PIPELINE LLM CALLER: Nickname refinement is a cosmetic post-turn
// decoration (generating a short session title from the first user message).
// It is not agent inference, does not affect behavior, and has no policy or
// guard chain requirements. Calling llm.Complete directly avoids pipeline
// overhead for a trivial 20-token generation.
type nicknameAdapter struct {
	llm   *llm.Service
	store *db.Store
}

func (a *nicknameAdapter) Refine(ctx context.Context, session *session.Session) {
	// Find first user message to use as basis for title generation.
	var firstUserMsg string
	for _, m := range session.Messages() {
		if m.Role == "user" {
			firstUserMsg = m.Content
			break
		}
	}
	if firstUserMsg == "" {
		return
	}

	// Truncate long messages for the prompt.
	snippet := firstUserMsg
	if len(snippet) > 200 {
		snippet = snippet[:200]
	}

	req := &llm.Request{
		Messages: []llm.Message{
			{Role: "system", Content: "Generate a concise 2-4 word title for a conversation that starts with the following message. Respond with ONLY the title, no quotes or punctuation."},
			{Role: "user", Content: snippet},
		},
		MaxTokens: 20,
	}

	resp, err := a.llm.Complete(ctx, req)
	if err != nil {
		log.Warn().Err(err).Str("session", session.ID).Msg("nickname refinement LLM call failed")
		return
	}

	title := strings.TrimSpace(resp.Content)
	if title == "" || len(title) > 60 {
		return
	}

	_, err = a.store.ExecContext(ctx,
		`UPDATE sessions SET nickname = ? WHERE id = ?`,
		title, session.ID,
	)
	if err != nil {
		log.Warn().Err(err).Str("session", session.ID).Msg("failed to update session nickname")
	}
}

// skillAdapter bridges skills.Matcher → pipeline.SkillMatcher.
type skillAdapter struct {
	matcher *skills.Matcher
	tools   *agent.ToolRegistry
	store   *db.Store
}

func (a *skillAdapter) TryMatch(ctx context.Context, session *session.Session, content string) *pipeline.Outcome {
	skill := a.matcher.Match(content)
	if skill == nil {
		return nil
	}

	switch skill.Type {
	case skills.Instruction:
		a.touchSkillUsage(ctx, skill.Name())
		// Instruction skills return their body directly as the response.
		return &pipeline.Outcome{
			SessionID: session.ID,
			Content:   skill.Body,
		}
	case skills.Structured:
		return a.executeToolChain(ctx, session, skill, content)
	}
	return nil
}

// executeToolChain runs each step in a structured skill's tool chain sequentially,
// passing the previous step's output as context to the next step via a params
// substitution variable. Returns nil to fall through to inference if the skill
// has no tool chain or the tool registry is unavailable.
func (a *skillAdapter) executeToolChain(ctx context.Context, sess *session.Session, skill *skills.Skill, userInput string) *pipeline.Outcome {
	chain := skill.Manifest.ToolChain
	if len(chain) == 0 || a.tools == nil {
		log.Debug().Str("skill", skill.Name()).Msg("structured skill has no tool chain or no tool registry; falling through to inference")
		return nil
	}

	tctx := &agent.ToolContext{
		SessionID: sess.ID,
		AgentName: sess.AgentName,
	}

	var lastOutput string
	for i, step := range chain {
		tool := a.tools.Get(step.ToolName)
		if tool == nil {
			log.Warn().Str("tool", step.ToolName).Int("step", i).Str("skill", skill.Name()).Msg("tool not found in registry; aborting skill chain")
			return &pipeline.Outcome{
				SessionID: sess.ID,
				Content:   fmt.Sprintf("Skill %q failed: tool %q not found (step %d)", skill.Name(), step.ToolName, i+1),
			}
		}

		// Build params JSON: merge default params with dynamic substitutions.
		params := a.buildParams(step.Params, userInput, lastOutput)

		result, err := tool.Execute(ctx, params, tctx)
		if err != nil {
			log.Warn().Err(err).Str("tool", step.ToolName).Int("step", i).Str("skill", skill.Name()).Msg("tool chain step failed")
			return &pipeline.Outcome{
				SessionID: sess.ID,
				Content:   fmt.Sprintf("Skill %q failed at step %d (%s): %v", skill.Name(), i+1, step.ToolName, err),
			}
		}

		if result != nil {
			lastOutput = result.Output
		}
	}

	if lastOutput == "" {
		lastOutput = fmt.Sprintf("Skill %q completed successfully.", skill.Name())
	}
	a.touchSkillUsage(ctx, skill.Name())

	return &pipeline.Outcome{
		SessionID: sess.ID,
		Content:   lastOutput,
	}
}

func (a *skillAdapter) touchSkillUsage(ctx context.Context, name string) {
	if a == nil || a.store == nil || strings.TrimSpace(name) == "" {
		return
	}
	if err := db.NewSkillsRepository(a.store).TouchSkillUsage(ctx, name); err != nil && !errors.Is(err, db.ErrNoRowsAffected) {
		log.Debug().Err(err).Str("skill", name).Msg("skill usage touch failed")
	}
}

// buildParams constructs a JSON params string for a tool invocation.
// It substitutes {{input}} with the user's message and {{previous}} with the
// output of the previous tool chain step.
func (a *skillAdapter) buildParams(defaults map[string]string, userInput, previousOutput string) string {
	if len(defaults) == 0 {
		// No explicit params — pass the user input directly.
		return userInput
	}

	resolved := make(map[string]string, len(defaults))
	for k, v := range defaults {
		v = strings.ReplaceAll(v, "{{input}}", userInput)
		v = strings.ReplaceAll(v, "{{previous}}", previousOutput)
		resolved[k] = v
	}

	data, err := json.Marshal(resolved)
	if err != nil {
		return userInput
	}
	return string(data)
}

// streamAdapter wraps agent context builder deps → pipeline.StreamPreparer.
//
// v1.0.6: retriever and store were removed. See executorAdapter note.
// Also carries embedClient + toolSearchCfg for query-time tool
// pruning (Rust parity: tool_search.rs).
type streamAdapter struct {
	llmSvc        *llm.Service
	store         *db.Store
	tools         *agent.ToolRegistry
	embedClient   *llm.EmbeddingClient
	toolSearchCfg agenttools.ToolSearchConfig
	promptConfig  agent.PromptConfig
	budgetCfg     *core.ContextBudgetConfig
	cacheCfg      *core.CacheConfig
	skillNames    func() []string
}

func (a *streamAdapter) PrepareStream(ctx context.Context, sess *session.Session) (*llm.Request, error) {
	promptCfg := a.promptConfig
	if a.skillNames != nil {
		promptCfg.Skills = a.skillNames()
	}
	ctxBuilder := buildAgentContext(ctx, sess, a.store, a.tools, a.embedClient, a.toolSearchCfg, promptCfg, a.budgetCfg, a.cacheCfg)
	ctxBuilder.SetModelContextWindow(llm.ContextWindowForModel(a.llmSvc.Primary()))
	req := ctxBuilder.BuildRequest(sess)
	req.Stream = true
	return req, nil
}
