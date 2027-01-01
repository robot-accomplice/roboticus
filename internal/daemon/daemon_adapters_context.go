// Code organization: part of package daemon, split from daemon_adapters.go (~500-line cap).
package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/session"
	"roboticus/internal/textutil"
)

func applyPromptProfileForSession(ctx context.Context, store *db.Store, sess *session.Session, cfg agent.PromptConfig) (agent.PromptConfig, string) {
	if sess == nil {
		return cfg, "orchestrator"
	}
	sess.SetAgentRole("orchestrator")
	if sess.AgentName != "" && sess.AgentName != "default" {
		cfg.AgentName = sess.AgentName
	}
	isSubagent, err := db.IsSubagentName(ctx, db.QuerierOrNil(store), sess.AgentID)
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
// not bulk-injected. Matches the Rust implementation.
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
func buildAgentContext(ctx context.Context, sess *session.Session, store *db.Store, tools *agent.ToolRegistry, embedClient *llm.EmbeddingClient, toolSearchCfg agenttools.ToolSearchConfig, promptCfg agent.PromptConfig, budgetCfg *core.ContextBudgetConfig, cacheCfg *core.CacheConfig, useDigest bool) *agent.ContextBuilder {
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

	// Runtime compaction digest provider (enabled by Compaction.UseDigest): supply the
	// proof-backed per-session digest so BuildRequest reduces older history with the
	// fact-preservation guarantee instead of the lossy SmartCompress fallback.
	if useDigest && store != nil {
		digestStore := store
		ctxBuilder.SetDigestProvider(func(sid string) ([]llm.Message, int, string, bool) {
			rec, err := db.NewSessionDigestRepository(digestStore).LoadLatest(context.Background(), sid)
			if err != nil || rec == nil || !rec.AllPreserved || rec.SourceMessages <= 0 || strings.TrimSpace(rec.DigestMessagesJSON) == "" {
				return nil, 0, "", false
			}
			var msgs []llm.Message
			if err := json.Unmarshal([]byte(rec.DigestMessagesJSON), &msgs); err != nil || len(msgs) == 0 {
				return nil, 0, "", false
			}
			return msgs, rec.SourceMessages, rec.BoundaryFingerprint, true
		})
	}

	selectedDefs, searchStats, searchSource, selectedSet := selectContextTools(ctx, sess, tools, embedClient, toolSearchCfg, ctxBuilder)
	if selectedSet {
		selectedDefs = scopeToolSurfaceForSubagent(ctx, store, sess, ctxBuilder, selectedDefs)
	}

	// The boot-stable registry roster: the only valid source for capability facts in the
	// byte-stable prompt prefix. The selected/catalog bands both vary with the turn's query,
	// and keying the shell-access phrase on them flipped ## Tool Use mid-session in prod
	// (recorded 2026-07-17), busting the KV prefix. Same value every turn => byte-stable.
	if tools != nil {
		promptCfg.RegisteredToolNames = tools.Names()
	}
	cfg, promptProfile, systemPrompt, dynamicTail := buildContextSystemPrompt(ctx, store, sess, promptCfg, selectedDefs, selectedSet)
	ctxBuilder.SetSystemPrompt(systemPrompt)
	ctxBuilder.SetDynamicGroundingTail(dynamicTail)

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
		Strs("tool_names", cfg.ToolNames). // the actual selected surface, so a tool-selection failure is diagnosable from the log (not only the buried turn diagnostic)
		Int("tool_catalog_size", len(sess.ToolCatalog())).
		Bool("memory_ctx_present", sess.MemoryContext() != "").
		Bool("memory_idx_present", sess.MemoryIndex() != "").
		Msg("context built for inference")

	injectSessionMemory(ctxBuilder, sess)
	appendCheckpointRestoreNote(ctx, ctxBuilder, store, sess)

	return ctxBuilder
}

// selectContextTools resolves the bounded tool surface for the turn and wires
// it onto ctxBuilder. Primary owner is the pipeline's stageToolPruning
// (internal/pipeline/pipeline_run_stages.go). When the pipeline ran,
// `sess.SelectedToolDefs()` is non-nil and carries exactly the set the pipeline
// chose, annotated on the trace under `tool_search.*`.
//
// When a caller bypasses the pipeline (tests that drive the executor adapter
// directly, or ad-hoc tooling), the session will not have a pruned set. In that
// case this runs the same ranker inline as a defensive fallback so the tool
// surface is still bounded — the only thing lost is the pipeline-trace
// annotation, which is fine for non-pipeline callers.
//
// See internal/agent/tools/tool_search.go for the algorithm and config defaults
// (TopK=15, TokenBudget=4000, MCPPenalty=0.05). Pre-v1.0.6 this path did
// `tools.ToolDefs()` — bulk injection of all 46 tools (~5886 tokens). Every
// production turn carried ~47% more context overhead than Rust's pipeline.
// Closing that regression here; the ownership move to the pipeline stage is
// tracked in docs/parity-forensics/systems/02-tool-exposure-pruning-and-execution-loop.md.
func selectContextTools(ctx context.Context, sess *session.Session, tools *agent.ToolRegistry, embedClient *llm.EmbeddingClient, toolSearchCfg agenttools.ToolSearchConfig, ctxBuilder *agent.ContextBuilder) (selectedDefs []llm.ToolDef, searchStats agenttools.ToolSearchStats, searchSource string, selectedSet bool) {
	if sess != nil && sess.SecurityClaim != nil && sess.Authority <= core.AuthorityExternal {
		ctxBuilder.SetTools(nil)
		ctxBuilder.SetToolCatalog("")
		return nil, searchStats, "external_omitted", true
	}
	if pruned := sess.SelectedToolDefs(); pruned != nil {
		selectedDefs = filterUnauthorizedToolDefs(sess, pruned)
		searchSource = "pipeline"
		selectedSet = true
		ctxBuilder.SetTools(selectedDefs)
		ctxBuilder.SetToolCatalog(sess.ToolCatalog())
		// Carry the FROZEN persona surface (KOP-419) so the builder's budget evictor
		// cannot cut one of those schemas and clear the KV prefix the freeze protects.
		// The signal must travel on the Session: searchStats stays zero-valued on this
		// branch, so the pipeline's EmbeddingStatus == "persona_frozen" marker is not
		// readable here. Empty on a ranked turn, which leaves the evictor unchanged.
		ctxBuilder.SetFrozenToolNames(sess.FrozenToolNames())
	} else if tools != nil {
		query := toolPruningQuery(sess)
		cfg := toolSearchCfg
		if len(sess.SourceArtifacts()) > 0 {
			cfg.AlwaysInclude = appendAlwaysInclude(cfg.AlwaysInclude, "read_file")
		}
		var catalog []agenttools.ToolCatalogEntry
		selectedDefs, catalog, searchStats = agenttools.SelectToolDefsWithCatalog(ctx, tools, embedClient, query, cfg)
		selectedDefs = filterUnauthorizedToolDefs(sess, selectedDefs)
		if sess != nil && sess.ReadOnlyToolSurface() {
			catalog = filterReadOnlyCatalog(catalog)
		}
		searchSource = "fallback"
		selectedSet = true
		ctxBuilder.SetTools(selectedDefs)
		ctxBuilder.SetToolCatalog(renderToolCatalogWithMaxRunes(catalog, toolSearchCfg.CatalogDescMaxRunes))
	}
	return selectedDefs, searchStats, searchSource, selectedSet
}

// filterUnauthorizedToolDefs drops tools from the advertised surface that are
// guaranteed to fail policy authority checks on this turn. Specifically,
// channel_send requires AuthoritySelfGenerated or higher; advertising it on
// lower-authority turns causes models to attempt outbound sends that the policy
// engine unconditionally denies.
func filterUnauthorizedToolDefs(sess *session.Session, defs []llm.ToolDef) []llm.ToolDef {
	if sess == nil || sess.SecurityClaim == nil {
		return defs
	}
	// On external/ambient turns (for example an ambient microphone turn with
	// listen.authority="external"), the policy engine blocks tool execution;
	// omitting tools avoids futile tool calls and policy-refusal loops.
	if sess.Authority <= core.AuthorityExternal {
		return nil
	}
	if sess.Authority >= core.AuthoritySelfGenerated {
		return defs
	}
	out := make([]llm.ToolDef, 0, len(defs))
	for _, d := range defs {
		if d.Function.Name == agenttools.ToolChannelSend {
			continue
		}
		out = append(out, d)
	}
	return out
}

// buildContextSystemPrompt resolves the prompt profile for the session, aligns
// the prompt-layer tool roster with the structured surface, injects
// pipeline-owned grounding facts, and assembles the HMAC-boundary-tagged system
// prompt. Returns the resolved config, the profile name, the STABLE (HMAC-wrapped) system
// prompt, and the SEPARATE (HMAC-wrapped) per-turn dynamic grounding tail — the caller injects
// the tail as its own post-catalog message so msg[0] stays byte-stable for prefix caching.
func buildContextSystemPrompt(ctx context.Context, store *db.Store, sess *session.Session, promptCfg agent.PromptConfig, selectedDefs []llm.ToolDef, selectedSet bool) (cfgOut agent.PromptConfig, promptProfileOut, systemPromptOut, dynamicTailOut string) {
	cfg, promptProfile := applyPromptProfileForSession(ctx, store, sess, promptCfg)
	// The model is told the workspace its tools act in. A turn may narrow it
	// (pipeline.Input.Workspace), so the session, not the boot config, is the authority.
	if ws := strings.TrimSpace(sess.Workspace); ws != "" {
		cfg.Workspace = ws
	}
	// Keep the prompt-layer roster aligned with the structured tool surface
	// sent in llm.Request.Tools. Pre-v1.0.6 this block kept the daemon boot's
	// full registry roster in PromptConfig while the request carried a pruned
	// set, which told the model about tools it could not actually call.
	if selectedSet {
		cfg.ToolNames, cfg.ToolDescs = promptToolSurface(selectedDefs)
	}
	// The full hydratable catalog band, so the STABLE prompt prefix can key capability wording
	// ("real shell access") on what the agent CAN use, not this turn's pruned selection.
	//
	// This is session-stable BECAUSE tools.StableToolCatalog emits the whole registry in
	// (Source, Name) order. It was NOT before: the band used to be the complement of the
	// per-turn ranked selection, so its membership moved inversely with that selection and the comment here
	// asserted a stability the code did not provide (measured on loyd 2026-11-21: two
	// consecutive turns differed by five tools).
	cfg.CatalogToolNames = sess.CatalogToolNames()
	// A frozen surface without request_tools cannot widen, so ## Tool Use drops its discovery
	// orders. The frozen surface is constant for the session (KOP-419), so the prefix stays stable.
	cfg.ToolSurfaceCannotWiden = !agent.SurfaceWidenAllowed(sess)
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
	// The documentation passage granted to this turn (pipeline groundProductKnowledge).
	cfg.ProductKnowledgeGrounding = sess.ProductKnowledgeGrounding()
	// Matched instruction-skill body is pipeline-owned (stageSkillFirst) and
	// carried on the session; the prompt injects it as model-facing steering so
	// the model produces the answer informed by the skill. Never the user answer.
	cfg.SkillGuidance = sess.SkillGuidance()
	// One-time onboarding nudge (operator-facing turns only): if the agent is still
	// on the floor bootstrap local model and the hardware can run a better one, steer
	// it to offer the upgrade once. Subagents never onboard.
	if !cfg.IsSubagent {
		cfg.OnboardingGuidance = localModelOnboardingGuidance(ctx, store)
	}
	cfg.InspectionTarget = sess.InspectionTargetSummary()
	cfg.FailedSources = sess.PriorFailedSourcesSummary()
	cfg.PriorToolWork = sess.PriorToolWorkSummary()
	cfg.DestinationTarget = sess.DestinationTargetSummary()
	if !cfg.IsSubagent && store != nil && sess != nil && cfg.SiblingAwarenessWindowMin > 0 {
		cfg.SiblingSessionActivity = formatSiblingSessionActivity(ctx, store, sess.AgentID, sess.ID, cfg.SiblingAwarenessWindowMin)
	}
	cfg.ToolProfile = sess.TurnToolProfile()
	cfg.ProofObligations = buildTurnProofObligations(sess, selectedDefs)
	// Split the prompt so the STABLE prefix is HMAC-wrapped INDEPENDENTLY and stays
	// byte-identical within a session (llama.cpp KV-cache reuse), while the volatile
	// DYNAMIC tail is wrapped separately and appended AFTER the cacheable prefix.
	// Wrapping the whole prompt as one blob made the byte-0 <<<TRUST_BOUNDARY:HMAC>>>
	// vary EVERY turn (it signed the volatile Local-time / proof-obligation tail), so the
	// prefix cache died at ~token 9 and every turn re-prefilled the entire prompt (the
	// dominant responsiveness defect). Security is unchanged: BOTH parts stay HMAC-signed
	// with the same per-session key, and the load-bearing authoritative content
	// (firmware/directives) remains inside the signed stable prefix. The marker's security
	// is the SECRET KEY being unknown to an injector, never its byte-0 placement or
	// per-turn rotation.
	stablePrompt, dynamicPrompt := agent.BuildSystemPromptParts(cfg)
	systemPrompt := stablePrompt
	tail := dynamicPrompt
	if len(cfg.BoundaryKey) > 0 {
		systemPrompt = agent.TagContent(stablePrompt, cfg.BoundaryKey)
		// Sanity check: verify immediately after injection (matches Rust).
		if _, ok := agent.VerifyHMACBoundary(systemPrompt, cfg.BoundaryKey); !ok {
			log.Error().Msg("HMAC boundary verification failed immediately after injection")
		}
		if strings.TrimSpace(tail) != "" {
			tail = agent.TagContent(tail, cfg.BoundaryKey)
		}
	}
	// Return the dynamic tail SEPARATELY (not concatenated into systemPrompt). The caller
	// injects it as its own system message after the tool catalog so msg[0] stays byte-stable
	// cross-turn and the whole static prefix caches (Duncan+Neufreund RCA: concatenating it
	// here diverged msg[0] on every Local-time tick and capped the prefix cache mid-message).
	return cfg, promptProfile, systemPrompt, tail
}

// injectSessionMemory serves the pipeline-prepared memory context, memory
// index, and hippocampus summary onto ctxBuilder.
//
// Memory injection is pipeline-owned. The pipeline's Stage 8.5
// (internal/pipeline/pipeline_run_stages.go, stageMemoryRetrieval) is the
// single authority for preparing memory context + memory index on the session.
// By the time this runs (inside the pipeline's inference stage), Stage 8.5 has
// already:
//
//   - populated MemoryIndex unconditionally (the recall handle that the
//     model uses for on-demand lookups; always present, even when no
//     retrieval was run, so the model can call recall_memory(id))
//   - populated MemoryContext IFF retrieval strategy != "none" (working
//     memory + ambient + filtered tiered evidence); empty means the
//     strategy decided no retrieval was useful for this turn
//
// Pre-v1.0.6 this had a FALLBACK path that reconstructed both if the session
// fields were empty (RetrieveDirectOnly + BuildMemoryIndex inline). The v1.0.6
// architecture audit flagged that fallback as a "pipeline is single behavioral
// authority" violation — when Stage 8.5 decided "no retrieval needed" for an
// early-turn simple request, the fallback ignored that decision and retrieved
// anyway. That's split-brain: two code paths producing memory, one outside the
// pipeline. The fix is to trust the pipeline's output verbatim and serve
// whatever it prepared (including empty).
//
// Rust architecture (the Rust implementation lines 235-258):
//
//	"Memory = index, not storage. Only working memory and recent activity
//	are injected directly (cheap, session-scoped, always relevant).
//	All other tiers are index-only — the model calls recall_memory(id)
//	to fetch full content on demand."
//
// CRITICAL: Do NOT inject full episodic/semantic/procedural/relationship
// content. If the model sees a blob of "memories" it assumes that's everything
// and never calls recall_memory — leading to confabulation when the topic isn't
// in the injected block.
//
// Hippocampus summary: pipeline-owned (stageHippocampusSummary). When present,
// it joins the assembled system-prompt stream as an additional ambient note so
// the model knows which agent-owned tables, knowledge sources, and system
// tables are available without having to call get_memory_stats or a registry
// tool every turn. Matches Consumers
// that bypass the pipeline (non-pipeline test paths) will see an empty summary
// here; injection is gated on non-empty so there's no risk of an empty system
// message reaching the model.
func injectSessionMemory(ctxBuilder *agent.ContextBuilder, sess *session.Session) {
	if memCtx := sess.MemoryContext(); memCtx != "" {
		ctxBuilder.SetMemory(memCtx)
	}
	if memIdx := sess.MemoryIndex(); memIdx != "" {
		ctxBuilder.SetMemoryIndex(memIdx)
	}
	if lessons := sess.Lessons(); lessons != "" {
		ctxBuilder.SetLessons(lessons)
	}
	if hippo := sess.HippocampusSummary(); hippo != "" {
		ctxBuilder.AppendSystemNote(hippo)
	}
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

func truncateForNote(s string, maxLen int) string {
	s = strings.Join(strings.Fields(strings.TrimSpace(s)), " ")
	if maxLen <= 0 || len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return textutil.TruncateBytes(s, maxLen)
	}
	return textutil.TruncateBytesWithSuffix(s, maxLen, "...")
}

func formatSiblingSessionActivity(ctx context.Context, store *db.Store, agentID, sessionID string, windowMin int) string {
	items, err := store.RecentSiblingActivity(ctx, agentID, sessionID, windowMin, 3)
	if err != nil || len(items) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("Another session for this operator is active or just completed (memory ingestion may still be settling; check recall_memory if relevant):\n")
	for _, item := range items {
		shortID := textutil.TruncateBytes(item.SessionID, 8)
		fmt.Fprintf(&sb, "- [%s] session=%s channel=%s: %s\n", item.Status, shortID, item.Channel, item.TopicPreview)
	}
	return strings.TrimSpace(sb.String())
}
