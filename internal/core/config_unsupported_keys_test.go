package core

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A key the runtime does not read must be REPORTABLE, because today it is silently ignored.
//
// THE DEFECT THIS CLOSES (KOP-91 (#324)): toml.Unmarshal drops keys that match no struct field without a
// word. So a typo, a key removed in an earlier version, or one renamed under a new name sits in the
// operator's roboticus.toml looking configured and does nothing. That is the same class as KOP-148 (#385) -- a
// fully populated [browser] section with no `enabled` key registered ZERO browser tools and nothing
// said so -- and it is worse here, because with KOP-148 (#385) the section at least existed.
//
// The supported set is derived from the SAME struct tags the real loader decodes through, so it
// cannot drift from what the runtime actually reads. KOP-91 (#324)'s design requires exactly that ("derived
// from the config structs, never a hand-maintained list that drifts"), and it is why this uses
// go-toml's own strict mode rather than a reflection walk written here: a second enumeration of the
// config surface would be a second thing to keep in step.
func TestUnsupportedConfigKeys_ReportsKeysTheRuntimeCannotRead(t *testing.T) {
	toml := []byte(`
[agent]
name = "duncan"
nmae = "typo-of-name"

[server]
port = 18789
retired_knob = true

[not_a_real_section]
whatever = 1
`)
	got, err := UnsupportedConfigKeys(toml)
	if err != nil {
		t.Fatalf("UnsupportedConfigKeys: %v", err)
	}
	for _, want := range []string{"agent.nmae", "server.retired_knob", "not_a_real_section"} {
		if !slices.ContainsFunc(got, func(k string) bool { return strings.HasPrefix(k, want) }) {
			t.Errorf("did not report %q as unsupported; got %v", want, got)
		}
	}
	// The supported keys in the same file must NOT be reported, or the report is noise an operator
	// learns to ignore.
	for _, unwanted := range []string{"agent.name", "server.port"} {
		if slices.Contains(got, unwanted) {
			t.Errorf("reported the SUPPORTED key %q as unsupported", unwanted)
		}
	}
}

// A clean config must report nothing. Without this the feature could "work" by flagging everything.
func TestUnsupportedConfigKeys_CleanConfigIsSilent(t *testing.T) {
	toml := []byte("[agent]\nname = \"duncan\"\n\n[server]\nport = 18789\n")
	got, err := UnsupportedConfigKeys(toml)
	if err != nil {
		t.Fatalf("UnsupportedConfigKeys: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("a valid config reported unsupported keys: %v", got)
	}
}

// The DEFAULT config round-trips clean. This is the strongest available check that the detector
// agrees with the real config surface: every key the product itself writes must be one the product
// reads. If this ever fails, the config the product emits is not the config it accepts.
func TestUnsupportedConfigKeys_DefaultConfigRoundTripsClean(t *testing.T) {
	data, err := tomlMarshal(DefaultConfig())
	if err != nil {
		t.Fatalf("marshal default config: %v", err)
	}
	got, err := UnsupportedConfigKeys(data)
	if err != nil {
		t.Fatalf("UnsupportedConfigKeys: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("the product's OWN default config contains %d key(s) it cannot read: %v", len(got), got)
	}
}

// Malformed TOML is a PARSE error, not an unsupported-key finding. Conflating them would report a
// syntax mistake as a list of retired knobs and send the operator to delete valid configuration.
func TestUnsupportedConfigKeys_MalformedTOMLIsAnError(t *testing.T) {
	if _, err := UnsupportedConfigKeys([]byte("[agent\nname = ")); err == nil {
		t.Error("malformed TOML returned no error, so a syntax error would be reported as unsupported keys")
	}
}

// security.sandbox_required was removed because nothing ever read it, while its schema and dashboard
// text said it required sandboxing for all tools. An operator config that still sets it (both the
// maintainer's live and dev configs did, as `true`) must now be REPORTED at boot, so a removed
// safety knob cannot keep reading as configured.
func TestUnsupportedConfigKeys_ReportsRemovedSandboxRequired(t *testing.T) {
	got, err := UnsupportedConfigKeys([]byte("[security]\nsandbox_required = true\napi_authority = \"Peer\"\n"))
	if err != nil {
		t.Fatalf("UnsupportedConfigKeys: %v", err)
	}
	if !slices.Contains(got, "security.sandbox_required") {
		t.Errorf("security.sandbox_required is not reported as unsupported; got %v", got)
	}
	if slices.Contains(got, "security.api_authority") {
		t.Errorf("reported the SUPPORTED key security.api_authority; got %v", got)
	}
}

// memory.vector_index_threshold sized the ANN index that retrieval no longer reads: the vector leg is
// gone, so the key controls nothing. Configs that still set it must be REPORTED at boot (the once-at-
// load WARN in warnUnsupportedConfigKeys), and loading them must still succeed: a retired knob is an
// advisory, never a reason to refuse startup.
func TestUnsupportedConfigKeys_ReportsRetiredVectorIndexThreshold(t *testing.T) {
	raw := "[memory]\nvector_index_threshold = 1000\nhybrid_weight_override = 0.0\n"
	got, err := UnsupportedConfigKeys([]byte(raw))
	if err != nil {
		t.Fatalf("UnsupportedConfigKeys: %v", err)
	}
	if !slices.Contains(got, "memory.vector_index_threshold") {
		t.Errorf("memory.vector_index_threshold is not reported as unsupported; got %v", got)
	}
	if slices.Contains(got, "memory.hybrid_weight_override") {
		t.Errorf("reported the SUPPORTED key memory.hybrid_weight_override; got %v", got)
	}

	path := filepath.Join(t.TempDir(), "roboticus.toml")
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	if _, err := LoadConfigFromFile(path); err != nil {
		t.Fatalf("a config that still sets the retired key must load; got %v", err)
	}
}

// KOP-437: models.routing.profile was a second, inert home for the routing profile. The
// router reads only the DB profile, so a TOML copy looked configured and did nothing. With
// the field removed, an operator's old copy is reported as a key the runtime cannot read.
func TestUnsupportedConfigKeys_RoutingProfileIsNotAConfigKey(t *testing.T) {
	keys, err := UnsupportedConfigKeys([]byte("[models.routing.profile]\nefficacy = 0.5\n"))
	if err != nil {
		t.Fatalf("UnsupportedConfigKeys: %v", err)
	}
	if len(keys) != 1 || keys[0] != "models.routing.profile" {
		t.Fatalf("unsupported keys = %v, want [models.routing.profile]", keys)
	}
}
