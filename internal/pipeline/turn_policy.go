package pipeline

import (
	"context"
	"sort"
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

type TurnWeight string

const (
	TurnWeightLight    TurnWeight = "light"
	TurnWeightStandard TurnWeight = "standard"
	TurnWeightHeavy    TurnWeight = "heavy"
)

type ToolProfile string

const (
	ToolProfileDefault                  ToolProfile = "default"
	ToolProfileFocusedAuthoring         ToolProfile = "focused_authoring"
	ToolProfileFocusedAnalysisAuthoring ToolProfile = "focused_analysis_authoring"
	ToolProfileFocusedSourceCode        ToolProfile = "focused_source_code"
	ToolProfileFocusedInspection        ToolProfile = "focused_inspection"
	ToolProfileFocusedScheduling        ToolProfile = "focused_scheduling"
	ToolProfileFocusedWebRead           ToolProfile = "focused_web_read"
	ToolProfileFocusedMemoryAction      ToolProfile = "focused_memory_action"
	ToolProfileFocusedToolDemonstration ToolProfile = "focused_tool_demonstration"
	ToolProfileFocusedDelegation        ToolProfile = "focused_delegation"
)

type TurnEnvelopePolicy struct {
	Weight                 TurnWeight
	ContextBudget          int
	AllowRetrieval         bool
	LightweightToolSurface bool
	MaxTools               int
	AllowRetryExpansion    bool
	RequireArtifactWrite   bool
	AllowAuthorityMutation bool
	ToolProfile            ToolProfile
	Reason                 string
}

func DeriveTurnEnvelopePolicy(content string, synthesis TaskSynthesis, sessionTurns int) TurnEnvelopePolicy {
	return DeriveTurnEnvelopePolicyWithPerception(content, synthesis, BuildPerception(content, synthesis), sessionTurns)
}

func DeriveTurnEnvelopePolicyWithPerception(content string, synthesis TaskSynthesis, perception PerceptionArtifact, sessionTurns int) TurnEnvelopePolicy {
	return DeriveTurnEnvelopePolicyClassified(content, synthesis, perception, sessionTurns, TurnClassification{})
}

// DeriveTurnEnvelopePolicyClassified is DeriveTurnEnvelopePolicyWithPerception
// with the turn's embedding classification. A decisive scheduling-vs-web margin
// (a) counts marker-less scheduler turns as scheduling and (b) wins the
// scheduling-vs-web tie that the web-read case otherwise takes by case order —
// unless the turn carries an explicit URL, which is unambiguously web. A zero
// classification degrades to the lexical-only behavior.
func DeriveTurnEnvelopePolicyClassified(content string, synthesis TaskSynthesis, perception PerceptionArtifact, sessionTurns int, cl TurnClassification) TurnEnvelopePolicy {
	words := len(strings.Fields(strings.TrimSpace(content)))
	lower := strings.ToLower(content)
	requiresArtifactWrite := len(ParseExpectedArtifactSpecs(content)) > 0 ||
		looksLikeArtifactWriteRetryTurn(content) ||
		looksLikeBoundedAuthoringTask(lower) ||
		looksLikeFilesystemAuthoringTurn(lower)
	allowAuthorityMutation := requiresExplicitAuthorityMutation(content)
	requiresInspection := looksLikeFocusedInspectionTurn(content)
	requiresAnalysisAuthoring := looksLikeInspectionBackedArtifactAuthoring(content)
	// The FUZZY embedding scheduling-lean must not steal a turn that carries an
	// explicit filesystem obligation (artifact-write, inspection, or
	// inspection-backed authoring). Live freeze-break soak exposed two misroutes
	// the lean caused: "Create a Markdown note at tmp/x.md ... write the file" and
	// the inspection continuation "section, not session ... name one docs/testing
	// file you observed" both scored as scheduling-leaning, so the scheduling case
	// preempted the correct case — RequireArtifactWrite / the inspection profile
	// were never set, and write_file / list_directory were pruned off the surface
	// and rejected. An EXPLICIT scheduling keyword (looksLikeSchedulingTask) still
	// wins (a genuine "set up a cron that writes report.md" is unaffected); only the
	// margin-only lean yields to a stronger explicit filesystem obligation.
	// The margin-only lean also yields to return-to-prior-topic and
	// recall-of-prior-observation continuations: those resume existing
	// conversation rather than initiate a scheduling task. Live run-6 fact: the
	// lean routed "Return to the original topic..." onto the scheduling envelope
	// (looksLikeSchedulingTask=false), arming task_deferral with
	// scheduling-evidence obligations a discussion answer cannot satisfy.
	requiresScheduling := looksLikeSchedulingTask(lower) ||
		(cl.LeansScheduling() && !isContextSettingOnlyTurn(lower) &&
			!requiresArtifactWrite && !requiresInspection && !requiresAnalysisAuthoring &&
			!returnToPriorTopicPrompt(lower) && !recallsPriorObservationTurn(lower))
	requiresWebRead := perception.SourceOfTruth == SourceExternal && IsFreshExternalInfoRequest(content)
	// Scheduling-vs-web tie-break: web-read wins by case order below, which was
	// the live-verified misroute for scheduler questions that also smell like
	// live info. A decisive scheduling margin flips the tie — except for turns
	// with an explicit URL, where web intent is not in question.
	if requiresWebRead && requiresScheduling && cl.LeansScheduling() && !containsExplicitURL(lower) {
		requiresWebRead = false
	}
	requiresWebSourceAuthoring := requiresArtifactWrite && requiresWebRead
	requiresToolDemonstration := looksLikeToolDemonstrationTurn(lower)
	requiresMemoryBackedAction := looksLikeMemoryBackedActionTask(lower)
	requiresSubagentDelegation := looksLikeSubagentDelegationTask(lower)

	switch {
	case isContextSettingOnlyTurn(lower):
		return TurnEnvelopePolicy{
			Weight:                 TurnWeightLight,
			ContextBudget:          1536,
			AllowRetrieval:         false,
			LightweightToolSurface: true,
			MaxTools:               0,
			AllowRetryExpansion:    true,
			Reason:                 "context-setting alias definition should not expose mutating action tools",
		}
	case requiresSubagentDelegation:
		// Must precede the web-read/authoring branches: a delegation request that
		// merely mentions a "research report" would otherwise route to a web-read
		// envelope whose per-turn filter strips every orchestration tool, leaving
		// the model unable to delegate and thrashing to reload dropped tools.
		return TurnEnvelopePolicy{
			Weight:              TurnWeightStandard,
			ContextBudget:       2048,
			AllowRetrieval:      synthesis.RetrievalNeeded,
			MaxTools:            8,
			AllowRetryExpansion: true,
			ToolProfile:         ToolProfileFocusedDelegation,
			Reason:              "explicit sub-agent delegation should retain orchestration tools",
		}
	case requiresWebSourceAuthoring:
		return TurnEnvelopePolicy{
			Weight:                 TurnWeightStandard,
			ContextBudget:          2048,
			AllowRetrieval:         synthesis.RetrievalNeeded,
			MaxTools:               8,
			AllowRetryExpansion:    true,
			RequireArtifactWrite:   true,
			AllowAuthorityMutation: allowAuthorityMutation,
			ToolProfile:            ToolProfileFocusedAnalysisAuthoring,
			Reason:                 "web-sourced artifact authoring should retain both source-read and artifact-write tools",
		}
	case requiresWebRead:
		return TurnEnvelopePolicy{
			Weight:              TurnWeightStandard,
			ContextBudget:       2048,
			AllowRetrieval:      false,
			MaxTools:            6,
			AllowRetryExpansion: true,
			ToolProfile:         ToolProfileFocusedWebRead,
			Reason:              "public web/browser request should use a focused web-read tool envelope",
		}
	case requiresToolDemonstration:
		return TurnEnvelopePolicy{
			Weight:              TurnWeightStandard,
			ContextBudget:       2048,
			AllowRetrieval:      false,
			MaxTools:            8,
			AllowRetryExpansion: true,
			ToolProfile:         ToolProfileFocusedToolDemonstration,
			Reason:              "generic tool demonstration should use a bounded non-inventory tool surface",
		}
	case requiresMemoryBackedAction:
		return TurnEnvelopePolicy{
			Weight:              TurnWeightStandard,
			ContextBudget:       2048,
			AllowRetrieval:      true,
			MaxTools:            8,
			AllowRetryExpansion: true,
			ToolProfile:         ToolProfileFocusedMemoryAction,
			Reason:              "memory-backed proactive action should use focused memory and runtime evidence",
		}
	case synthesis.Intent == "code" &&
		synthesis.PlannedAction == "execute_directly" &&
		looksLikeSourceBackedCodeTask(content):
		return TurnEnvelopePolicy{
			Weight:              TurnWeightStandard,
			ContextBudget:       3072,
			AllowRetrieval:      synthesis.RetrievalNeeded,
			MaxTools:            8,
			AllowRetryExpansion: true,
			ToolProfile:         ToolProfileFocusedSourceCode,
			Reason:              "source-backed code surgery should stay on a repo-grounded focused execution envelope",
		}
	case synthesis.PlannedAction == "execute_directly" && requiresScheduling:
		return TurnEnvelopePolicy{
			Weight:                 TurnWeightStandard,
			ContextBudget:          2048,
			AllowRetrieval:         false,
			MaxTools:               4,
			AllowRetryExpansion:    true,
			AllowAuthorityMutation: false,
			ToolProfile:            ToolProfileFocusedScheduling,
			Reason:                 "direct scheduling should stay on a focused scheduling envelope",
		}
	case requiresAnalysisAuthoring:
		// Inspection-backed authoring (read sources, then write an artifact) must
		// retain BOTH read and write tools regardless of how synthesis labeled the
		// intent. Previously only the synthesis.Intent=="task" branch below set this;
		// a turn classified general/conversational lost the contract.
		return TurnEnvelopePolicy{
			Weight:                 TurnWeightStandard,
			ContextBudget:          2048,
			AllowRetrieval:         synthesis.RetrievalNeeded,
			MaxTools:               8,
			AllowRetryExpansion:    true,
			RequireArtifactWrite:   true,
			AllowAuthorityMutation: allowAuthorityMutation,
			ToolProfile:            ToolProfileFocusedAnalysisAuthoring,
			Reason:                 "inspection-backed artifact authoring retains source-read and artifact-write tools regardless of classified intent",
		}
	case requiresArtifactWrite:
		// A turn that names an artifact destination and asks to write it must carry
		// RequireArtifactWrite — which becomes RequiredActionEvidence and drives the
		// write-tool pin — EVEN when synthesis labels it general/conversational
		// rather than task. Live exposure (2026-06-10 freeze-break soak): "Create a
		// note at tmp/x.md ... write the file" classified as general, so
		// RequireArtifactWrite was never set, the write tool was pruned off the
		// selected surface, and the loop rejected the model's write_file call. The
		// earlier web-source/web-read/scheduling/demo/memory cases still take
		// precedence; this only rescues plain artifact-write turns the task branch
		// missed because of their classified intent.
		return TurnEnvelopePolicy{
			Weight:                 TurnWeightStandard,
			ContextBudget:          2048,
			AllowRetrieval:         synthesis.RetrievalNeeded,
			MaxTools:               6,
			AllowRetryExpansion:    true,
			RequireArtifactWrite:   true,
			AllowAuthorityMutation: allowAuthorityMutation,
			ToolProfile:            toolProfileForTurn(true, allowAuthorityMutation),
			Reason:                 "artifact-write turn retains its write tool even when classified as a non-task turn",
		}
	case synthesis.Intent == "task" &&
		synthesis.PlannedAction == "execute_directly" &&
		(synthesis.Complexity == "simple" || requiresArtifactWrite || requiresInspection || requiresAnalysisAuthoring):
		profile := toolProfileForTurn(requiresArtifactWrite, allowAuthorityMutation)
		maxTools := 6
		if requiresAnalysisAuthoring {
			profile = ToolProfileFocusedAnalysisAuthoring
			maxTools = 8
		} else if !requiresArtifactWrite && requiresInspection {
			profile = ToolProfileFocusedInspection
		}
		return TurnEnvelopePolicy{
			Weight:                 TurnWeightStandard,
			ContextBudget:          2048,
			AllowRetrieval:         synthesis.RetrievalNeeded,
			MaxTools:               maxTools,
			AllowRetryExpansion:    true,
			RequireArtifactWrite:   requiresArtifactWrite,
			AllowAuthorityMutation: allowAuthorityMutation,
			ToolProfile:            profile,
			Reason:                 directExecutionPolicyReason(requiresArtifactWrite, requiresInspection, requiresAnalysisAuthoring),
		}
	case synthesis.Complexity == "complex" || synthesis.Intent == "code":
		return TurnEnvelopePolicy{
			Weight:              TurnWeightHeavy,
			ContextBudget:       defaultTokenBudget,
			AllowRetrieval:      true,
			AllowRetryExpansion: false,
			Reason:              "complex or action-oriented turn requires the full adaptive envelope",
		}
	case synthesis.Intent == "task":
		return TurnEnvelopePolicy{
			Weight:              TurnWeightHeavy,
			ContextBudget:       defaultTokenBudget,
			AllowRetrieval:      true,
			AllowRetryExpansion: false,
			Reason:              "multi-step task requires the full adaptive envelope",
		}
	case requiresInspection:
		// A filesystem-inspection turn the synthesis classified as
		// conversational/question — e.g. a short correction that continues an
		// inspection task ("section, not session. Continue the same task ... name
		// one docs/testing file you observed") — must keep its inspection tools.
		// Without this case it falls through to the lightweight branch below, gets
		// an empty tool surface (MaxTools=0), and the loop then rejects the model's
		// read_file call as out-of-surface (2026-06-10 freeze-break soak:
		// correction_semantics, exposed after the canned continuity stage was
		// removed). Task/complex/web/scheduling/authoring turns are already handled
		// by the earlier cases, so this only rescues the otherwise-lightweight
		// inspection turns; focused_inspection pins read_file/list_directory/glob_files.
		return TurnEnvelopePolicy{
			Weight:              TurnWeightStandard,
			ContextBudget:       2048,
			AllowRetrieval:      synthesis.RetrievalNeeded,
			MaxTools:            6,
			AllowRetryExpansion: true,
			ToolProfile:         ToolProfileFocusedInspection,
			Reason:              "filesystem-inspection turn retains inspection tools even when phrased as a short conversational continuation",
		}
	case synthesis.Intent == "question" &&
		looksLikeDerivableDirectFactQuestion(content):
		return TurnEnvelopePolicy{
			Weight:                 TurnWeightLight,
			ContextBudget:          1536,
			AllowRetrieval:         false,
			LightweightToolSurface: true,
			AllowRetryExpansion:    true,
			Reason:                 "derivable direct-fact questions should stay on a minimal no-retrieval envelope",
		}
	case synthesis.Complexity == "simple" &&
		(synthesis.Intent == "conversational" || synthesis.Intent == "general") &&
		words <= 24:
		return TurnEnvelopePolicy{
			Weight:                 TurnWeightLight,
			ContextBudget:          1536,
			AllowRetrieval:         false,
			LightweightToolSurface: true,
			AllowRetryExpansion:    true,
			Reason:                 "simple conversational turn should start with a minimal envelope",
		}
	default:
		budget := defaultTokenBudget
		if sessionTurns <= 3 {
			budget = 4096
		}
		return TurnEnvelopePolicy{
			Weight:              TurnWeightStandard,
			ContextBudget:       budget,
			AllowRetrieval:      synthesis.RetrievalNeeded,
			AllowRetryExpansion: true,
			Reason:              "default adaptive envelope for normal turns",
		}
	}
}

func (p TurnEnvelopePolicy) Expanded() TurnEnvelopePolicy {
	if p.Weight != TurnWeightLight {
		return p
	}
	return TurnEnvelopePolicy{
		Weight:              TurnWeightStandard,
		ContextBudget:       4096,
		AllowRetrieval:      true,
		AllowRetryExpansion: false,
		Reason:              "light envelope widened after the first pass proved insufficient",
	}
}

func shouldKeepSocialTurnAmbientContextMinimal(policy TurnEnvelopePolicy, synthesis TaskSynthesis) bool {
	return policy.Weight == TurnWeightLight && synthesis.Intent == "conversational"
}

// AlwaysIncluder is the optional interface a ToolPruner may implement to
// declare which tool names are operator-pinned for a given session. The
// pin set survives both `filterToolDefsForPolicy` (operation-class admit
// list) and `MaxTools` truncation: a pinned name that the upstream pruner
// returned must always reach the turn surface, regardless of policy
// admission or truncation order.
//
// Authority-mutation pins are still subject to `policy.AllowAuthorityMutation`
// — pinning a name that mutates the authority layer when the turn does not
// allow it is treated as an operator misconfiguration and the pin is
// honored in the loop's `OperationAuthorityWrite` filter rather than at
// admission time.
type AlwaysIncluder interface {
	AlwaysIncluded(session *Session) []string
}

func (p TurnEnvelopePolicy) applyToolPolicy(ctx context.Context, session *Session, pruner ToolPruner) (agenttools.ToolSearchStats, error) {
	if session == nil {
		return agenttools.ToolSearchStats{}, nil
	}
	if p.LightweightToolSurface && p.MaxTools == 0 {
		session.SetSelectedToolDefs([]llm.ToolDef{})
		return agenttools.ToolSearchStats{
			CandidatesSelected: 0,
			EmbeddingStatus:    "policy_lightweight",
		}, nil
	}
	pinSet := pinSetFromPruner(pruner, session)
	if p.LightweightToolSurface && len(pinSet) == 0 {
		session.SetSelectedToolDefs([]llm.ToolDef{})
		return agenttools.ToolSearchStats{
			CandidatesSelected: 0,
			EmbeddingStatus:    "policy_lightweight",
		}, nil
	}
	if pruner == nil {
		return agenttools.ToolSearchStats{}, nil
	}
	defs, stats, err := pruner.PruneTools(ctx, session)
	if err != nil {
		return stats, err
	}

	var filtered int
	if p.ToolProfile == ToolProfileFocusedWebRead {
		defs, filtered = filterToolDefsForFocusedWebRead(defs)
	} else {
		defs, filtered = filterToolDefsForPolicy(defs, p, pinSet)
	}
	if filtered > 0 {
		stats.CandidatesPruned += filtered
	}
	stats.CandidatesSelected = len(defs)
	if p.MaxTools > 0 && len(defs) > p.MaxTools {
		defs = truncateRespectingPins(defs, p.MaxTools, pinSet)
		if dropped := stats.CandidatesSelected - len(defs); dropped > 0 {
			stats.CandidatesPruned += dropped
		}
		stats.CandidatesSelected = len(defs)
	}
	if session.ReadOnlyToolSurface() {
		var dropped int
		if defs, dropped = filterReadOnlyToolDefs(defs); dropped > 0 {
			stats.CandidatesPruned += dropped
			stats.CandidatesSelected = len(defs)
		}
	}
	session.SetSelectedToolDefs(defs)
	return stats, nil
}

func filterToolDefsForFocusedWebRead(defs []llm.ToolDef) ([]llm.ToolDef, int) {
	if len(defs) == 0 {
		return defs, 0
	}
	filtered := make([]llm.ToolDef, 0, len(defs))
	removed := 0
	for _, def := range defs {
		// Keep web-read tools plus the request_tools hydration bootstrap. The
		// focused profile deliberately drops memory/runtime-context, but
		// request_tools must survive (the always-native floor invariant): without
		// it the model can navigate (browser_navigate is web-read) yet can never
		// load the execution tools an interactive web task needs (browser_click is
		// not web-read), since request_tools is the only path to them.
		name := strings.ToLower(strings.TrimSpace(def.Function.Name))
		if name == "request_tools" || agenttools.OperationClassForName(def.Function.Name) == agenttools.OperationWebRead {
			filtered = append(filtered, def)
			continue
		}
		removed++
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		return toolPriorityForPolicy(filtered[i].Function.Name, TurnEnvelopePolicy{ToolProfile: ToolProfileFocusedWebRead}) <
			toolPriorityForPolicy(filtered[j].Function.Name, TurnEnvelopePolicy{ToolProfile: ToolProfileFocusedWebRead})
	})
	return filtered, removed
}

func pinSetFromPruner(pruner ToolPruner, session *Session) map[string]struct{} {
	pinned := make(map[string]struct{})
	if includer, ok := pruner.(AlwaysIncluder); ok {
		for _, raw := range includer.AlwaysIncluded(session) {
			name := strings.ToLower(strings.TrimSpace(raw))
			if name != "" {
				pinned[name] = struct{}{}
			}
		}
	}
	return pinned
}

// truncateRespectingPins keeps the first MaxTools entries while ensuring
// every pinned name that survived policy filtering remains in the result.
// The pruner already ordered pins ahead of unpinned tools, but a downstream
// re-sort (toolPriorityForPolicy) can interleave them. Pinned names that
// fall outside the head of the slice replace the lowest-priority unpinned
// tail entries.
func truncateRespectingPins(defs []llm.ToolDef, maxTools int, pinSet map[string]struct{}) []llm.ToolDef {
	if maxTools <= 0 || len(defs) <= maxTools {
		return defs
	}
	if len(pinSet) == 0 {
		return defs[:maxTools]
	}

	head := append([]llm.ToolDef(nil), defs[:maxTools]...)
	headHasPin := func(name string) bool {
		for _, def := range head {
			if strings.EqualFold(strings.TrimSpace(def.Function.Name), name) {
				return true
			}
		}
		return false
	}

	for _, def := range defs[maxTools:] {
		name := strings.ToLower(strings.TrimSpace(def.Function.Name))
		if name == "" {
			continue
		}
		if _, pinned := pinSet[name]; !pinned {
			continue
		}
		if headHasPin(name) {
			continue
		}
		// Replace the last non-pinned slot in the head with the pinned tool.
		replaced := false
		for i := len(head) - 1; i >= 0; i-- {
			candidate := strings.ToLower(strings.TrimSpace(head[i].Function.Name))
			if _, isPin := pinSet[candidate]; isPin {
				continue
			}
			head[i] = def
			replaced = true
			break
		}
		if !replaced {
			// All head slots are already pinned; widen the surface so the
			// pin is preserved rather than silently dropped. This is
			// preferable to violating pin semantics.
			head = append(head, def)
		}
	}
	return head
}

func filterToolDefsForPolicy(defs []llm.ToolDef, policy TurnEnvelopePolicy, pinSet map[string]struct{}) ([]llm.ToolDef, int) {
	if len(defs) == 0 {
		return defs, 0
	}

	filtered := make([]llm.ToolDef, 0, len(defs))
	removed := 0
	for _, def := range defs {
		name := strings.TrimSpace(def.Function.Name)
		lower := strings.ToLower(name)
		_, pinned := pinSet[lower]
		if name == "" {
			filtered = append(filtered, def)
			continue
		}
		// request_tools is the universal catalog-hydration bootstrap: every
		// focused profile exposes a tool catalog, so request_tools must always
		// survive (mirrors the focused-web-read invariant). Without it the model
		// can see catalog tools but can never load them.
		if lower == "request_tools" {
			filtered = append(filtered, def)
			continue
		}
		// Authority-layer mutation is the one admission rule that overrides
		// pinning: if the operator pinned an authority-mutating tool on a
		// turn that explicitly does not allow it, the pin loses. Everything
		// else respects the pin.
		if policy.RequireArtifactWrite && !policy.AllowAuthorityMutation && agenttools.MutatesAuthorityLayer(name) {
			removed++
			continue
		}
		if policy.RequireArtifactWrite && policy.ToolProfile == ToolProfileFocusedAnalysisAuthoring &&
			agenttools.OperationClassForName(name) == agenttools.OperationExecution {
			removed++
			continue
		}
		if policy.ToolProfile != ToolProfileDefault &&
			!policy.AllowRetrieval &&
			agenttools.OperationClassForName(name) == agenttools.OperationMemoryRead {
			removed++
			continue
		}
		if policy.ToolProfile == ToolProfileFocusedToolDemonstration && !toolAllowedForPolicy(name, policy) {
			removed++
			continue
		}
		if !toolAllowedForPolicy(name, policy) && !pinned {
			removed++
			continue
		}
		filtered = append(filtered, def)
	}

	if !policy.RequireArtifactWrite && policy.ToolProfile == ToolProfileDefault {
		return filtered, removed
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		return toolPriorityForPolicy(filtered[i].Function.Name, policy) < toolPriorityForPolicy(filtered[j].Function.Name, policy)
	})
	return filtered, removed
}

func toolPriorityForPolicy(name string, policy TurnEnvelopePolicy) int {
	if policy.ToolProfile == ToolProfileFocusedDelegation {
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationDelegation:
			return 0
		case agenttools.OperationTaskInspection:
			return 1
		case agenttools.OperationCapabilityInventory:
			return 2
		case agenttools.OperationRuntimeContextRead:
			return 3
		case agenttools.OperationMemoryRead:
			return 4
		default:
			return 5
		}
	}
	if policy.ToolProfile == ToolProfileFocusedAuthoring {
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationArtifactWrite:
			return 0
		case agenttools.OperationArtifactRead:
			return 1
		case agenttools.OperationRuntimeContextRead:
			return 2
		case agenttools.OperationMemoryRead:
			return 3
		case agenttools.OperationWorkspaceInspect:
			return 4
		case agenttools.OperationExecution:
			return 5
		case agenttools.OperationTaskInspection:
			return 6
		case agenttools.OperationCapabilityInventory:
			return 7
		case agenttools.OperationDelegation:
			return 8
		case agenttools.OperationAuthorityWrite:
			return 9
		default:
			return 10
		}
	}
	if policy.ToolProfile == ToolProfileFocusedAnalysisAuthoring {
		switch strings.TrimSpace(strings.ToLower(name)) {
		case "inventory_projects":
			return 0
		case "list_directory":
			return 1
		case "bash":
			if !policy.RequireArtifactWrite {
				return 2
			}
		case "search_files", "glob_files":
			if !policy.RequireArtifactWrite {
				return 3
			}
			return 2
		}
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationWebRead:
			return 3
		case agenttools.OperationArtifactWrite:
			if !policy.RequireArtifactWrite {
				return 5
			}
			return 4
		case agenttools.OperationArtifactRead:
			if !policy.RequireArtifactWrite {
				return 4
			}
			return 5
		case agenttools.OperationRuntimeContextRead:
			return 6
		case agenttools.OperationMemoryRead:
			return 7
		default:
			return 8
		}
	}
	if policy.ToolProfile == ToolProfileFocusedSourceCode {
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationArtifactRead:
			return 0
		case agenttools.OperationWorkspaceInspect:
			return 1
		case agenttools.OperationArtifactWrite:
			return 2
		case agenttools.OperationRuntimeContextRead:
			return 3
		case agenttools.OperationExecution:
			return 4
		case agenttools.OperationMemoryRead:
			return 5
		default:
			return 6
		}
	}
	if policy.ToolProfile == ToolProfileFocusedScheduling {
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationScheduling:
			return 0
		case agenttools.OperationRuntimeContextRead:
			return 1
		case agenttools.OperationTaskInspection:
			return 2
		case agenttools.OperationCapabilityInventory:
			return 3
		case agenttools.OperationMemoryRead:
			return 4
		default:
			return 5
		}
	}
	if policy.ToolProfile == ToolProfileFocusedWebRead {
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationWebRead:
			return 0
		case agenttools.OperationMemoryRead:
			return 1
		default:
			return 2
		}
	}
	if policy.ToolProfile == ToolProfileFocusedMemoryAction {
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationMemoryRead:
			return 0
		case agenttools.OperationRuntimeContextRead:
			return 1
		case agenttools.OperationTaskInspection:
			return 2
		case agenttools.OperationCapabilityInventory:
			return 3
		case agenttools.OperationWorkspaceInspect:
			return 4
		case agenttools.OperationInspection:
			return 5
		default:
			return 6
		}
	}
	if policy.ToolProfile == ToolProfileFocusedInspection {
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationWorkspaceInspect:
			return 0
		case agenttools.OperationArtifactRead:
			return 1
		case agenttools.OperationRuntimeContextRead:
			return 2
		case agenttools.OperationMemoryRead:
			return 3
		default:
			return 4
		}
	}
	if policy.ToolProfile == ToolProfileFocusedToolDemonstration {
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationWorkspaceInspect:
			return 0
		case agenttools.OperationArtifactRead, agenttools.OperationDataRead, agenttools.OperationWebRead:
			return 1
		case agenttools.OperationInspection:
			return 2
		case agenttools.OperationRuntimeContextRead:
			return 3
		default:
			return 5
		}
	}
	if policy.RequireArtifactWrite {
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationArtifactWrite:
			return 0
		case agenttools.OperationRuntimeContextRead, agenttools.OperationWorkspaceInspect,
			agenttools.OperationCapabilityInventory, agenttools.OperationTaskInspection,
			agenttools.OperationInspection:
			return 1
		case agenttools.OperationExecution:
			return 2
		case agenttools.OperationMemoryRead:
			return 3
		case agenttools.OperationDelegation:
			return 4
		case agenttools.OperationAuthorityWrite:
			return 5
		default:
			return 6
		}
	}
	return 0
}

func toolProfileForTurn(requireArtifactWrite, allowAuthorityMutation bool) ToolProfile {
	if requireArtifactWrite && !allowAuthorityMutation {
		return ToolProfileFocusedAuthoring
	}
	return ToolProfileDefault
}

func toolAllowedForPolicy(name string, policy TurnEnvelopePolicy) bool {
	switch policy.ToolProfile {
	case ToolProfileFocusedSourceCode:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationArtifactRead, agenttools.OperationWorkspaceInspect,
			agenttools.OperationArtifactWrite, agenttools.OperationRuntimeContextRead,
			agenttools.OperationExecution,
			agenttools.OperationDataRead:
			return true
		case agenttools.OperationMemoryRead:
			return policy.AllowRetrieval
		default:
			return false
		}
	case ToolProfileFocusedAnalysisAuthoring:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationWorkspaceInspect, agenttools.OperationArtifactRead,
			agenttools.OperationArtifactWrite, agenttools.OperationRuntimeContextRead,
			agenttools.OperationExecution,
			agenttools.OperationDataRead, agenttools.OperationWebRead,
			agenttools.OperationCapabilityInventory, agenttools.OperationInspection:
			return true
		case agenttools.OperationMemoryRead:
			return policy.AllowRetrieval
		default:
			return false
		}
	case ToolProfileFocusedAuthoring:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationArtifactWrite, agenttools.OperationArtifactRead,
			agenttools.OperationRuntimeContextRead,
			agenttools.OperationDataRead, agenttools.OperationDataWrite:
			return true
		case agenttools.OperationMemoryRead:
			return policy.AllowRetrieval
		default:
			return false
		}
	case ToolProfileFocusedInspection:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationWorkspaceInspect, agenttools.OperationArtifactRead,
			agenttools.OperationRuntimeContextRead,
			agenttools.OperationDataRead, agenttools.OperationWebRead,
			agenttools.OperationInspection, agenttools.OperationCapabilityInventory,
			agenttools.OperationTaskInspection:
			return true
		case agenttools.OperationMemoryRead:
			return policy.AllowRetrieval
		default:
			return false
		}
	case ToolProfileFocusedScheduling:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationScheduling, agenttools.OperationRuntimeContextRead,
			agenttools.OperationTaskInspection,
			agenttools.OperationCapabilityInventory,
			agenttools.OperationDelegation:
			return true
		default:
			return false
		}
	case ToolProfileFocusedWebRead:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationWebRead:
			return true
		case agenttools.OperationMemoryRead:
			return policy.AllowRetrieval
		default:
			return false
		}
	case ToolProfileFocusedDelegation:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationDelegation,
			agenttools.OperationCapabilityInventory,
			agenttools.OperationTaskInspection,
			agenttools.OperationRuntimeContextRead:
			return true
		case agenttools.OperationMemoryRead:
			return policy.AllowRetrieval
		default:
			return false
		}
	case ToolProfileFocusedMemoryAction:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationMemoryRead,
			agenttools.OperationRuntimeContextRead,
			agenttools.OperationTaskInspection,
			agenttools.OperationCapabilityInventory,
			agenttools.OperationWorkspaceInspect,
			agenttools.OperationInspection:
			return true
		default:
			return false
		}
	case ToolProfileFocusedToolDemonstration:
		switch agenttools.OperationClassForName(name) {
		case agenttools.OperationWorkspaceInspect,
			agenttools.OperationArtifactRead,
			agenttools.OperationDataRead,
			agenttools.OperationWebRead,
			agenttools.OperationInspection,
			agenttools.OperationRuntimeContextRead:
			return true
		default:
			return false
		}
	default:
		return true
	}
}

func looksLikeToolDemonstrationTurn(lower string) bool {
	if strings.TrimSpace(lower) == "" {
		return false
	}
	if !containsAnyMarker(lower, []string{"tool", "tools", "skill", "skills"}) {
		return false
	}
	return containsAnyMarker(lower, []string{
		"pick one", "choose one", "select one", "use one", "use it",
		"pick a", "choose a", "select a", "at random", "random",
	})
}

func looksLikePublicWebReadTurn(content string) bool {
	return IsFreshExternalInfoRequest(content)
}

// looksLikeSubagentDelegationTask detects a turn whose explicit intent is to
// hand work to a sub-agent (delegate/orchestrate). High precision: an explicit
// sub-agent reference is the primary signal; "delegate"/"orchestrate" paired
// with an agent/roster reference is the secondary signal. Generic "agent"
// mentions without a delegation verb do not qualify.
func looksLikeSubagentDelegationTask(lower string) bool {
	if strings.TrimSpace(lower) == "" {
		return false
	}
	// Substring (not word-boundary) matching so plurals/variants register:
	// "sub-agents", "subagents". An explicit sub-agent reference is decisive.
	if strings.Contains(lower, "subagent") ||
		strings.Contains(lower, "sub-agent") ||
		strings.Contains(lower, "sub agent") {
		return true
	}
	hasDelegationVerb := strings.Contains(lower, "delegate") ||
		strings.Contains(lower, "delegation") ||
		strings.Contains(lower, "orchestrate")
	hasAgentRef := strings.Contains(lower, "agent") ||
		strings.Contains(lower, "roster") ||
		strings.Contains(lower, "specialist")
	return hasDelegationVerb && hasAgentRef
}

// containsExplicitURL reports whether the turn carries a literal URL — the
// unambiguous web-read signal that the scheduling-vs-web tie-break must never
// override (mirrors the URL fast-path in IsFreshExternalInfoRequest).
func containsExplicitURL(lower string) bool {
	return strings.Contains(lower, "http://") ||
		strings.Contains(lower, "https://") ||
		strings.Contains(lower, "www.")
}

func looksLikeSchedulingTask(lower string) bool {
	if isContextSettingOnlyTurn(lower) {
		return false
	}
	if isSchedulerInventoryRequest(lower) {
		return true
	}
	directMarkers := []string{
		"schedule ", "reminder",
		"quiet ticker", "ticker", "runs every",
	}
	if containsAnyMarker(lower, directMarkers) {
		return true
	}
	if strings.Contains(lower, "cron job") {
		return true
	}
	return strings.Contains(lower, "cron") && containsAnyMarker(lower, []string{
		"create", "set up", "setup", "add", "delete", "remove", "list", "run ",
	})
}

func isContextSettingOnlyTurn(lower string) bool {
	lower = strings.ToLower(strings.TrimSpace(lower))
	if lower == "" {
		return false
	}
	hasContextDefinition := containsAnyMarker(lower, []string{
		"for the rest of this session",
		"from now on",
		"going forward",
		"when i say",
		"when i mention",
		"means ",
		"refer to",
		"call this",
		"call it",
	})
	if !hasContextDefinition {
		return false
	}
	return containsAnyMarker(lower, []string{
		"reply only",
		"respond only",
		"answer only",
		"reply with only",
		"respond with only",
		"acknowledge",
		"say noted",
	})
}

func directExecutionPolicyReason(requireArtifactWrite, requiresInspection, requiresAnalysisAuthoring bool) string {
	switch {
	case requiresAnalysisAuthoring:
		return "inspection-backed report authoring should stay on a focused analysis+authoring envelope"
	case requireArtifactWrite:
		return "direct artifact authoring should stay on a focused execution envelope"
	case requiresInspection:
		return "direct filesystem inspection should stay on a focused inspection envelope"
	default:
		return "simple direct task should stay on a focused execution envelope"
	}
}

func requiresExplicitAuthorityMutation(content string) bool {
	lower := strings.ToLower(content)
	persistenceMarkers := []string{
		"ingest", "record", "store", "save", "capture", "persist", "promote", "register",
	}
	authorityTargetMarkers := []string{
		"canonical memory",
		"semantic memory",
		"policy store",
		"instruction registry",
		"skill registry",
		"authority layer",
		"knowledge base",
	}
	return containsAnyMarker(lower, persistenceMarkers) && containsAnyMarker(lower, authorityTargetMarkers)
}
