// persona_tool_scope.go — a persona's declared tool scope in the app manifest (KOP-419).
//
// Code organization: part of package appstate, split from manifest.go (~500-line cap).
package appstate

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"roboticus/internal/core"
)

// ScopedTool is one [[profile.tool_scope]] row: a tool the persona works with and its
// static relevance tier. Tier 1 is the most relevant. The tier orders the persona's
// catalog band and pinned surface; it is fixed in the manifest and never derived from
// request-time data, so the rendered bytes stay the same turn to turn.
type ScopedTool struct {
	Name string `toml:"name"`
	Tier int    `toml:"tier"`
}

// ToolScopeNames returns the scoped tool names in declaration order. It returns nil when
// the persona declares no scope, so db.ValidateAllowedTools treats it as "unset".
func (p Profile) ToolScopeNames() []string {
	if p.ToolScope == nil {
		return nil
	}
	names := make([]string, 0, len(p.ToolScope))
	for _, t := range p.ToolScope {
		names = append(names, t.Name)
	}
	return names
}

// validateToolScope refuses a scope that would give a surface the author did not write.
// A nil scope is valid: it means "no scope", which keeps today's behaviour.
func validateToolScope(scope []ScopedTool) error {
	if scope == nil {
		return nil
	}
	if len(scope) == 0 {
		return errors.New("profile.tool_scope is empty; remove the key to keep every tool")
	}
	seen := make(map[string]bool, len(scope))
	for _, t := range scope {
		name := strings.TrimSpace(t.Name)
		if name == "" {
			return errors.New("profile.tool_scope contains an empty tool name")
		}
		if t.Tier < 1 {
			return fmt.Errorf("profile.tool_scope %q: tier must be 1 or more, got %d", t.Name, t.Tier)
		}
		if seen[name] {
			return fmt.Errorf("profile.tool_scope names %q more than once", name)
		}
		seen[name] = true
	}
	return nil
}

// LoadInstalledToolScope reads the active profile's kept manifest and returns its tool
// scope as tier by tool name. It returns nil when the profile has no kept manifest or the
// persona declares no scope; the daemon then keeps today's surface.
func LoadInstalledToolScope(cfg *core.Config) (map[string]int, error) {
	path := filepath.Join(core.InstanceDir(cfg), InstalledManifestName)
	m, err := ReadManifest(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("installed app manifest %s: %w", path, err)
	}
	if m.Profile.ToolScope == nil {
		return nil, nil
	}
	scope := make(map[string]int, len(m.Profile.ToolScope))
	for _, t := range m.Profile.ToolScope {
		scope[t.Name] = t.Tier
	}
	return scope, nil
}
