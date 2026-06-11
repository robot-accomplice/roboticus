package core

import "strings"

// contextDependentAcknowledgements are whole-input replies whose correct answer
// depends on what was just said, not on the words themselves.
var contextDependentAcknowledgements = map[string]struct{}{
	"ok": {}, "okay": {}, "k": {}, "kk": {}, "yes": {}, "yeah": {}, "yep": {},
	"yup": {}, "ya": {}, "sure": {}, "thanks": {}, "thank you": {}, "thx": {},
	"ty": {}, "got it": {}, "understood": {}, "cool": {}, "alright": {},
	"sounds good": {}, "great": {}, "perfect": {}, "no": {}, "nope": {},
	"no problem": {}, "np": {},
}

// contextDependentPrefixes are affirmation/continuation/reference openers whose
// resolution requires the pending action from the prior turn.
var contextDependentPrefixes = []string{
	"yes please", "yes, please", "please do", "go ahead", "go for it",
	"do it", "do that", "continue", "keep going", "carry on", "proceed",
	"sounds good", "ok do", "okay do", "sure thing", "the first", "the second",
	"the third", "the last", "that one", "this one", "both", "neither", "next",
	"the other",
}

// IsContextDependentPrompt reports whether an input's correct response depends on
// the conversation state — a pending action from the prior turn — rather than on
// the words of the input itself: affirmations, acknowledgements, continuations,
// and short references.
//
// Such turns must never be served from or stored in a content-keyed response
// cache. The cache key is the words; the correct answer is the context. Caching
// them replays a stale, context-free answer for a later affirmation — the
// "Yes, please do" -> "What's on your mind?" turn-collapse. Both the pipeline
// semantic cache and the lower llm cache gate on this predicate so neither tier
// can resurrect the collapse.
//
// The input may be raw or already normalized; it is lowercased and trimmed here.
func IsContextDependentPrompt(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	if _, ok := contextDependentAcknowledgements[lower]; ok {
		return true
	}
	for _, p := range contextDependentPrefixes {
		if lower == p || strings.HasPrefix(lower, p+" ") {
			return true
		}
	}
	// Very short inputs are almost always context-dependent follow-ups, not
	// self-contained queries worth a content-keyed cache entry.
	if len(strings.Fields(lower)) <= 3 {
		return true
	}
	return false
}
