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
// Every entry is FIRST-PERSON-ANCHORED on purpose: these mark the AGENT reciting
// a foreign identity/provenance about ITSELF, not third-person/descriptive prose.
// The bare phrases "as a language model" / "as a large language model" were
// deliberately REMOVED — they substring-matched innocent descriptive content
// ("treat the local sidecar as a language model server"), wrongly quarantining
// memories and rejecting turns (RCA, 2026-06-29). The genuine recitations they
// were meant to catch ("As a language model, I cannot…", "I'm a language model")
// are covered by the comma-I / first-person variants below.
//
// SINGLE SOURCE OF TRUTH: internal/pipeline/guards_truthfulness.go ALIASES this
// list (it no longer re-declares the phrases), so the ingest gate and the db
// hygiene pass can never drift out of lockstep.
var ForeignIdentityMarkers = []string{
	"as an ai developed by",
	"as an ai language model",
	"i am claude",
	"i'm chatgpt",
	"as a large language model, i",
	"i am a large language model",
	"i'm a large language model",
	"i was created by openai",
	"i was created by anthropic",
	"i was made by google",
	"as an ai developed by microsoft",
	"as an ai text-based interface",
	"as an ai, i can't",
	"as an ai, i cannot",
	"as a language model, i",
	"i am a language model",
	"i'm a language model",
}
