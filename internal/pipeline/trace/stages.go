package trace

import "strings"

// Stage is the typed identifier for a pipeline execution stage (#452).
// Its string value is the canonical trace span name so existing trace JSON,
// watchdog snapshots, and turn diagnostics remain byte-compatible.
type Stage string

// StageSpec binds a typed Stage to its stable decimal log ID and human-readable label.
// Decimal IDs are stable identifiers, not mutable positions: inserting a stage between
// two existing stages assigns a decimal rather than renumbering successors.
type StageSpec struct {
	Stage     Stage
	DecimalID string
	Label     string
	Major     bool
}

const (
	StageValidation                       Stage = "validation"
	StageInjectionDefense                 Stage = "injection_defense"
	StageDedupCheck                       Stage = "dedup_check"
	StageSessionResolution                Stage = "session_resolution"
	StageMessageStorage                   Stage = "message_storage"
	StageTurnCreation                     Stage = "turn_creation"
	StageDecompositionGate                Stage = "decomposition_gate"
	StageTaskSynthesis                    Stage = "task_synthesis"
	StageAuthorityResolution              Stage = "authority_resolution"
	StageMemoryRetrieval                  Stage = "memory_retrieval"
	StageDelegatedExecution               Stage = "delegated_execution"
	StageSkillDispatch                    Stage = "skill_dispatch"
	StageSchedulerDirectMutation          Stage = "scheduler_direct_mutation"
	StageToolActionDirect                 Stage = "tool_action_direct"
	StageFilesystemCountDirect            Stage = "filesystem_count_direct"
	StageArtifactBlockedDestinationDirect Stage = "artifact_blocked_destination_direct"
	StageArtifactWriteDirect              Stage = "artifact_write_direct"
	StageFileExistenceDirect              Stage = "file_existence_direct"
	StageFilesystemListingDirect          Stage = "filesystem_listing_direct"
	StageMemoryIntakeDirect               Stage = "memory_intake_direct"
	StageFilesystemDistributionDirect     Stage = "filesystem_distribution_direct"
	StageArchitectureInspectionDirect     Stage = "architecture_inspection_direct"
	StageShortcutDispatch                 Stage = "shortcut_dispatch"
	StageCacheCheck                       Stage = "cache_check"
	StageToolPruning                      Stage = "tool_pruning"
	StageHippocampusSummary               Stage = "hippocampus_summary"
	StagePrepareInference                 Stage = "prepare_inference"
	StageInference                        Stage = "inference"
	StagePostInference                    Stage = "post_inference"
	StageGuardAndFinalize                 Stage = "guard_and_finalize"
)

// stageRegistry is the authoritative ordered registry of pipeline stages and their
// stable decimal log IDs. Keep this aligned with Pipeline.Run's stage sequence.
var stageRegistry = []StageSpec{
	{Stage: StageValidation, DecimalID: "1", Label: "Input validation", Major: true},
	{Stage: StageInjectionDefense, DecimalID: "2", Label: "Injection defense", Major: true},
	{Stage: StageDedupCheck, DecimalID: "3", Label: "Dedup tracking", Major: true},
	{Stage: StageSessionResolution, DecimalID: "4", Label: "Session resolution", Major: true},
	{Stage: StageMessageStorage, DecimalID: "5", Label: "User message storage", Major: true},
	{Stage: StageTurnCreation, DecimalID: "6", Label: "Turn creation", Major: true},
	{Stage: StageDecompositionGate, DecimalID: "7", Label: "Decomposition gate", Major: true},
	{Stage: StageTaskSynthesis, DecimalID: "7.5", Label: "Task synthesis"},
	{Stage: StageAuthorityResolution, DecimalID: "8", Label: "Authority resolution", Major: true},
	{Stage: StageMemoryRetrieval, DecimalID: "8.5", Label: "Memory retrieval"},
	{Stage: StageDelegatedExecution, DecimalID: "9", Label: "Delegated execution", Major: true},
	{Stage: StageSkillDispatch, DecimalID: "10", Label: "Skill-first fulfillment", Major: true},
	{Stage: StageSchedulerDirectMutation, DecimalID: "10.5", Label: "Scheduler direct mutation"},
	{Stage: StageToolActionDirect, DecimalID: "10.51", Label: "Tool action direct"},
	{Stage: StageFilesystemCountDirect, DecimalID: "10.52", Label: "Filesystem count direct"},
	{Stage: StageArtifactBlockedDestinationDirect, DecimalID: "10.53", Label: "Artifact blocked destination direct"},
	{Stage: StageArtifactWriteDirect, DecimalID: "10.54", Label: "Artifact write direct"},
	{Stage: StageFileExistenceDirect, DecimalID: "10.55", Label: "File existence direct"},
	{Stage: StageFilesystemListingDirect, DecimalID: "10.56", Label: "Filesystem listing direct"},
	{Stage: StageMemoryIntakeDirect, DecimalID: "10.57", Label: "Memory intake direct"},
	{Stage: StageFilesystemDistributionDirect, DecimalID: "10.58", Label: "Filesystem distribution direct"},
	{Stage: StageArchitectureInspectionDirect, DecimalID: "10.59", Label: "Architecture inspection direct"},
	{Stage: StageShortcutDispatch, DecimalID: "11", Label: "Shortcut dispatch", Major: true},
	{Stage: StageCacheCheck, DecimalID: "11.5", Label: "Cache check"},
	{Stage: StageToolPruning, DecimalID: "11.6", Label: "Tool pruning"},
	{Stage: StageHippocampusSummary, DecimalID: "11.65", Label: "Hippocampus summary"},
	{Stage: StagePrepareInference, DecimalID: "11.75", Label: "Prepare inference context"},
	{Stage: StageInference, DecimalID: "12", Label: "Inference", Major: true},
	{Stage: StagePostInference, DecimalID: "12.5", Label: "Post-inference"},
	{Stage: StageGuardAndFinalize, DecimalID: "13", Label: "Guard chain and post-turn ingest", Major: true},
}

var (
	stageByName    map[Stage]StageSpec
	stageByDecimal map[string]StageSpec
)

func init() {
	stageByName = make(map[Stage]StageSpec, len(stageRegistry))
	stageByDecimal = make(map[string]StageSpec, len(stageRegistry))
	for _, spec := range stageRegistry {
		stageByName[spec.Stage] = spec
		stageByDecimal[spec.DecimalID] = spec
	}
}

// AllStages returns a copy of the ordered pipeline stage registry.
func AllStages() []StageSpec {
	out := make([]StageSpec, len(stageRegistry))
	copy(out, stageRegistry)
	return out
}

// MajorStageCount returns the number of major (integer-numbered) pipeline stages.
func MajorStageCount() int {
	count := 0
	for _, spec := range stageRegistry {
		if spec.Major {
			count++
		}
	}
	return count
}

// LookupStage returns the registered StageSpec for a typed Stage.
func LookupStage(stage Stage) (StageSpec, bool) {
	spec, ok := stageByName[stage]
	return spec, ok
}

// LookupStageByDecimal returns the registered StageSpec for a decimal stage ID (e.g. "11.65").
func LookupStageByDecimal(decimalID string) (StageSpec, bool) {
	spec, ok := stageByDecimal[strings.TrimSpace(decimalID)]
	return spec, ok
}

// StageDecimalID returns the stable decimal log ID for a span name, or "" if unregistered.
func StageDecimalID(spanName string) string {
	if spec, ok := stageByName[Stage(spanName)]; ok {
		return spec.DecimalID
	}
	return ""
}
