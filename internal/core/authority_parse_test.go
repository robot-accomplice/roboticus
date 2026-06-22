package core

import (
	"reflect"
	"testing"
)

// TestParseAuthorityLevel_RoundTrip proves every name returned by
// ValidAuthorityNames() parses to a real AuthorityLevel, and the canonical
// (non-alias) names round-trip through String(). This is the single-source
// guarantee: the settable names and the parser cannot drift.
func TestParseAuthorityLevel_RoundTrip(t *testing.T) {
	for _, name := range ValidAuthorityNames() {
		level, ok := ParseAuthorityLevel(name)
		if !ok {
			t.Errorf("ValidAuthorityNames() lists %q but ParseAuthorityLevel rejects it", name)
		}
		// "Creator" is the legacy alias for Operator and does not round-trip to
		// its own String(); every canonical name must.
		if name != "Creator" && level.String() != toLowerSnakeAuthority(name) {
			t.Errorf("canonical name %q parsed to %v whose String()=%q does not round-trip",
				name, level, level.String())
		}
	}
}

// toLowerSnakeAuthority maps a config NAME (External/Peer/SelfGenerated/Operator)
// to its AuthorityLevel.String() form for the round-trip assertion.
func toLowerSnakeAuthority(name string) string {
	switch name {
	case "External":
		return "external"
	case "Peer":
		return "peer"
	case "SelfGenerated":
		return "self_generated"
	case "Operator":
		return "operator"
	}
	return ""
}

// TestParseAuthorityLevel_CreatorAlias proves the backward-compat alias resolves
// to Operator (the rename target).
func TestParseAuthorityLevel_CreatorAlias(t *testing.T) {
	level, ok := ParseAuthorityLevel("Creator")
	if !ok || level != AuthorityOperator {
		t.Fatalf("Creator must parse to Operator; got level=%v ok=%v", level, ok)
	}
}

// TestParseAuthorityLevel_RejectsUnknown proves unknown / phantom names (notably
// the never-real "None" sentinel that the hand-typed knownEnums carried) are
// rejected, so they can never be silently swallowed into a default.
func TestParseAuthorityLevel_RejectsUnknown(t *testing.T) {
	for _, bad := range []string{"None", "", "owner", "admin", "user", "Creator2", "operator"} {
		if _, ok := ParseAuthorityLevel(bad); ok {
			t.Errorf("ParseAuthorityLevel(%q) should be rejected", bad)
		}
	}
}

// TestValidAuthorityNames_DerivedFromSingleSource proves ValidAuthorityNames()
// is exactly the key set of threatCeilingAuthority (the single source), so the
// settable names cannot drift from what the parser/ceiling recognize.
func TestValidAuthorityNames_DerivedFromSingleSource(t *testing.T) {
	got := ValidAuthorityNames()
	want := []string{"External", "Peer", "SelfGenerated", "Operator", "Creator"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ValidAuthorityNames()=%v; want %v (the threatCeilingAuthority key set)", got, want)
	}
	// And every name must be a key in the source map.
	for _, name := range got {
		if _, ok := threatCeilingAuthority[name]; !ok {
			t.Errorf("ValidAuthorityNames() returned %q which is not in threatCeilingAuthority", name)
		}
	}
}
