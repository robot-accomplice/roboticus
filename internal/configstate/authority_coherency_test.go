package configstate

import (
	"reflect"
	"testing"

	"roboticus/internal/core"
)

// TestKnownEnums_AuthorityFieldsMatchCoreSource is the coherency guard for the
// three security authority fields: the UI/API config schema enum MUST equal
// core.SettableAuthorityNames() (the OFFERED single source — recognized names minus
// legacy aliases). Before this, knownEnums was hand-typed {None, Peer, Operator,
// Creator} (phantom "None", missing External/SelfGenerated), then briefly used
// ValidAuthorityNames(), which OFFERED the retired "Creator" alias; the schema now
// offers the settable set so the dashboard cannot present a retired alias.
func TestKnownEnums_AuthorityFieldsMatchCoreSource(t *testing.T) {
	want := core.SettableAuthorityNames()
	for _, path := range []string{
		"security.allowlist_authority",
		"security.trusted_authority",
		"security.api_authority",
	} {
		got := knownEnums[path]
		if !reflect.DeepEqual(got, want) {
			t.Errorf("UI enum for %s must equal core.SettableAuthorityNames();\n got=%v\nwant=%v", path, got, want)
		}
	}
}

// TestAuthority_LegacyAliasAcceptedButNotOffered pins the back-compat contract: the
// retired "Creator" alias is still ACCEPTED by the validator (so existing configs
// load) but is NOT offered by the schema (post-rename the UI shows only Operator).
func TestAuthority_LegacyAliasAcceptedButNotOffered(t *testing.T) {
	const alias = "Creator"
	if !core.IsValidAuthorityName(alias) {
		t.Errorf("validator must still ACCEPT the legacy alias %q for back-compat", alias)
	}
	for _, n := range core.SettableAuthorityNames() {
		if n == alias {
			t.Fatalf("settable/offered set must NOT include the legacy alias %q", alias)
		}
	}
}
