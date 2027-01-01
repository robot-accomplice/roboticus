// Code organization: part of package tools, split by responsibility to honor the ~500-line cap.
package tools

import (
	"reflect"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// agentPermittedConfigSections is the OTHER half of the classification: sections a contained agent
// may set on its own authority. Everything in core.Config must appear here or in
// agentProtectedConfigSections, and the test below fails if a section appears in neither.
//
// WHY THIS EXISTS. agentProtectedConfigSections is a hand-maintained DENYLIST over a
// reflection-derived section universe, and nothing bound the two -- so a section that nobody
// classified defaulted to PERMITTED. That silent default has now shipped a containment bypass
// twice: `browser` (v1.6.0, browser.mode -- the actuation boundary the agent could switch off) and
// `skills` (v1.7.0, skills.sandbox_env -- one call hands a model-authored script every provider API
// key the daemon holds, because core.buildScriptEnvironment returns os.Environ() verbatim when
// sandboxing is off). Both were found by an ABORT premortem rather than by the code, because a
// denylist cannot report what it is missing.
//
// Adding a section to core.Config now forces a decision here. Choosing PERMITTED is a real choice
// with a name on it; forgetting is no longer an option that quietly grants the agent the pen.
var agentPermittedConfigSections = map[string]bool{
	// Behaviour and preference: what the agent sounds like, how it thinks, what it remembers.
	"agent": true, "personality": true, "themes": true, "memory": true, "models": true,
	"planner": true, "classifier": true, "learning": true, "digest": true, "compaction": true,
	"context": true, "context_budget": true, "turn_envelopes": true, "tool_search": true, "tier_adapt": true,
	"cache": true, "multimodal": true, "voice": true, "knowledge": true, "obsidian": true,
	"session": true, "sessions": true, "heartbeat": true, "mechanic": true, "agency": true,

	// Connectivity and operational plumbing: reachable surfaces the agent tunes but whose
	// AUTHORITY is governed elsewhere (security, approvals, a2a, server -- all protected).
	"channels": true, "matrix": true, "apps": true, "providers": true, "providers_file": true,
	"disabled_bundled_providers": true, "web_tools": true, "circuit_breaker": true,
	"rate_limit": true, "cors": true, "dkim": true, "database": true, "daemon": true,
	"backups": true, "discovery": true, "abuse": true,
}

// Every config section must be explicitly classified as protected or permitted. A section nobody
// classified used to default to permitted, which is how the agent came to hold the pen on its own
// containment twice. This test makes the omission impossible rather than merely fixed.
func TestAgentConfigSections_EveryKnownSectionIsClassified(t *testing.T) {
	// Derive the universe the same way core does, so this cannot drift from the struct.
	cfgType := reflect.TypeOf(core.Config{})
	var unclassified []string
	seen := 0
	for i := 0; i < cfgType.NumField(); i++ {
		tag := cfgType.Field(i).Tag.Get("toml")
		if tag == "" {
			continue
		}
		name := strings.Split(tag, ",")[0]
		if name == "" || name == "-" {
			continue
		}
		seen++
		if agentProtectedConfigSections[name] || agentPermittedConfigSections[name] {
			continue
		}
		unclassified = append(unclassified, name)
	}
	if seen == 0 {
		t.Fatal("reflected zero config sections; the derivation is broken, not the classification")
	}
	if len(unclassified) > 0 {
		t.Fatalf("config section(s) %v are in neither agentProtectedConfigSections nor "+
			"agentPermittedConfigSections. An unclassified section defaults to PERMITTED, which is "+
			"how `browser` (v1.6.0) and `skills` (v1.7.0) each shipped a containment the agent could "+
			"switch off with one set_config call. Decide: does this section define what the agent may "+
			"DO, or what record survives of what it did? If so it is PROTECTED.", unclassified)
	}
}

// A section must not be claimed by both halves: that reads as protected in one place and permitted
// in another, and which one wins is then an accident of lookup order.
func TestAgentConfigSections_NoSectionIsBothProtectedAndPermitted(t *testing.T) {
	for name := range agentPermittedConfigSections {
		if agentProtectedConfigSections[name] {
			t.Errorf("section %q is listed as BOTH protected and permitted", name)
		}
	}
}

// The specific escalation the v1.7.0 premortem found: skills.sandbox_env=false makes
// core.buildScriptEnvironment hand os.Environ() -- every provider API key the daemon holds -- to a
// script the agent authored. Protecting `sandbox` and `plugins` by NAME while leaving the values
// they are built from one section over is not containment.
func TestAgentProtectedConfigSections_CoversScriptContainmentValues(t *testing.T) {
	if !agentProtectedConfigSections["skills"] {
		t.Fatal("skills must be protected: skills.sandbox_env / workspace_dir / allowed_interpreters " +
			"ARE the script and plugin containment policy, whatever the section is called")
	}
}
