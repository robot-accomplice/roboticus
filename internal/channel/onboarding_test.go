package channel

import "testing"

// ParseOnboarding is a PURE PARSER — it performs no authority check and no writes
// (both moved to the daemon layer per the connector/authority separation). These
// cases lock the parse contract: a well-formed /grant yields a structured intent;
// a malformed/invalid one yields an EXPLICIT usage refusal (never silent); and
// non-/grant text is passed through untouched. Because the parser holds no repo,
// a refusal provably writes nothing.
func TestParseOnboarding(t *testing.T) {
	intent, isCmd, usage := ParseOnboarding("/grant operator 12345")
	if !isCmd || intent == nil {
		t.Fatalf("well-formed /grant: isCmd=%v intent=%v", isCmd, intent)
	}
	if intent.Role != "operator" || intent.TargetSender != "12345" {
		t.Fatalf("parsed intent = %+v, want {operator 12345}", intent)
	}
	if usage != "" {
		t.Fatalf("well-formed command must carry no usage text, got %q", usage)
	}

	// Role is case-folded to the canonical lowercase form.
	if got, _, _ := ParseOnboarding("/grant PEER alice"); got == nil || got.Role != "peer" {
		t.Fatalf("role case-fold: %+v", got)
	}

	// Malformed (wrong arg count): command recognized, explicit usage, NO intent.
	if got, isCmd, usage := ParseOnboarding("/grant operator"); !isCmd || got != nil || usage == "" {
		t.Fatalf("malformed /grant must refuse with usage: isCmd=%v intent=%v usage=%q", isCmd, got, usage)
	}

	// Unknown role: recognized, explicit refusal, NO intent (so the daemon never
	// stores a dead role string).
	if got, isCmd, usage := ParseOnboarding("/grant wizard bob"); !isCmd || got != nil || usage == "" {
		t.Fatalf("unknown role must refuse: isCmd=%v intent=%v usage=%q", isCmd, got, usage)
	}

	// Not an onboarding command: passed through (isCommand=false, nothing else set).
	for _, txt := range []string{"", "hello there", "grant operator x", "/granted now"} {
		if got, isCmd, usage := ParseOnboarding(txt); isCmd || got != nil || usage != "" {
			t.Fatalf("non-command %q must pass through: isCmd=%v intent=%v usage=%q", txt, isCmd, got, usage)
		}
	}
}

// The v1.4.0 extension: /grant accepts packaged PRESETS (not just base roles) and the
// two arguments in EITHER order (the operator sees @handles in a group and may type
// "assistant @alice" or "@alice assistant"). The grant is whichever argument is a known
// role/preset; the other is the target — verbatim, so the daemon can resolve an @handle.
func TestParseOnboarding_PresetsAndOrder(t *testing.T) {
	cases := []struct {
		in         string
		wantRole   string
		wantTarget string
	}{
		{"/grant assistant @alice", "assistant", "@alice"}, // preset + @handle
		{"/grant @alice assistant", "assistant", "@alice"}, // reversed order
		{"/grant read-only 999", "read-only", "999"},       // hyphenated preset + raw id
		{"/grant @bob RESTRICTED", "restricted", "@bob"},   // preset case-folded, reversed
	}
	for _, c := range cases {
		got, isCmd, usage := ParseOnboarding(c.in)
		if !isCmd || got == nil || usage != "" {
			t.Fatalf("%q: isCmd=%v intent=%v usage=%q", c.in, isCmd, got, usage)
		}
		if got.Role != c.wantRole || got.TargetSender != c.wantTarget {
			t.Fatalf("%q: parsed %+v, want {%s %s}", c.in, got, c.wantRole, c.wantTarget)
		}
	}

	// Ambiguous (both args are valid roles) -> explicit refusal, no intent, no guess.
	if got, isCmd, usage := ParseOnboarding("/grant operator peer"); !isCmd || got != nil || usage == "" {
		t.Fatalf("ambiguous two-role /grant must refuse: isCmd=%v intent=%v usage=%q", isCmd, got, usage)
	}
	// An @handle that collides with a role name is protected by its leading '@'.
	if got, _, _ := ParseOnboarding("/grant peer @peer"); got == nil || got.Role != "peer" || got.TargetSender != "@peer" {
		t.Fatalf("@handle colliding with a role name: %+v", got)
	}
}
