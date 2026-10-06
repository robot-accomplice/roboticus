package llm

import "sync"

// trailingSystemSupport records, per provider base URL, a PROVEN answer to "does this provider's chat
// template accept a system message after the user turn?". Only a probe of the running template
// (ProbeSidecarAcceptsTrailingSystem) writes it. An absent entry means unknown, and unknown keeps
// consolidateSystemMessages on, because consolidation is the shape every template accepts.
var trailingSystemSupport sync.Map // base URL -> bool

// RecordTrailingSystemSupport stores a probe result for the provider at baseURL.
func RecordTrailingSystemSupport(baseURL string, accepts bool) {
	trailingSystemSupport.Store(baseURL, accepts)
}

// ForgetTrailingSystemSupport drops the stored result, returning the provider to the safe default.
// Call it when the template that was probed may no longer be the one serving (a failed re-probe,
// a restart onto another model).
func ForgetTrailingSystemSupport(baseURL string) {
	trailingSystemSupport.Delete(baseURL)
}

// trailingSystemProven reports whether the provider at baseURL is proven to accept a trailing
// system message.
func trailingSystemProven(baseURL string) bool {
	v, ok := trailingSystemSupport.Load(baseURL)
	accepts, _ := v.(bool)
	return ok && accepts
}
