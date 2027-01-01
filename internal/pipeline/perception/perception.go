// perception.go builds the unified perception artifact described in
// Milestone 2 of the agentic memory architecture roadmap.
//
// Before this file, perception was spread across three lightly-related
// outputs: TaskSynthesis (intent + complexity + planned action), intent
// classification, and ad-hoc keyword matching for policy/freshness. This
// file consolidates those signals into a single PerceptionArtifact that
// downstream layers (retrieval, routing) can consume as a single
// decision artifact.
//
// The artifact carries:
//   - intent: the user's goal classification.
//   - source_of_truth: which memory tier should be treated as authoritative
//     for this query — semantic (facts/policy), procedural (workflows),
//     relationship (graph), episodic (past experience), external (must
//     fetch), or none.
//   - required_memory_tiers: which tiers retrieval MUST consult before
//     answering. Empty when a conversational turn can skip retrieval.
//   - decomposition_needed: whether the query warrants subtask breakdown.
//   - freshness_required: whether the answer depends on current state.
//   - confidence: classifier confidence 0-1.

package perception

import (
	"roboticus/internal/pipeline/classify"
	"roboticus/internal/pipeline/tasksynth"
	"roboticus/internal/pipeline/turntext"
	"strings"
)

// SourceOfTruth identifies which memory tier (or external fetch) should be
// authoritative for this query. Retrieval uses this to weight tier outputs
// during assembly.
type SourceOfTruth string

const (
	SourceSemantic     SourceOfTruth = "semantic"
	SourceProcedural   SourceOfTruth = "procedural"
	SourceRelationship SourceOfTruth = "relationship"
	SourceEpisodic     SourceOfTruth = "episodic"
	SourceExternal     SourceOfTruth = "external"
	SourceNone         SourceOfTruth = "none"
)

// PerceptionArtifact is the unified perception output.
type PerceptionArtifact struct {
	Intent                string
	SourceOfTruth         SourceOfTruth
	RequiredMemoryTiers   []string
	DecompositionNeeded   bool
	FreshnessRequired     bool
	ProceduralUncertainty bool
	Confidence            float64
}

// BuildPerception produces a PerceptionArtifact from the raw user content
// plus the already-computed task synthesis. The function is deterministic:
// given identical inputs it returns an identical artifact, so traces and
// tests stay reproducible.
func BuildPerception(content string, synthesis tasksynth.TaskSynthesis) PerceptionArtifact {
	return BuildPerceptionClassified(content, synthesis, classify.TurnClassification{})
}

// BuildPerceptionClassified is BuildPerception with the turn classifier evidence: the live-web
// head (or a literal URL) decides external routing and freshness.
func BuildPerceptionClassified(content string, synthesis tasksynth.TaskSynthesis, cl classify.TurnClassification) PerceptionArtifact {
	lower := strings.ToLower(content)

	art := PerceptionArtifact{
		Intent:                synthesis.Intent,
		DecompositionNeeded:   synthesis.Complexity == "complex" || synthesis.Complexity == "specialist",
		ProceduralUncertainty: synthesis.ProceduralUncertainty,
		Confidence:            synthesis.Confidence,
	}

	localStatus := turntext.LooksLikeLocalSystemStatusTurn(lower)
	liveWeb := turntext.HasExplicitWebURL(content) || (cl.LeansLiveWeb() && !localStatus)
	art.SourceOfTruth = classifySourceOfTruth(lower, synthesis, liveWeb, localStatus, cl.Classified)
	art.FreshnessRequired = classifyFreshness(lower, synthesis, liveWeb, cl.Classified)
	art.RequiredMemoryTiers = classifyRequiredTiers(art, lower)

	return art
}

func classifySourceOfTruth(lower string, synthesis tasksynth.TaskSynthesis, liveWeb, localStatus, classified bool) SourceOfTruth {
	if liveWeb {
		return SourceExternal
	}

	if !classified && !localStatus {
		// Unclassified fallback only (no embedder): when the turn classifier ran,
		// cl.LeansLiveWeb() is authoritative for external/live-web routing so words
		// like "current" or "status of" in local/memory questions do not override it (KOP-24).
		externalMarkers := []string{
			"current ", "latest ", "real-time", "right now",
			"what's happening", "price of", "status of",
		}
		for _, marker := range externalMarkers {
			if strings.Contains(lower, marker) {
				return SourceExternal
			}
		}
	}

	// Workflow / procedure / runbook queries: procedural memory.
	if tasksynth.HasProceduralLearningCue(lower) {
		return SourceProcedural
	}

	// Dependency / impact / graph queries: relationship memory.
	relationshipMarkers := []string{
		"depends on", "dependency", "depends", "impact",
		"impacted by", "blast radius", "affected by",
		"owner of", "owned by", "who owns",
	}
	for _, marker := range relationshipMarkers {
		if strings.Contains(lower, marker) {
			return SourceRelationship
		}
	}

	// Policy / compliance / spec queries: semantic memory owns the truth.
	semanticMarkers := []string{
		"policy", "policies", "compliance", "spec ", "specification",
		"documentation", "docs", "rule", "rules", "regulation",
		"definition", "what is", "what does", "explain",
	}
	for _, marker := range semanticMarkers {
		if strings.Contains(lower, marker) {
			return SourceSemantic
		}
	}

	// Past experience queries: episodic memory.
	episodicMarkers := []string{
		"did we", "have we", "last time", "previously",
		"in the past", "we tried", "before",
	}
	for _, marker := range episodicMarkers {
		if strings.Contains(lower, marker) {
			return SourceEpisodic
		}
	}

	// No retrieval needed for short conversational turns.
	if !synthesis.RetrievalNeeded {
		return SourceNone
	}
	if synthesis.ProceduralUncertainty {
		return SourceProcedural
	}
	return SourceEpisodic
}

func classifyFreshness(lower string, synthesis tasksynth.TaskSynthesis, liveWeb, classified bool) bool {
	if liveWeb {
		return true
	}
	if classified {
		return false
	}
	return verificationRequiresFreshness(lower, synthesis.Intent)
}

// classifyRequiredTiers decides which memory tiers retrieval MUST consult
// based on the source-of-truth. Callers can still consult additional tiers
// opportunistically: this is the minimum required set.
func classifyRequiredTiers(art PerceptionArtifact, lower string) []string {
	if art.SourceOfTruth == SourceNone {
		return nil
	}
	seen := make(map[string]struct{})
	var tiers []string
	add := func(tier string) {
		if _, ok := seen[tier]; ok {
			return
		}
		seen[tier] = struct{}{}
		tiers = append(tiers, tier)
	}

	switch art.SourceOfTruth {
	case SourceSemantic:
		add("semantic")
	case SourceProcedural:
		add("procedural")
	case SourceRelationship:
		add("relationship")
	case SourceEpisodic:
		add("episodic")
	case SourceExternal:
		// External queries still benefit from semantic / episodic context.
		add("semantic")
		add("episodic")
	}

	// Decomposition work benefits from procedural retrieval so the agent can
	// reuse an existing workflow.
	if art.DecompositionNeeded {
		add("procedural")
	}
	if art.ProceduralUncertainty {
		add("procedural")
		add("episodic")
	}

	return tiers
}

// Lifted verbatim from verifier_topic.go (deleted with the guards/verifier).
func verificationRequiresFreshness(prompt, intent string) bool {
	lower := strings.ToLower(prompt + " " + intent)
	return turntext.ContainsAny(lower,
		"latest", "current", "today", "now", "recent", "recently",
		"up-to-date", "updated", "newest", "version",
	)
}
