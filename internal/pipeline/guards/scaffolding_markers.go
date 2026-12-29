package guards

// Scaffolding phrase constants shared by the producer (pipeline SummaryFor) and
// the output-leak guard (SystemPromptLeakGuard). The snapshot is model-facing
// grounding: it must reach the model but never the user, so these phrases are
// also leak signatures. Defining them once keeps producer and guard from
// drifting. ConfiguredAccessAuthoritativeStateMarker is intentionally the bare
// substring so it also matches the capability snapshot "...authoritative
// runtime state for capability questions" phrasing.
const (
	ConfiguredAccessAuthoritativeStateMarker = "authoritative runtime state"
	ConfiguredAccessNoInferDirective         = "Do not infer access from installed skills, selected tools, memory, filesystem paths, or generic integration wording."
)
