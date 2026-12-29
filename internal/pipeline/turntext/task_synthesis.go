package turntext

import "strings"

func LooksLikeMemoryBackedActionTask(lower string) bool {
	return ContainsAnyMarker(lower, []string{"review your memories", "review my memories", "check your memories", "search your memories"}) ||
		(ContainsAnyMarker(lower, []string{"memory", "memories"}) &&
			ContainsAnyMarker(lower, []string{"proactive action", "proactive", "without requiring substantial input", "without asking"}))
}

func LooksLikeDerivableDirectFactQuestion(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	return looksLikeTimeQuestion(lower) || looksLikeSimpleArithmeticQuestion(lower) || looksLikeLanguageRuntimeFactQuestion(lower)
}

func looksLikeTimeQuestion(lower string) bool {
	timeMarkers := []string{
		"what time is it",
		"current time",
		"time is it",
		"what's the time",
		"what is today's date",
		"what day is it",
	}
	return ContainsAnyMarker(lower, timeMarkers)
}

func looksLikeSimpleArithmeticQuestion(lower string) bool {
	if strings.Contains(lower, "what is 2 + 2") || strings.Contains(lower, "what's 2 + 2") {
		return true
	}
	if strings.Contains(lower, "return only the number") || strings.Contains(lower, "reply only with the number") {
		for _, op := range []string{"+", "-", "*", "/"} {
			if strings.Contains(lower, op) {
				return true
			}
		}
	}
	return false
}

// LooksLikeGeneralKnowledgeQuestion reports whether a question is answerable from
// the model's own world knowledge: a conceptual "why/how/explain" question with no
// reference to the user's own stored facts or the session's history. These must
// answer from model knowledge rather than routing into memory recall, which
// deflects with a false capability denial on empty memory. The user/session-context
// guard keeps genuine recall questions ("what did I tell you to remember?", "how
// does the access code I gave you work?") on the retrieval path.
func LooksLikeGeneralKnowledgeQuestion(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if !hasConceptualExplanationShape(lower) {
		return false
	}
	return !referencesUserOrSessionContext(lower)
}

func hasConceptualExplanationShape(lower string) bool {
	conceptualMarkers := []string{
		"explain", "why do", "why does", "why is", "why are", "why can",
		"how do", "how does", "how is", "how are", "how can", "how would",
		"difference between", "what is the purpose of", "what causes",
		"what does it mean", "describe how", "describe why",
	}
	return ContainsAnyMarker(lower, conceptualMarkers)
}

// referencesUserOrSessionContext reports whether a question points at the user's
// own stored facts or the conversation's history — the signal that the answer
// lives in memory, not the model's world knowledge. Bare assistant-addressee
// "you" ("can you explain ...") is deliberately excluded; only recall
// collocations ("you told me", "did you tell") and first-person/possessive
// references count.
func referencesUserOrSessionContext(lower string) bool {
	recallMarkers := []string{
		"remember", "recall",
		"you told me", "you said", "you mentioned", "you noted",
		"you stored", "you saved", "did you tell", "you already",
		"i told you", "i already told", "did i tell", "what did i", "have i told",
		"i mentioned", "i gave you", "i gave", "i shared",
		"we discussed", "we discuss", "we talked", "we agreed", "we established",
		"earlier", "last time", "previously", "as before", "same as before",
		"my", "mine",
	}
	return ContainsAnyMarker(lower, recallMarkers)
}

func looksLikeLanguageRuntimeFactQuestion(lower string) bool {
	runtimeMarkers := []string{
		"in go, what does",
		"in go what does",
		"in python, what does",
		"in python what does",
		"in javascript, what does",
		"in javascript what does",
		"in rust, what does",
		"in rust what does",
		"what does `len(",
		"what does len(",
		"when the slice is nil",
	}
	if !ContainsAnyMarker(lower, runtimeMarkers) {
		return false
	}
	return strings.Contains(lower, "return")
}
