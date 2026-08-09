// Code organization: part of package routes, split by responsibility to honor the ~500-line cap.
package routes

import (
	"context"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/pipeline"
)

// When no api_key is configured -- the DEFAULT -- APIKeyAuth admits any loopback request and tags
// it as having proved nothing. The tag's own documentation says so: "Any local process (a package
// postinstall script, a browser extension's native host, a compromised shell) can produce such a
// request, so surfaces that take irreversible real-world action must not treat it as the operator."
//
// It had exactly two consumers, both governing the BROWSER. The route that runs an AGENT TURN read
// it nowhere and resolved through AuthorityAPIKey, which grants security.api_authority
// unconditionally -- "operator" by default, with approvals off by default. The same keyless local
// process that was refused permission to STOP the browser could run bash, which is RiskDangerous,
// unsandboxed, and inherits the daemon's full environment. The narrower surface was gated and the
// wider one was not.
//
// These tests pin the resolved CLAIM rather than the preset's identity, because the claim is what
// the policy engine enforces: a future preset refactor that quietly restores api_authority has to
// fail here.

func TestAPIPresetFor_KeylessCallerCannotWieldOperatorAuthority(t *testing.T) {
	// security.api_authority at its default: what an authenticated API caller gets.
	sec := core.ClaimSecurityConfig{APIAuthority: core.AuthorityOperator}

	unauth := APIPresetFor(WithUnauthenticatedLoopback(context.Background()))
	claim := pipeline.ResolveSecurityClaim(unauth.AuthorityMode, nil, sec)

	if claim.Authority != core.AuthorityExternal {
		t.Errorf("a caller that presented no key resolved to %v; it must be external, or any "+
			"local process reaches bash, config_set and wallet spend with no key, no approval "+
			"and no human in the loop", claim.Authority)
	}
	if claim.Ceiling != core.AuthorityExternal {
		t.Errorf("ceiling = %v; an unauthenticated caller must not be able to raise its own "+
			"authority, including by carrying an RBAC principal", claim.Ceiling)
	}
	for _, src := range claim.Sources {
		if src == core.ClaimSourceAPIKey {
			t.Error("the claim is sourced to an API key that was never presented; the audit " +
				"trail must record what actually authenticated the caller, which is nothing")
		}
	}
}

func TestAPIPresetFor_AuthenticatedCallerKeepsItsConfiguredAuthority(t *testing.T) {
	// The counterweight: this is a downgrade for keyless callers ONLY. If it also demoted
	// authenticated ones, the fix would be a silent regression for every operator who set a key.
	sec := core.ClaimSecurityConfig{APIAuthority: core.AuthorityOperator}

	authed := APIPresetFor(context.Background())
	claim := pipeline.ResolveSecurityClaim(authed.AuthorityMode, nil, sec)

	if claim.Authority != core.AuthorityOperator {
		t.Errorf("a caller that presented a key resolved to %v, want operator: presenting the "+
			"configured api_key must still grant security.api_authority", claim.Authority)
	}
}

// The tag lives on the REQUEST context. AgentMessage replaces it with a Background-derived
// context when the caller passes execution_timeout_ms, so a preset read from THAT context sees no
// tag and silently restores full authority -- and only for callers who passed a timeout, which is
// the kind of conditional hole that survives review.
func TestAPIPresetFor_DetachedContextLosesTheTag(t *testing.T) {
	reqCtx := WithUnauthenticatedLoopback(context.Background())
	detached, cancel := context.WithCancel(context.Background())
	defer cancel()

	if APIPresetFor(reqCtx).AuthorityMode != pipeline.AuthorityUnauthenticatedAPI {
		t.Fatal("the request context must resolve to the unauthenticated preset")
	}
	if APIPresetFor(detached).AuthorityMode == pipeline.AuthorityUnauthenticatedAPI {
		t.Fatal("a detached context cannot carry the tag; this test exists to document that " +
			"handlers must pass r.Context() here, never the detached run context")
	}
}
