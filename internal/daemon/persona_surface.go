// persona_surface.go — resolves the persona's tool surface once at boot (KOP-419).
//
// Code organization: part of package daemon, beside daemon_adapters_toolpruning.go.
package daemon

import (
	"fmt"
	"sort"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// Persona surface sources, recorded at boot so a trace shows which rule chose the tools.
const (
	personaSurfaceFromManifest = "manifest_tool_scope"
	personaSurfaceFromGroups   = "os_toml_groups"
)

// personaSurface is the persona's tool surface as boot resolved it.
type personaSurface struct {
	// names is the pinned native surface, in the order the model sees it.
	names []string
	// scope narrows the catalog band. Nil means the band keeps the whole registry.
	scope agenttools.PersonaToolScope
	// source is personaSurfaceFromManifest, personaSurfaceFromGroups, or "" (no freeze).
	source string
	// groups is the OS.toml [toolset] groups list as configured.
	groups []string
	// unknownGroups are configured group names that match no persona group.
	unknownGroups []string
	// unregistered are scoped tool names this registry does not provide.
	unregistered []string
}

// resolvePersonaSurface chooses the persona's tool surface. A manifest tool scope wins:
// it is the persona's own statement of what it works with, with a static tier for each
// tool. Without one, the OS.toml [toolset] groups decide, exactly as before.
//
// The scope narrows what the model sees. It never unregisters a tool.
func resolvePersonaSurface(scope map[string]int, osCfg core.OsConfig, tools *agent.ToolRegistry) personaSurface {
	groups := osCfg.Toolset.Groups
	if scope == nil {
		names, unknown := resolvePersonaToolSurface(osCfg, tools)
		source := ""
		if len(names) > 0 {
			source = personaSurfaceFromGroups
		}
		return personaSurface{names: names, source: source, groups: groups, unknownGroups: unknown}
	}
	s := personaSurface{scope: agenttools.PersonaToolScope(scope), source: personaSurfaceFromManifest, groups: groups}
	if tools != nil {
		s.names = s.scope.OrderedNames(tools.Descriptors())
	}
	for name := range scope {
		if tools == nil || tools.Get(name) == nil {
			s.unregistered = append(s.unregistered, name)
		}
	}
	sort.Strings(s.unregistered)
	return s
}

// reportPersonaSurfaceAdvisories states, at boot, every way the configured surface differs
// from what the operator wrote. Each case would otherwise look like a deliberate choice.
func reportPersonaSurfaceAdvisories(s personaSurface) {
	if len(s.unknownGroups) > 0 {
		bootAdvisory(unknownPersonaGroupsMessage(s.unknownGroups), func() {
			log.Warn().Strs("unknown", s.unknownGroups).Strs("known", agenttools.PersonaGroupNames()).
				Msg("unknown persona tool groups in OS.toml [toolset]")
		})
	}
	if len(s.unregistered) > 0 {
		bootAdvisory(fmt.Sprintf("the app manifest [[profile.tool_scope]] names tools this instance does not register %v, so they are NOT on the persona surface", s.unregistered), func() {
			log.Warn().Strs("unregistered", s.unregistered).Msg("persona tool scope names unregistered tools")
		})
	}
	if s.source == personaSurfaceFromManifest && len(s.groups) > 0 {
		bootAdvisory(fmt.Sprintf("OS.toml [toolset] groups %v are ignored, because the app manifest declares a tool scope", s.groups), func() {
			log.Warn().Strs("groups", s.groups).Msg("OS.toml [toolset] ignored; manifest tool scope wins")
		})
	}
}
