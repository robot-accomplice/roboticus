package directturn

// Runtime model labels. These are the value of Outcome.Model for turns answered WITHOUT inference,
// and they land in persisted telemetry, so they are identifiers rather than display strings: a typo
// splits one stage's history in two and both halves look plausible.
//
// The "runtime/" prefix is what distinguishes them from a real model name in a query over that
// telemetry -- a row saying `runtime/filesystem` did not call a provider.
const (
	ModelRuntimeFilesystem     = "runtime/filesystem"
	ModelRuntimeToolAction     = "runtime/tool-action"
	ModelRuntimeMemoryIntake   = "runtime/memory-intake"
	ModelRuntimeArtifact       = "runtime/artifact"
	ModelRuntimeArtifactPolicy = "runtime/artifact-policy"
	ModelRuntimeInspection     = "runtime/inspection"
	ModelRuntimeScheduler      = "runtime/scheduler"
)
