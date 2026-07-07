package api

import "testing"

// The 60s fast-endpoint timeout must EXEMPT synchronous agent inference paths — a slow or
// cold-start local model can legitimately take 30-120s per turn (bounded by the 300s
// model-call/loop budgets, not this HTTP timeout). The session chat endpoint
// (POST /api/sessions/{id}/messages) was missing from the exemption list, so local turns
// running past 60s were killed with a 504 before finishing. This pins the exemptions.
func TestIsLongRunningInferencePath(t *testing.T) {
	exempt := []string{
		"/api/sessions/abc123/messages", // the agent chat turn — the regression this fixes
		"/api/agent/message",
		"/api/models/exercise",
		"/ws",
		"/api/sessions/xyz/stream",
	}
	for _, p := range exempt {
		if !isLongRunningInferencePath(p) {
			t.Errorf("path %q must be EXEMPT from the 60s fast-endpoint timeout (long-running inference)", p)
		}
	}

	fast := []string{
		"/api/sessions",          // list sessions — fast, keep the timeout
		"/api/health",            // health check
		"/api/models",            // model list
		"/api/sessions/abc/name", // rename — fast
	}
	for _, p := range fast {
		if isLongRunningInferencePath(p) {
			t.Errorf("path %q is a fast endpoint and must keep the 60s timeout", p)
		}
	}
}
