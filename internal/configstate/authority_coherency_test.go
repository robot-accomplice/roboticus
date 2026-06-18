package configstate

import (
	"reflect"
	"testing"

	"roboticus/internal/core"
)

// TestKnownEnums_AuthorityFieldsMatchCoreSource is the coherency guard for the
// three security authority fields: the UI/API config schema enum MUST equal
// core.ValidAuthorityNames() (the single source). Before this, knownEnums was
// hand-typed {None, Peer, Operator, Creator} — it carried the phantom "None"
// (never a real AuthorityLevel) and omitted the real External/SelfGenerated
// names, so the UI could offer a value the resolver could not honor. This test
// makes that drift impossible to ship.
func TestKnownEnums_AuthorityFieldsMatchCoreSource(t *testing.T) {
	want := core.ValidAuthorityNames()
	for _, path := range []string{
		"security.allowlist_authority",
		"security.trusted_authority",
		"security.api_authority",
	} {
		got := knownEnums[path]
		if !reflect.DeepEqual(got, want) {
			t.Errorf("UI enum for %s must equal core.ValidAuthorityNames();\n got=%v\nwant=%v", path, got, want)
		}
	}
}
