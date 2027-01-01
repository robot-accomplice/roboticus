package routes

import (
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// Health status values. `ok` is unchanged so existing consumers keep working; `degraded` is the new
// truthful answer for a daemon that is up but cannot currently serve a completion.
const (
	healthOK       = "ok"
	healthDegraded = "degraded"
)

// servingAssessment answers the only question a health check is actually asked: can this daemon do
// its job right now, and if not, why.
//
// The field it replaces was the string literal "ok". It had never reflected anything, which a live
// probe caught the hard way: throughout a 100% outage of the chat path -- every request returning
// 500 -- /api/health reported {"status":"ok"} while its OWN providers array showed the responsible
// provider degraded. Any monitor polling it, including this project's own liveness guard, saw green
// during a total outage. A constant dressed as a signal is worse than no signal, because the people
// relying on it believe they are covered.
type servingAssessment struct {
	Status string `json:"status"`
	// CanServeCompletions is the machine-readable form. A monitor should not have to string-match
	// a human-facing word to learn whether the product works.
	CanServeCompletions bool `json:"can_serve_completions"`
	// Reason names WHICH configured route is unusable and why, so a degraded report is actionable
	// rather than a colour. Empty when serving.
	Reason string `json:"reason,omitempty"`
}

// assessServing derives serving capability from the CONFIGURED routes only -- the primary and its
// fallbacks -- not from the full provider list.
//
// That distinction is the whole design. The daemon lists every provider it knows about (23 of them
// on a default install), nearly all unconfigured and sitting at a closed breaker simply because
// nothing has ever tried them. Deriving health from "is any provider closed" would report ok
// forever, which is the bug being fixed. Deriving it from "is any provider degraded" would report
// degraded forever on a normal install, which is the opposite failure and just as useless: a signal
// that is always red gets muted, and then it is not a signal either.
//
// The routes the operator actually configured are the ones whose failure means the product is down.
func assessServing(statuses []llm.ProviderStatus, cfg *core.Config, storeErr error) servingAssessment {
	// PERSISTENCE FIRST. A turn that cannot be recorded cannot be served, whatever the providers
	// say -- so this dominates the provider verdict rather than being averaged with it.
	//
	// This surface exists because /api/health answered "ok" while its own providers array showed
	// the responsible provider degraded, and a monitor saw green through a total outage. The
	// identical blind spot sat one layer down and cost a release soak three hours on 2026-08-19: a
	// daemon whose database held ZERO tables reported can_serve_completions=true and answered
	// session creation with 201, then returned HTTP 500 for 31 consecutive turns. Serving health
	// was derived from providers ALONE and never once asked whether the store could take a write.
	//
	// storeErr is passed in rather than probed here so this stays a pure function over its inputs:
	// the caller owns the timeout and the store handle, and every branch is unit-testable offline.
	if storeErr != nil {
		return servingAssessment{
			Status:              healthDegraded,
			CanServeCompletions: false,
			Reason:              "persistence unavailable: " + storeErr.Error(),
		}
	}
	if cfg == nil || len(statuses) == 0 {
		// Nothing to assess against. Report ok rather than inventing a verdict: an unknown state
		// must not masquerade as a diagnosis, in either direction.
		return servingAssessment{Status: healthOK, CanServeCompletions: true}
	}

	byName := make(map[string]llm.ProviderStatus, len(statuses))
	for _, s := range statuses {
		byName[strings.ToLower(s.Name)] = s
	}

	routes := append([]string{cfg.Models.Primary}, cfg.Models.Fallback...)
	assessed := 0
	var firstReason string
	for _, route := range routes {
		provider := providerOfRoute(route)
		if provider == "" {
			continue
		}
		st, known := byName[provider]
		if !known {
			// A configured route naming a provider the service does not have is its own defect, but
			// it is a CONFIG defect and the config domain reports it. Do not double-report it here
			// as a serving outage; the remaining routes may well be fine.
			continue
		}
		assessed++
		if usable, why := routeUsable(st); usable {
			return servingAssessment{Status: healthOK, CanServeCompletions: true}
		} else if firstReason == "" {
			firstReason = provider + ": " + why
		}
	}
	if assessed == 0 {
		// No configured route could be evaluated. Silence is the honest answer, not a verdict.
		return servingAssessment{Status: healthOK, CanServeCompletions: true}
	}
	return servingAssessment{
		Status:              healthDegraded,
		CanServeCompletions: false,
		Reason:              "no configured route can currently serve a completion (" + firstReason + ")",
	}
}

// routeUsable reports whether a provider can be dispatched to right now.
//
// A HALF-OPEN breaker counts as usable: that is the state a recovering provider sits in while it is
// being probed, and reporting a recovering daemon as down would make the signal flap on exactly the
// transient blips an operator does not want paged about.
func routeUsable(st llm.ProviderStatus) (bool, string) {
	switch {
	case st.CreditTripped && !st.CreditProbing:
		return false, "credit exhausted"
	case strings.EqualFold(string(st.HealthState), "unavailable"):
		return false, "unavailable"
	case st.State == llm.CircuitOpen:
		return false, "circuit breaker open"
	default:
		return true, ""
	}
}

// providerOfRoute extracts the provider from a "provider/model" route spec, lowercased for lookup.
// A bare model name (no slash) names no provider and is skipped rather than guessed at.
func providerOfRoute(route string) string {
	route = strings.TrimSpace(route)
	if i := strings.Index(route, "/"); i > 0 {
		return strings.ToLower(route[:i])
	}
	return ""
}
