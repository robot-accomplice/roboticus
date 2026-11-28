// persona_scope.go — a persona's declared tool scope (KOP-419).
//
// Code organization: part of package tools, beside catalog_stable.go, which it orders.
package tools

import (
	"sort"
	"strings"
)

// PersonaToolScope maps each tool a persona manifest scopes to its static relevance
// tier. A lower tier sorts first. A nil scope means the persona declared none, and
// every caller then behaves exactly as it did before scopes existed.
//
// The tier is STATIC: it comes from the manifest and never from request-time data such
// as call frequency. A per-request order would move the catalog bytes turn to turn and
// clear the llama.cpp KV prefix, which is the cost this ordering exists to avoid.
//
// The scope narrows what the MODEL sees. It never removes a tool from the Registry.
type PersonaToolScope map[string]int

// OrderedNames returns the scoped tools the registry provides, in the same
// (tier, Source, Name) order StableToolCatalog renders. Scoped names the registry does
// not provide are skipped: the registry is the authority on what this build can call.
func (s PersonaToolScope) OrderedNames(descriptors []*ToolDescriptor) []string {
	ordered := s.order(descriptors)
	names := make([]string, 0, len(ordered))
	for _, d := range ordered {
		names = append(names, d.Name)
	}
	return names
}

// order is the one ordering both the catalog band and the pinned surface use. It
// drops nil and blank descriptors, keeps only scoped tools when a scope is set, and
// sorts by (tier, Source, Name). With a nil scope every tier is 0, so the result is
// the plain (Source, Name) order of the whole registry.
func (s PersonaToolScope) order(descriptors []*ToolDescriptor) []*ToolDescriptor {
	ordered := make([]*ToolDescriptor, 0, len(descriptors))
	for _, d := range descriptors {
		if d == nil || strings.TrimSpace(d.Name) == "" {
			continue
		}
		if s != nil {
			if _, ok := s[d.Name]; !ok {
				continue
			}
		}
		ordered = append(ordered, d)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ti, tj := s[ordered[i].Name], s[ordered[j].Name]; ti != tj {
			return ti < tj
		}
		if ordered[i].Source != ordered[j].Source {
			return ordered[i].Source < ordered[j].Source
		}
		return ordered[i].Name < ordered[j].Name
	})
	return ordered
}
