package configstate

import (
	"reflect"
	"strings"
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

// The settings UI hides every field that is not essential behind a per-section Advanced
// expander. A path in essentialFields that names no real field (a typo, or a field that was
// renamed) would silently push the setting it meant into Advanced, so each one must mark a
// schema field, and only those fields carry the flag.
func TestBuildSchema_MarksEssentialFields(t *testing.T) {
	cfg := core.DefaultConfig()
	fields, ok := BuildSchema(&cfg)["fields"].([]SchemaField)
	if !ok {
		t.Fatal("schema fields are not []SchemaField")
	}
	marked := map[string]bool{}
	for _, f := range fields {
		if f.Essential {
			if !essentialFields[f.Name] {
				t.Errorf("%s is marked essential but is not in essentialFields", f.Name)
			}
			marked[f.Name] = true
		}
	}
	for path := range essentialFields {
		if !marked[path] {
			t.Errorf("essentialFields names %s, but no schema field with that path is marked", path)
		}
	}
}

// A provider card shows only essentialProviderKeys and puts the rest under Advanced. A key
// that is not a real ProviderConfig JSON key would hide nothing and show nothing, so each
// must match a field tag, and the schema payload must carry the list to the dashboard.
func TestBuildSchema_EssentialProviderKeysAreProviderFields(t *testing.T) {
	tags := map[string]bool{}
	rt := reflect.TypeOf(core.ProviderConfig{})
	for i := 0; i < rt.NumField(); i++ {
		name, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ",")
		tags[name] = true
	}
	for _, k := range essentialProviderKeys {
		if !tags[k] {
			t.Errorf("essentialProviderKeys names %q, which is not a core.ProviderConfig JSON key", k)
		}
	}
	cfg := core.DefaultConfig()
	got, ok := BuildSchema(&cfg)["essential_provider_keys"].([]string)
	if !ok || len(got) != len(essentialProviderKeys) {
		t.Fatalf("schema payload essential_provider_keys = %v, want %v", got, essentialProviderKeys)
	}
}
