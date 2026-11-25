package productknowledge

import (
	"strings"
	"testing"
)

// A generic bare key must not match inside a LONGER key.
//
// THE DEFECT THIS CLOSES (KOP-92 (#325) residual): identifierForms yields the bare key alongside the dotted
// path, and it was matched with a naked strings.Contains. So `enabled` hit `delegation_enabled` and
// `grounding_judge_enabled` (a config key since deleted), `timeout_seconds` hit `per_provider_timeout_seconds`, and those lines
// collected the 100-point exact-identifier bonus while the row actually asked about did not.
//
// Measured, not theorised: 12 of the 22 residual failures in a 490-field sweep were this, every one a
// field whose bare key is a common word — enabled (x3), timeout_seconds (x2), url, tier, threshold,
// sample_rate, device_id, directory, source. Asking about learning.enabled returned the [agent]
// section's delegation rows and never [learning], and the model then correctly answered that the
// setting did not appear in its excerpts.
func TestContainsIdentifier_DoesNotMatchInsideALongerKey(t *testing.T) {
	for _, line := range []string{
		"| `delegation_enabled` | bool | `true` | n/a | enables subagent delegation |",
		// The original fixture here was `grounding_judge_enabled`, deleted with the judge. Any
		// long key whose tail is a common bare word reproduces the defect; this is a live one.
		"| `llm_reranker_enabled` | bool | `true` | n/a | enables the LLM reranker |",
		"| `routing.per_provider_timeout_seconds` | int | `30` | n/a | bounds one provider attempt |",
	} {
		for _, ident := range []string{"enabled", "timeout_seconds"} {
			if !strings.Contains(line, ident) {
				continue // this line does not carry the substring at all
			}
			if containsIdentifier(strings.ToLower(line), ident) {
				t.Errorf("%q matched inside a longer key in %q, which is how the wrong row won the bonus", ident, line)
			}
		}
	}
}

// The forms the corpus actually uses must still match, or the fix trades a false positive for a false
// negative and the authoritative row stops being found at all.
func TestContainsIdentifier_MatchesTheRealForms(t *testing.T) {
	cases := map[string]string{
		"| `enabled` | bool | `true` | n/a | Pattern learning. |": "enabled", // generated table row
		"enabled = false":                          "enabled",         // TOML example
		"set `enabled` to true to activate":        "enabled",         // prose with backticks
		"the timeout_seconds knob bounds the call": "timeout_seconds", // bare prose
	}
	for line, ident := range cases {
		if !containsIdentifier(strings.ToLower(line), ident) {
			t.Errorf("%q did NOT match %q, so the authoritative row would lose its bonus", ident, line)
		}
	}
}

// A map-of-struct section is printed as `[providers.<name>]`, not `[providers]`.
//
// THE DEFECT THIS CLOSES: the section test was strings.Contains(heading, "["+section+"]"), which
// cannot match the dotted form, so every map-of-struct and nested section failed to resolve
// section-scoped. providers.url returned rows from [models] and the model correctly reported that no
// `url` row appeared under [providers].
func TestHeadingNamesSection_CoversMapOfStructAndNestedSections(t *testing.T) {
	for heading, section := range map[string]string{
		"## `[learning]`: learningconfig (`config_subsystems.go:114`)":     "learning",
		"## `[providers.<name>]`: providerconfig (`config_models.go:276`)": "providers",
		"### `[models.local_chat_host]` - bundled chat host":               "models",
	} {
		if !headingNamesSection(heading, section) {
			t.Errorf("heading %q was not recognised as section %q", heading, section)
		}
	}
	// A different section must NOT match, or section scoping stops disambiguating and `agent.id`
	// answers `mcp.servers.id`'s question again.
	if headingNamesSection("## `[memory]`: memoryconfig", "models") {
		t.Error("[memory] was recognised as the models section")
	}
}
