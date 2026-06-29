package core

// ForeignIdentityMarkers is the single source of truth for foreign / wrong-AI
// identity boilerplate phrases — content that asserts the agent is some other
// system ("I am Claude", "I'm ChatGPT") or recites generic foreign-AI provenance
// ("as an AI developed by OpenAI", "as a large language model"). Recalled poison
// compounds: a stored turn carrying this boilerplate, surfaced through memory
// retrieval, teaches the agent to keep confabulating a foreign identity, so it
// must be neutralized at BOTH the ingest gate and the historical hygiene pass.
//
// It is intended to be shared by:
//   - the pipeline truthfulness guard / session ingest gate
//     (internal/pipeline), which refuses NEW wrong-identity turns; and
//   - the db hygiene pass (internal/db), which quarantines/stales pre-existing
//     episodic_memory rows whose stored content carries one of these markers.
//
// All entries are lowercase; match against lower()ed content.
//
// NOTE (duplication flag, 2026-06-29): internal/pipeline/guards_truthfulness.go
// still declares an unexported foreignIdentityMarkers slice with the same
// phrases. That copy could not be migrated to consume this list here without
// editing the pipeline package (out of scope for the change that introduced this
// canonical list). The pipeline copy should be deleted and replaced with a
// reference to core.ForeignIdentityMarkers in a follow-up pipeline-domain change
// so the two sides stay in lockstep.
var ForeignIdentityMarkers = []string{
	"as an ai developed by",
	"as an ai language model",
	"i am claude",
	"i'm chatgpt",
	"as a large language model",
	"i was created by openai",
	"i was created by anthropic",
	"i was made by google",
	"as an ai developed by microsoft",
	"as an ai text-based interface",
	"as an ai, i can't",
	"as an ai, i cannot",
	"as a language model",
}
