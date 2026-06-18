package configstate

import (
	"testing"

	"roboticus/internal/core"
)

// The embedding selection is the framework's foundational correctness knob, so
// the settings UI must be able to elevate it. BuildSchema marks it Critical;
// this test fails if that elevation is dropped or the field paths drift.
func TestBuildSchema_MarksEmbeddingFieldsCritical(t *testing.T) {
	cfg := core.DefaultConfig()
	schema := BuildSchema(&cfg)
	fields, ok := schema["fields"].([]SchemaField)
	if !ok {
		t.Fatalf("schema fields type = %T, want []SchemaField", schema["fields"])
	}

	critical := map[string]bool{}
	for _, f := range fields {
		critical[f.Name] = f.Critical
	}

	for _, path := range []string{"memory.embedding_provider", "memory.embedding_model"} {
		seen, present := critical[path]
		if !present {
			t.Fatalf("schema is missing expected field %q", path)
		}
		if !seen {
			t.Fatalf("field %q must be marked Critical so the settings UI can elevate it", path)
		}
	}

	// An ordinary field must not be critical, or the flag is meaningless.
	if critical["agent.name"] {
		t.Fatal("agent.name should not be Critical")
	}
}

// The top human authority was renamed Creator -> Operator. The schema now OFFERS
// only the settable set: it must offer the canonical "Operator" and must NOT offer
// the retired "Creator" alias (the dashboard should never present it post-rename).
// Backward-compat for existing roboticus.toml files carrying "Creator" is preserved
// by the VALIDATOR accepting the alias, not by offering it — that contract is pinned
// in TestAuthority_LegacyAliasAcceptedButNotOffered.
func TestKnownEnums_AuthorityOffersOperatorNotCreatorAlias(t *testing.T) {
	authorityFields := []string{
		"security.allowlist_authority",
		"security.trusted_authority",
		"security.api_authority",
	}
	for _, path := range authorityFields {
		enums, ok := knownEnums[path]
		if !ok {
			t.Fatalf("knownEnums missing authority field %q", path)
		}
		hasOperator, hasCreator := false, false
		for _, v := range enums {
			switch v {
			case "Operator":
				hasOperator = true
			case "Creator":
				hasCreator = true
			}
		}
		if !hasOperator {
			t.Errorf("%q must offer canonical \"Operator\"; got %v", path, enums)
		}
		if hasCreator {
			t.Errorf("%q must NOT offer the retired \"Creator\" alias (accepted-not-offered); got %v", path, enums)
		}
	}
}
