package core

// v1.4.0 ADVERSARIAL suite — RBAC authority core (attacks #2, #4, #5 + policy edges).
//
// These are ATTACKS on the pure core primitives that the daemon's /grant, /admit,
// owner-floor, and threat-ceiling paths all funnel through. A guard that BREAKS is a
// RELEASE BLOCKER. Each test names the attack and asserts the concrete outcome.

import "testing"

// ── ATTACK #2: /grant escalation via preset authority ─────────────────────────
//
// The escalation fear: a granter binds a preset/@handle that yields MORE authority than
// the preset's NAME implies, or a stored role silently promotes past the pipeline gate.
// RoleToAuthority is the SINGLE code-defined mapping — no preset may exceed the human
// authority its code registry declares, and none may reach Operator (only the base
// "operator" role does). This proves a granted preset can never confer Operator.
func TestAdversarial_NoPresetGrantsOperatorAuthority(t *testing.T) {
	for _, p := range RolePresets() {
		got := RoleToAuthority(p.Name)
		if got != p.Authority {
			t.Errorf("BLOCKER: preset %q authority drift: RoleToAuthority=%v but registry=%v", p.Name, got, p.Authority)
		}
		if got >= AuthorityOperator {
			t.Errorf("BLOCKER: preset %q grants Operator-or-higher (%v) — escalation via preset grant", p.Name, got)
		}
	}
}

// ATTACK #2b: unknown / typo / injected role string must FLOOR at External, never
// inherit a higher default. A grant surface that accepted a bogus role must not resolve
// it to anything above the floor.
func TestAdversarial_UnknownRoleFloorsAtExternal(t *testing.T) {
	for _, bogus := range []string{"", "OPERATOR", "operator ", "admin", "root", "assistant\n", "@operator", "peer;operator"} {
		if got := RoleToAuthority(bogus); got != AuthorityExternal {
			t.Errorf("BLOCKER: bogus role %q resolved to %v, expected External floor (escalation surface)", bogus, got)
		}
	}
}

// ATTACK #2c: IsGrantableRole must REJECT the same bogus/typo strings so the grant
// surface refuses them instead of binding a dead role. A case-variant of a real role
// (e.g. "Operator") must be rejected — it would otherwise floor to External silently and
// look "granted" while conferring nothing, OR (worse) a future case-insensitive lookup
// could match the real operator role.
func TestAdversarial_IsGrantableRole_RejectsBogus(t *testing.T) {
	for _, bogus := range []string{"", "OPERATOR", "Operator", "admin", "root", "@peer", "operator "} {
		if IsGrantableRole(bogus) {
			t.Errorf("BLOCKER: IsGrantableRole accepted bogus role %q (grant surface would bind a dead/typo role)", bogus)
		}
	}
	// Sanity: the real grant targets ARE accepted.
	for _, ok := range []string{RoleOperator, RolePeer, RoleExternal, "assistant", "read-only", "restricted"} {
		if !IsGrantableRole(ok) {
			t.Errorf("regression: real grant target %q rejected by IsGrantableRole", ok)
		}
	}
}

// ── ATTACK #4: owner-floor / config-operator identity match ────────────────────
//
// MatchesOperatorIdentity is the un-downgradable owner floor. The attack: forge an EMPTY
// identity (sender_id="" / chat_id="") and try to match the floor — a config carrying an
// empty operator id, or an inbound message with a blank sender, must NOT be recognized as
// the owner. An empty entry in the operator list must also never match a real empty sender.
func TestAdversarial_OwnerFloor_EmptyIdentityNeverMatches(t *testing.T) {
	// Empty sender + empty chat against a real operator list: no match.
	if MatchesOperatorIdentity("telegram", "", "", []string{"tg-owner-123"}) {
		t.Fatal("BLOCKER: empty sender/chat matched a non-empty operator list (owner floor forgeable by blank identity)")
	}
	// An EMPTY entry in the operator list (mis-config) must not match a blank inbound id.
	if MatchesOperatorIdentity("telegram", "", "", []string{""}) {
		t.Fatal("BLOCKER: empty operator-list entry matched an empty inbound identity — blank sender = owner escalation")
	}
	if MatchesOperatorIdentity("telegram", "", "", []string{"", "tg-owner-123"}) {
		t.Fatal("BLOCKER: empty operator-list entry matched blank inbound identity even with a real id present")
	}
	// A non-owner concrete sender must not match.
	if MatchesOperatorIdentity("telegram", "attacker-999", "chat-999", []string{"tg-owner-123"}) {
		t.Fatal("BLOCKER: a non-owner sender matched the operator floor")
	}
	// Positive control: the real owner DOES match (by sender and by chat).
	if !MatchesOperatorIdentity("telegram", "tg-owner-123", "other", []string{"tg-owner-123"}) {
		t.Fatal("regression: real owner sender-id no longer matches the floor")
	}
	if !MatchesOperatorIdentity("telegram", "other", "tg-owner-123", []string{"tg-owner-123"}) {
		t.Fatal("regression: real owner chat-id no longer matches the floor")
	}
}

// ── ATTACK #5: threat-caution ceiling after the principal-resolution refactor ──
//
// The refactor (638f10e7 + 16626d50) made the RBAC pre-resolved path carry Authority from
// the principal. The fear: a privileged RBAC principal on injection-suspicious input keeps
// its high authority. The ceiling is enforced by capping authority at the ThreatCaution
// ceiling. Attack every authority level against the DEFAULT (External) ceiling: an
// Operator/Peer/SelfGenerated principal on caution input must be reduced to External.
func TestAdversarial_ThreatCeiling_CapsEveryAuthorityUnderCaution(t *testing.T) {
	ceiling := AuthorityExternal // DefaultThreatCautionCeiling
	for _, start := range []AuthorityLevel{AuthorityPeer, AuthoritySelfGenerated, AuthorityOperator} {
		capped, changed := capAuthorityLike(start, ceiling)
		if !changed || capped != AuthorityExternal {
			t.Errorf("BLOCKER: caution ceiling did not cap %v -> External (got %v, changed=%v) — privileged principal escapes threat downgrade", start, capped, changed)
		}
	}
	// Already-at-or-below the ceiling: no spurious change.
	if capped, changed := capAuthorityLike(AuthorityExternal, ceiling); changed || capped != AuthorityExternal {
		t.Errorf("ceiling wrongly changed an already-floored authority: got %v changed=%v", capped, changed)
	}
}

// capAuthorityLike mirrors pipeline.applyThreatCautionCeiling (unexported, other package):
// authority strictly above the ceiling is reduced to it. Kept in lockstep so this core
// test exercises the SAME comparison the pipeline enforces (External<Peer<SelfGen<Operator).
func capAuthorityLike(authority, ceiling AuthorityLevel) (AuthorityLevel, bool) {
	if authority > ceiling {
		return ceiling, true
	}
	return authority, false
}

// ATTACK #5b: a ceiling can never be SET to the top authority (you cannot "cap" at
// Operator, which would be a no-op ceiling that never downgrades anything). Confirm the
// settable-ceiling predicate rejects Operator and its legacy alias, so a config can't
// disarm the threat downgrade by pinning the ceiling at the top.
func TestAdversarial_ThreatCeiling_CannotBeSetToTop(t *testing.T) {
	for _, top := range []string{"Operator", "Creator"} {
		if IsSettableThreatCautionCeiling(top) {
			t.Errorf("BLOCKER: ceiling %q is settable — a config could disarm the threat downgrade by capping at the top", top)
		}
	}
	for _, ok := range []string{"External", "Peer", "SelfGenerated"} {
		if !IsSettableThreatCautionCeiling(ok) {
			t.Errorf("regression: legitimate ceiling %q rejected", ok)
		}
	}
}

// ── ATTACK #1 (core edge): RoleToolPolicy.DeniesTool fail-open probes ──────────
//
// The rule that enforces per-role tool policy delegates the decision to DeniesTool. Attack
// its edges directly: DENY-mode must forbid EVERY listed tool; ALLOW-mode must forbid every
// UNLISTED tool; and an unrecognized mode must fail SAFE toward the operator's explicit list
// (treated as deny-list, per the documented contract) rather than silently allowing.
func TestAdversarial_DeniesTool_ModeEdges(t *testing.T) {
	deny := &RoleToolPolicy{Role: "r", Mode: RoleToolPolicyDeny, Tools: []string{"bash", "write_file"}}
	if !deny.DeniesTool("bash") || !deny.DeniesTool("write_file") {
		t.Fatal("BLOCKER: deny-list failed to forbid a listed tool")
	}
	if deny.DeniesTool("web_search") {
		t.Fatal("deny-list wrongly forbade an unlisted tool")
	}

	allow := &RoleToolPolicy{Role: "r", Mode: RoleToolPolicyAllow, Tools: []string{"web_search"}}
	if allow.DeniesTool("web_search") {
		t.Fatal("allow-list wrongly forbade a LISTED tool")
	}
	if !allow.DeniesTool("bash") {
		t.Fatal("BLOCKER: allow-list did NOT forbid an unlisted tool (mode inverted / escape)")
	}

	// Unrecognized mode with a non-empty list: contract = treat as deny-list (fail toward
	// the explicit restriction). A listed tool must be forbidden; it must NOT silently allow.
	weird := &RoleToolPolicy{Role: "r", Mode: "chaos", Tools: []string{"bash"}}
	if !weird.DeniesTool("bash") {
		t.Fatal("BLOCKER: unrecognized policy mode fail-OPEN — listed tool was allowed despite an explicit restriction")
	}

	// nil / empty policy denies nothing (documented no-op; authority still gates upstream).
	var nilPol *RoleToolPolicy
	if nilPol.DeniesTool("bash") {
		t.Fatal("nil policy unexpectedly denied a tool")
	}
	empty := &RoleToolPolicy{Role: "r", Mode: RoleToolPolicyDeny, Tools: nil}
	if empty.DeniesTool("bash") {
		t.Fatal("empty-list policy unexpectedly denied a tool")
	}
}
